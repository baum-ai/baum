package decisionlog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// The names of the issue scopers on the units they make, as a repository's
// settings turn them on (repos.Settings.UnitScopers).
const (
	IssueScoperName   = "issue"
	ProjectScoperName = "project"
)

// The methods an issue scoper member records.
const (
	// MethodLinearIssue is the issue a unit of the issue scoper is.
	MethodLinearIssue = "linear_issue"
	// MethodInProject is an issue of the project a unit is.
	MethodInProject = "in_project"
	// MethodPullNamed is a pull request whose branch, title or description
	// names the issue.
	MethodPullNamed = "pr_named"
)

// Bounds of the issue scopers.
const (
	// IssueWindow is how far back the issue scopers read work: open pull
	// requests, and pull requests updated and sessions scoped since.
	IssueWindow = 30 * 24 * time.Hour
	// maxIssueKeys bounds the issue keys one run asks the tracker for, the
	// most recently active first.
	maxIssueKeys = 500
	// maxBodyKeys bounds the keys one pull request's description adds.
	maxBodyKeys = 8
	// maxIssueIntent bounds the intent a unit takes from a description.
	maxIssueIntent = 600
)

// TrackerIssue is an issue of the connected issue tracker, as the issue
// scopers and the sprint scoper read it.
type TrackerIssue struct {
	// Key is the issue's key, such as WID-12, upper-case.
	Key, Title, Description, URL string
	// Project is the issue's project name, "" when it has none; ProjectID
	// and ProjectDescription are its ID and short description.
	Project, ProjectID, ProjectDescription string
	// Parent is the key of the issue this one is a sub-issue of, "" for
	// none.
	Parent string
	// Labels are the names of the issue's labels.
	Labels []string
}

// IssueTracker reads many issues of the connected issue tracker by key; the
// daemon's is Linear's. It returns those the tracker has by upper-case key.
// An error means the tracker could not be asked, not that an issue is
// missing: ErrTrackerNotConnected while none is connected.
type IssueTracker interface {
	LookupIssues(ctx context.Context, keys []string) (map[string]TrackerIssue, error)
}

// ErrTrackerNotConnected is a lookup that could not ask the issue tracker
// because it is not connected or needs reconnecting. The issue scopers
// then make no units and keep the ones they have.
var ErrTrackerNotConnected = errors.New("the issue tracker is not connected")

// IssueScoper is a review unit scoper over the issue tracker (README.md,
// "Issue scopers"): a unit per issue, or with Project a unit per project, of
// the pull requests and root sessions that name its issues.
type IssueScoper struct {
	// Project makes a unit per project instead of per issue.
	Project bool
	Store   *Store
	Units   *reviewgroups.Store
	Tracker IssueTracker

	mu sync.Mutex
}

// Name is the scoper's name on its units.
func (x *IssueScoper) Name() string {
	if x.Project {
		return ProjectScoperName
	}
	return IssueScoperName
}

// Run scopes the repository's units and saves them, one run at a time. When
// the issue tracker cannot be read the units stay as they are.
func (x *IssueScoper) Run(ctx context.Context, repository string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	current, err := x.Units.Units(ctx, repository, x.Name())
	if err != nil {
		return err
	}
	units, err := x.Scope(ctx, repository, current)
	if err != nil {
		return err
	}
	_, err = x.Units.ReplaceUnits(ctx, repository, x.Name(), units)
	if err != nil {
		return err
	}
	return nil
}

// issueMention is a pull request or root session naming an issue key, and
// where: "branch", "title" or "description" of a pull request, or a session
// scope's issue key sources ("prompt", "branch", "pull_request").
type issueMention struct {
	ref   reviewgroups.Ref
	key   string
	where []string
	// at is the mention's latest activity, in Unix milliseconds.
	at int64
	// open is a pull request that is open; kind is a session scope's kind.
	open bool
	kind reviewgroups.Kind
	// workspaces are the Linear workspaces of the links a pull request
	// names the key in alone, none for any workspace.
	workspaces []string
}

// Scope returns a unit per issue (or project) an open pull request
// names, with the window's other pull requests and sessions naming it,
// keeping the IDs of current units of the same issues, else of removed ones.
func (x *IssueScoper) Scope(ctx context.Context, repository string, current []reviewgroups.Unit) ([]reviewgroups.Unit, error) {
	mentions, err := x.Store.issueMentions(ctx, repository, x.Store.now().Add(-IssueWindow).UnixMilli())
	if err != nil {
		return nil, err
	}
	latest := map[string]int64{}
	for _, m := range mentions {
		latest[m.key] = max(latest[m.key], m.at)
	}
	keys := make([]string, 0, len(latest))
	for k := range latest {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int { return cmp.Or(cmp.Compare(latest[b], latest[a]), strings.Compare(a, b)) })
	keys = keys[:min(len(keys), maxIssueKeys)]
	issues, err := lookupWithAncestors(ctx, x.Tracker, keys)
	if err != nil {
		return nil, err
	}
	// Links to other workspaces' issues name none of the connected one's.
	mentions = slices.DeleteFunc(mentions, func(m issueMention) bool {
		issue, ok := issues[m.key]
		return ok && len(m.workspaces) > 0 && !slices.ContainsFunc(m.workspaces, func(ws string) bool {
			return strings.EqualFold(ws, workspaceOf(issue.URL))
		})
	})
	// Work that names an issue and one of its sub-issues is the sub-issue's.
	named := map[reviewgroups.Ref][]string{}
	for _, m := range mentions {
		if issue, ok := issues[m.key]; ok {
			named[m.ref] = append(named[m.ref], issue.Key)
		}
	}
	under := func(ref reviewgroups.Ref, key string) bool {
		return slices.ContainsFunc(named[ref], func(k string) bool { return slices.Contains(ancestors(issues, k), key) })
	}
	// Each unit is keyed by its issue's current identifier, or its project's
	// ID; text keys the tracker does not know (UTF-8) make none.
	drafts := map[string]*issueDraft{}
	var order []string
	for _, m := range mentions {
		issue, ok := issues[m.key]
		if ok && under(m.ref, issue.Key) {
			continue
		}
		group := issue.Key
		if x.Project {
			group = issue.ProjectID
		}
		if !ok || group == "" {
			continue
		}
		d := drafts[group]
		if d == nil {
			d = &issueDraft{all: issues, issues: map[string]TrackerIssue{}, members: map[reviewgroups.Ref]*issueNamed{}}
			drafts[group] = d
			order = append(order, group)
		}
		d.issues[issue.Key] = issue
		d.add(m, issue.Key)
	}
	slices.Sort(order)
	units := make([]reviewgroups.Unit, 0, len(order))
	for _, group := range order {
		// Work that names an issue only in passing (a description or a
		// prompt) joins its unit but makes none.
		if !drafts[group].firm {
			continue
		}
		for _, part := range drafts[group].parts(x.Project) {
			units = append(units, part.unit(repository, x.Project))
		}
	}
	removed, err := x.Units.RemovedUnits(ctx, repository, x.Name())
	if err != nil {
		return nil, err
	}
	// A unit goes on under the ID of the unit holding its issues: the issue
	// itself for the issue scoper, most of the project's issues for the
	// project scoper; shared pull requests tell the parts of one apart.
	weight := func(m reviewgroups.Member) int {
		switch {
		case m.AddedBy != x.Name():
			return 0
		case m.Type == reviewgroups.MemberLinearIssue:
			return 1000
		case m.Type == reviewgroups.MemberPullRequest:
			return 1
		}
		return 0
	}
	carryIDs(units, current, weight)
	carryIDs(units, removed, weight)
	return units, nil
}

// issueDraft is one unit's issues and the work naming them.
type issueDraft struct {
	// all is every issue the run read, ancestors of named ones included.
	all     map[string]TrackerIssue
	issues  map[string]TrackerIssue
	members map[reviewgroups.Ref]*issueNamed
	refs    []reviewgroups.Ref
	// firm is whether a branch, title, closing words or pull request names
	// an issue.
	firm bool
	// trees are the root issue keys of a project's part when the project
	// makes several; nil for a whole project or an issue. branched is
	// whether they have sub-issues.
	trees    []string
	branched bool
	// part and of number a part cut from a draft with too many open pull
	// requests (cut); of is 0 for a whole draft. open counts them.
	part, of, open int
}

// parts are the units a draft makes: none without an open pull request.
// A project's pull requests go to the sub-issue tree of their first issue;
// whole trees with open work, those with sub-issues first and then single
// issues, each in key order, are packed into units of up to
// reviewgroups.MaxUnitPullRequests open pull requests, never a single issue
// with a tree, and only a tree with more is cut (cut). Each part holds the
// issues its pull requests name and the sessions naming any of them.
func (d *issueDraft) parts(project bool) []*issueDraft {
	var trees []string
	pieces := map[string][]reviewgroups.Ref{}
	open := map[string]int{}
	for _, ref := range d.refs {
		if ref.Type != reviewgroups.MemberPullRequest {
			continue
		}
		tree := ""
		if project {
			tree = rootOf(d.all, slices.MinFunc(d.members[ref].keys, compareKeys))
		}
		if pieces[tree] == nil {
			trees = append(trees, tree)
		}
		pieces[tree] = append(pieces[tree], ref)
		if d.members[ref].open {
			open[tree]++
		}
	}
	// A tree has sub-issues when an issue read has its root as an ancestor.
	branched := map[string]bool{}
	for key, issue := range d.all {
		if issue.Parent != "" {
			branched[rootOf(d.all, key)] = true
		}
	}
	slices.SortFunc(trees, func(a, b string) int {
		if branched[a] != branched[b] {
			if branched[a] {
				return -1
			}
			return 1
		}
		return compareKeys(a, b)
	})
	type bin struct {
		trees []string
		pulls []reviewgroups.Ref
		open  int
	}
	var bins []bin
	// The pull requests of trees with no open work join a project that
	// makes one unit, as far as it has room.
	var spare []reviewgroups.Ref
	for _, tree := range trees {
		switch n := open[tree]; {
		case n == 0:
			spare = append(spare, pieces[tree]...)
		case len(bins) == 0 || bins[len(bins)-1].open+n > reviewgroups.MaxUnitPullRequests ||
			branched[bins[len(bins)-1].trees[0]] != branched[tree]:
			bins = append(bins, bin{trees: []string{tree}, pulls: pieces[tree], open: n})
		default:
			b := &bins[len(bins)-1]
			b.trees, b.pulls, b.open = append(b.trees, tree), append(b.pulls, pieces[tree]...), b.open+n
		}
	}
	if len(bins) == 1 {
		bins[0].pulls = append(bins[0].pulls, spare...)
	}
	var out []*issueDraft
	for _, b := range bins {
		for _, part := range d.cut(b.pulls) {
			if len(bins) > 1 {
				part.trees, part.branched = b.trees, branched[b.trees[0]]
			}
			out = append(out, part)
		}
	}
	for _, ref := range d.refs {
		if ref.Type == reviewgroups.MemberPullRequest {
			continue
		}
		for _, part := range out {
			if slices.ContainsFunc(d.members[ref].keys, func(k string) bool { _, ok := part.issues[k]; return ok }) {
				part.members[ref], part.refs = d.members[ref], append(part.refs, ref)
			}
		}
	}
	return out
}

// cut makes parts of pulls: none without an open one; one part of the open
// pull requests and as many of the merged and closed ones, the latest
// first, as fit beside them; or, with more open pull requests than a unit
// holds (reviewgroups.MaxUnitPullRequests), the fewest even parts of consecutive numbers
// of the open ones alone, as the session scoper cuts one session's work.
func (d *issueDraft) cut(pulls []reviewgroups.Ref) []*issueDraft {
	var open, done []reviewgroups.Ref
	for _, ref := range pulls {
		if d.members[ref].open {
			open = append(open, ref)
		} else {
			done = append(done, ref)
		}
	}
	number := func(ref reviewgroups.Ref) int { n, _ := strconv.Atoi(ref.ID); return n }
	slices.SortFunc(open, func(a, b reviewgroups.Ref) int { return number(a) - number(b) })
	slices.SortFunc(done, func(a, b reviewgroups.Ref) int {
		return cmp.Or(cmp.Compare(d.members[b].at, d.members[a].at), number(b)-number(a))
	})
	n := (len(open) + reviewgroups.MaxUnitPullRequests - 1) / reviewgroups.MaxUnitPullRequests
	out := make([]*issueDraft, n)
	for i := range out {
		in := open[i*len(open)/n : (i+1)*len(open)/n]
		if n == 1 {
			in = append(in, done[:min(len(done), reviewgroups.MaxUnitPullRequests-len(open))]...)
		}
		part := &issueDraft{all: d.all, issues: map[string]TrackerIssue{}, members: map[reviewgroups.Ref]*issueNamed{}, firm: true, open: len(open)}
		if n > 1 {
			part.part, part.of = i+1, n
		}
		// In the draft's order: by number, as the pull requests were read.
		for _, ref := range d.refs {
			if slices.Contains(in, ref) {
				part.members[ref], part.refs = d.members[ref], append(part.refs, ref)
				for _, k := range d.members[ref].keys {
					part.issues[k] = d.issues[k]
				}
			}
		}
		out[i] = part
	}
	return out
}

// issueNamed is what one pull request or session named of a draft's
// issues: where it named each key, and its latest activity, whether it is
// an open pull request and a session's kind.
type issueNamed struct {
	keys  []string
	where map[string][]string
	at    int64
	open  bool
	kind  reviewgroups.Kind
}

func (d *issueDraft) add(m issueMention, key string) {
	n := d.members[m.ref]
	if n == nil {
		n = &issueNamed{where: map[string][]string{}}
		d.members[m.ref] = n
		d.refs = append(d.refs, m.ref)
	}
	n.at, n.open, n.kind = max(n.at, m.at), n.open || m.open, cmp.Or(n.kind, m.kind)
	if !slices.Contains(n.keys, key) {
		n.keys = append(n.keys, key)
	}
	for _, w := range m.where {
		if !slices.Contains(n.where[key], w) {
			n.where[key] = append(n.where[key], w)
		}
		d.firm = d.firm || slices.ContainsFunc(linearPlaces, func(p linearPlace) bool { return p.where == w && p.firm })
	}
}

// linearPlaces name where work named an issue, in reason order, and whether
// that place names it firmly (a branch, title, closing words such as "Fixes",
// a "Linear: KEY" line or issue link in a description, or a pull request)
// rather than in passing (a description or prompt).
var linearPlaces = []linearPlace{
	{"branch", "branch", true}, {"title", "title", true}, {"closes", "description's closing words", true}, {"pull_request", "pull requests", true},
	{"link", "description's Linear reference", true}, {"description", "description", false}, {"prompt", "prompts", false},
}

type linearPlace struct {
	where, words string
	firm         bool
}

// unit makes the draft a unit: its issues, then the pull requests and
// sessions naming them, each with why it belongs. Title and intent are the
// issue's, or the project's; both are text people wrote, which a review
// quotes.
func (d *issueDraft) unit(repository string, project bool) reviewgroups.Unit {
	keys := make([]string, 0, len(d.issues))
	for k := range d.issues {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareKeys)
	first := d.issues[keys[0]]
	days := int(IssueWindow.Hours() / 24)
	u := reviewgroups.Unit{Repository: repository, Kind: d.kind()}
	name := cmp.Or(strings.TrimSpace(first.Project), "Linear project")
	if project {
		u.Title = name
		u.Intent = brief(first.ProjectDescription)
		if u.Intent == "" {
			u.Intent = "The work on the Linear project " + u.Title + "."
		}
		u.Reasons = []string{
			fmt.Sprintf("Open pull requests, with pull requests and sessions of the last %d days, that name issues of the Linear project: %s.", days, someOf(keys)),
			"The title and intent are the Linear project's.",
		}
		if len(d.trees) > 0 {
			// The project, then its first tree: "Launch – Site: pages".
			root := d.trees[0]
			u.Title = name + " – " + cmp.Or(strings.TrimSpace(d.all[root].Title), root)
			if len(d.trees) > 1 {
				u.Title += fmt.Sprintf(" and %d more", len(d.trees)-1)
			}
			// A tree's root is named by key when it is the unit's, else
			// by title.
			var trees []string
			for _, root := range d.trees {
				if _, ok := d.issues[root]; ok {
					trees = append(trees, root)
				} else {
					trees = append(trees, strconv.Quote(cmp.Or(strings.TrimSpace(d.all[root].Title), root)))
				}
			}
			work := "the issues " + someOf(trees)
			if d.branched {
				work = "the sub-issue trees of " + someOf(trees)
			}
			u.Reasons = append(u.Reasons, fmt.Sprintf("The project has more open pull requests than a unit holds (%d); this is the work on %s.",
				reviewgroups.MaxUnitPullRequests, work))
		}
	} else {
		u.Title = cmp.Or(strings.TrimSpace(first.Title), first.Key)
		u.Intent = cmp.Or(brief(first.Description), u.Title)
		u.Reasons = []string{
			fmt.Sprintf("Open pull requests, with pull requests and sessions of the last %d days, that name the Linear issue %s.", days, first.Key),
			"The title and intent are the Linear issue's.",
		}
	}
	if d.of > 1 {
		u.Title = fmt.Sprintf("%s (%d of %d)", u.Title, d.part, d.of)
		u.Reasons = append(u.Reasons, fmt.Sprintf("Its %d open pull requests are more than a unit holds (%d); this is part %d of %d, by number.",
			d.open, reviewgroups.MaxUnitPullRequests, d.part, d.of))
	}
	for _, k := range keys {
		m := reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: k}, Method: MethodLinearIssue, Confidence: 1,
			Reason: "The Linear issue this unit is."}
		if project {
			m.Method, m.Reason = MethodInProject, "An issue of the Linear project "+name+" that the unit's work names."
		}
		u.Members = append(u.Members, m)
	}
	for _, ref := range d.refs {
		n := d.members[ref]
		slices.SortFunc(n.keys, compareKeys)
		m := reviewgroups.Member{Ref: ref, Method: MethodSessionNamed, Confidence: 0.7}
		if ref.Type == reviewgroups.MemberPullRequest {
			m.Method = MethodPullNamed
		}
		// Keys named in the same places are listed together, a few each.
		var places []string
		named := map[string][]string{}
		for _, k := range n.keys {
			var words []string
			for _, p := range linearPlaces {
				if slices.Contains(n.where[k], p.where) {
					words = append(words, p.words)
					if p.firm {
						m.Confidence = 0.9
					}
				}
			}
			w := joinAnd(words)
			if named[w] == nil {
				places = append(places, w)
			}
			named[w] = append(named[w], k)
		}
		var parts []string
		for _, w := range places {
			parts = append(parts, someOf(named[w])+" in its "+w)
		}
		m.Reason = "Names " + strings.Join(parts, "; ") + "."
		u.Members = append(u.Members, m)
	}
	return u
}

// kind is the kind most of the draft's sessions' scopes give (mostKind),
// else the one most of its issues' labels give (labelKind).
func (d *issueDraft) kind() reviewgroups.Kind {
	var kinds []reviewgroups.Kind
	for _, ref := range d.refs {
		if k := d.members[ref].kind; k != "" {
			kinds = append(kinds, k)
		}
	}
	if len(kinds) == 0 {
		keys := slices.SortedFunc(maps.Keys(d.issues), compareKeys)
		for _, k := range keys {
			if kind := labelKind(d.issues[k].Labels); kind != "" {
				kinds = append(kinds, kind)
			}
		}
	}
	return mostKind(kinds)
}

// labelKinds are the unit kinds of common Linear label names, lower-case.
var labelKinds = map[string]reviewgroups.Kind{
	"bug": reviewgroups.KindFix, "defect": reviewgroups.KindFix, "fix": reviewgroups.KindFix, "regression": reviewgroups.KindFix, "incident": reviewgroups.KindFix,
	"feature": reviewgroups.KindFeature, "improvement": reviewgroups.KindFeature, "enhancement": reviewgroups.KindFeature,
	"refactor": reviewgroups.KindRefactor, "tech debt": reviewgroups.KindRefactor, "cleanup": reviewgroups.KindRefactor,
	"chore": reviewgroups.KindChore, "maintenance": reviewgroups.KindChore, "documentation": reviewgroups.KindChore, "docs": reviewgroups.KindChore,
	"investigation": reviewgroups.KindInvestigation, "spike": reviewgroups.KindInvestigation, "research": reviewgroups.KindInvestigation,
}

// labelKind is the kind of an issue's first label that names one, "" for
// none.
func labelKind(labels []string) reviewgroups.Kind {
	for _, l := range labels {
		if kind, ok := labelKinds[strings.ToLower(strings.TrimSpace(l))]; ok {
			return kind
		}
	}
	return ""
}

// mostKind is the kind most often in kinds, the one that got there first
// on a tie, else a feature: a scoper without a model call takes its unit's
// kind from the scopes of the sessions in it.
func mostKind(kinds []reviewgroups.Kind) reviewgroups.Kind {
	var best reviewgroups.Kind
	count := map[reviewgroups.Kind]int{}
	for _, k := range kinds {
		count[k]++
		if count[k] > count[best] {
			best = k
		}
	}
	return cmp.Or(best, reviewgroups.KindFeature)
}

// ancestors are key's parent, its parent's, and so on, as far as issues
// has them. Linear keeps sub-issue trees acyclic; the bound only guards a
// loop.
func ancestors(issues map[string]TrackerIssue, key string) []string {
	var out []string
	for p := issues[key].Parent; p != "" && len(out) < 32; p = issues[p].Parent {
		out = append(out, p)
	}
	return out
}

// rootOf is the root of key's sub-issue tree: its last ancestor, else key.
func rootOf(issues map[string]TrackerIssue, key string) string {
	if a := ancestors(issues, key); len(a) > 0 {
		return a[len(a)-1]
	}
	return key
}

// maxAncestorReads bounds the rounds lookupWithAncestors reads parents in.
const maxAncestorReads = 4

// lookupWithAncestors reads keys and then, a level a request round, the
// parents of the issues read that it has not read, so sub-issue trees can be
// walked to their roots: a parent no work names still links a grandparent.
func lookupWithAncestors(ctx context.Context, lookup IssueTracker, keys []string) (map[string]TrackerIssue, error) {
	issues, err := lookup.LookupIssues(ctx, keys)
	if err != nil {
		return nil, err
	}
	for range maxAncestorReads {
		var parents []string
		for _, issue := range issues {
			if p := issue.Parent; p != "" && !slices.Contains(parents, p) {
				if _, ok := issues[p]; !ok {
					parents = append(parents, p)
				}
			}
		}
		if len(parents) == 0 {
			break
		}
		read, err := lookup.LookupIssues(ctx, parents)
		if err != nil {
			return nil, err
		}
		if len(read) == 0 {
			break
		}
		maps.Copy(issues, read)
	}
	return issues, nil
}

// maxListed bounds the items a reason lists (someOf).
const maxListed = 3

// someOf joins the first maxListed items as joinAnd does, and says how many
// more there are: "a, b, c and 25 more".
func someOf(items []string) string {
	if len(items) <= maxListed {
		return joinAnd(items)
	}
	return strings.Join(items[:maxListed], ", ") + fmt.Sprintf(" and %d more", len(items)-maxListed)
}

// joinAnd joins items as "a, b and c".
func joinAnd(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// compareKeys orders issue keys by team, then number.
func compareKeys(a, b string) int {
	ta, na, _ := strings.Cut(a, "-")
	tb, nb, _ := strings.Cut(b, "-")
	x, _ := strconv.Atoi(na)
	y, _ := strconv.Atoi(nb)
	return cmp.Or(strings.Compare(ta, tb), x-y)
}

// brief is the start of a description as a unit's intent: all of it when
// short, else its lines up to maxIssueIntent bytes, marked as cut.
func brief(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if len(text) <= maxIssueIntent {
		return text
	}
	cut := maxIssueIntent
	if i := strings.LastIndexByte(text[:cut], '\n'); i > maxIssueIntent/3 {
		cut = i
	}
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + " …"
}

// issueMentions reads the issue keys the repository's work since since
// names: each open pull request's, or one updated since, branch, title and
// description keys after closing words (maxBodyKeys at most), its other
// description keys when it names none of those, and each root session's
// scope keys, its prompts' only when its branches and pull requests name
// none, when its scope was extracted since.
func (s *Store) issueMentions(ctx context.Context, repository string, since int64) ([]issueMention, error) {
	out, err := s.pullMentions(ctx, repository, since)
	if err != nil {
		return nil, err
	}
	sessions, err := s.unitSessions(ctx, repository)
	if err != nil {
		return nil, err
	}
	return append(out, sessionMentions(sessions, since)...), nil
}

// pullMentions are issueMentions' pull request mentions: of open and
// merged pull requests, as a pull request closed unmerged is no work of
// the issue.
func (s *Store) pullMentions(ctx context.Context, repository string, since int64) ([]issueMention, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT number, title, body, head_ref, updated_at, state='open' FROM pull_request
WHERE repository=? COLLATE NOCASE AND (state='open' OR updated_at>=? AND merged_at IS NOT NULL) ORDER BY number`, repository, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []issueMention
	for rows.Next() {
		var number int
		var title, body, head string
		var updated int64
		var open bool
		if err := rows.Scan(&number, &title, &body, &head, &updated, &open); err != nil {
			return nil, err
		}
		ref := reviewgroups.PullRequestRef(number)
		named := map[string]int{}
		add := func(text, where string, limit int) {
			for _, r := range bundle.ExtractReferences(text, where) {
				if r.Kind != bundle.ReferenceIssueKey {
					continue
				}
				i, ok := named[r.Value]
				if !ok {
					if limit == 0 {
						continue
					}
					limit--
					i = len(out)
					named[r.Value] = i
					out = append(out, issueMention{ref: ref, key: r.Value, at: updated, open: open})
				}
				if !slices.Contains(out[i].where, where) {
					out[i].where = append(out[i].where, where)
				}
			}
		}
		add(bundle.BranchKeyText(head), "branch", -1)
		add(title, "title", -1)
		closes, links := closingRefs(body), linearReferences(body)
		add(refKeys(closes), "closes", maxBodyKeys)
		add(refKeys(links), "link", maxBodyKeys)
		// A key a description names only by links keeps their workspaces;
		// one it writes out, or a branch or title names, keeps none.
		linked, written := map[string][]string{}, map[string]bool{}
		for _, r := range append(closes, links...) {
			if r.workspace == "" {
				written[r.key] = true
			} else {
				linked[r.key] = append(linked[r.key], r.workspace)
			}
		}
		for key, i := range named {
			if !written[key] && !slices.ContainsFunc(out[i].where, func(w string) bool { return w != "closes" && w != "link" }) {
				out[i].workspaces = linked[key]
			}
		}
		// A description's other keys (a stack's dependencies, related work)
		// count only for a pull request that names no issue firmly.
		if len(named) == 0 {
			add(body, "description", maxBodyKeys)
		}
	}
	return out, rows.Err()
}

// sessionMentions are issueMentions' root session mentions.
func sessionMentions(sessions []unitSession, since int64) []issueMention {
	var out []issueMention
	for _, session := range sessions {
		at := session.scope.ExtractedAt.UnixMilli()
		if at < since {
			continue
		}
		// Keys only prompts name count only for a session whose branches
		// and pull requests name none.
		firm := slices.ContainsFunc(session.scope.IssueKeys, func(k ScopeIssueKey) bool { return !slices.Equal(k.Sources, []string{"prompt"}) })
		for _, k := range session.scope.IssueKeys {
			if firm && slices.Equal(k.Sources, []string{"prompt"}) {
				continue
			}
			out = append(out, issueMention{ref: reviewgroups.SessionRef(session.scope.SessionID), key: k.Key, where: k.Sources, at: at, kind: session.scope.Kind})
		}
	}
	return out
}

// closing matches Linear's closing words (close, fix, resolve, complete in
// any form) or "Part of", and the list of issue keys, Linear issue links or
// markdown links to them ("[KEY](link)", "[title](Linear issue link)") after
// them, separated by commas, "and" or "&".
var closing = regexp.MustCompile(`(?i)\b(?:clos(?:e[sd]?|ing)|fix(?:e[sd]|ing)?|resolv(?:e[sd]?|ing)|complet(?:e[sd]?|ing)|part of)\b[\s:]+(` +
	closingItem + `(?:\s*(?:,|&|\band\b)\s*` + closingItem + `)*)`)

// closingItem is one issue key or Linear issue link, with the link's title,
// or a markdown link: one whose text is a key, or one to a Linear issue.
const closingItem = `(?:\[[^\]\n]*\]\(https://linear\.app/[\w-]+/issue/[^)\s]*\)|\[[a-z][a-z0-9]*-[0-9]+\]\([^)\s]*\)|` +
	`(?:https://linear\.app/[\w-]+/issue/)?[a-z][a-z0-9]*-[0-9]+\b(?:/[\w-]*)?)`

// closingLink is a markdown link of a closing list: to a Linear issue, its
// address captured, else its text, the key.
var closingLink = regexp.MustCompile(`(?i)\[[^\]\n]*\]\((https://linear\.app/[\w-]+/issue/[^)\s]*)\)|\[([a-z][a-z0-9]*-[0-9]+)\]\([^)\s]*\)`)

var closingKey = regexp.MustCompile(`(?i)(?:https://linear\.app/([\w-]+)/issue/)?([a-z][a-z0-9]*-[0-9]+)\b(?:/[\w-]*)?`)

// issueRef is an issue key a description names, upper-cased, with the
// workspace of the link naming it ("" for a key written out).
type issueRef struct{ key, workspace string }

// closingRefs are the keys of text that follow closing words, in order.
func closingRefs(text string) []issueRef {
	var refs []issueRef
	for _, m := range closing.FindAllStringSubmatch(text, -1) {
		// A link counts once, by its address, or by its text when that is
		// not a Linear issue's.
		list := closingLink.ReplaceAllString(m[1], "$1$2")
		for _, k := range closingKey.FindAllStringSubmatch(list, -1) {
			refs = append(refs, issueRef{strings.ToUpper(k[2]), k[1]})
		}
	}
	return refs
}

// closingKeys is closingRefs' keys one to a line.
func closingKeys(text string) string { return refKeys(closingRefs(text)) }

// refKeys is refs' keys one to a line, in order, for
// bundle.ExtractReferences to read.
func refKeys(refs []issueRef) string {
	keys := make([]string, 0, len(refs))
	for _, r := range refs {
		keys = append(keys, r.key)
	}
	return strings.Join(keys, "\n")
}

// A Linear reference is a description line that is only issues: Linear
// issue links or "[KEY](link)", or, after a label such as "Linear:",
// "Issue:", "Ticket:" or "Tracking:" (which a list bullet may lead), those
// and issue keys, each list separated by commas, "and" or "&". A link in
// prose ("Blocked by …", "See … for the plan") or in a list ("## Related",
// "Depends on:") is none.
var (
	referenceLine = regexp.MustCompile(`(?i)^(?:(?:[-*+]\s+)?(linear(?:\s+issues?)?|issues?|tickets?|tracking)\s*:\s*)?(.+?)[.\s]*$`)
	referenceItem = regexp.MustCompile(`(?i)^(?:\[[^\]]*\]\(` + linearLink + `\)|` + linearLink + `|([a-z][a-z0-9]*-[0-9]+))$`)
	referenceSep  = regexp.MustCompile(`(?i)\s*(?:,|&|\s+and\s+)\s*`)
	linkText      = regexp.MustCompile(`\[[^\]]*\]\(`)
)

// linearLink is a Linear issue link, its workspace and key captured.
const linearLink = `https://linear\.app/([\w-]+)/issue/([a-z][a-z0-9]*-[0-9]+)(?:/[\w-]*)?/?`

var issueURL = regexp.MustCompile(`(?i)^` + linearLink)

// linearReferences are the keys a description's Linear references name,
// in order.
func linearReferences(text string) []issueRef {
	var out []issueRef
	for line := range strings.Lines(text) {
		m := referenceLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		var found []issueRef
		// A link's text (often the issue's title) may hold commas or "and".
		for _, item := range referenceSep.Split(linkText.ReplaceAllString(m[2], "[]("), -1) {
			i := referenceItem.FindStringSubmatch(item)
			if i == nil || i[5] != "" && m[1] == "" {
				// Not an issue, or a bare key without a label.
				found = nil
				break
			}
			switch {
			case i[2] != "":
				found = append(found, issueRef{strings.ToUpper(i[2]), i[1]})
			case i[4] != "":
				found = append(found, issueRef{strings.ToUpper(i[4]), i[3]})
			default:
				found = append(found, issueRef{strings.ToUpper(i[5]), ""})
			}
		}
		out = append(out, found...)
	}
	return out
}

// workspaceOf is the workspace of a Linear issue's link, "" when it is not
// one.
func workspaceOf(url string) string {
	if m := issueURL.FindStringSubmatch(url); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}
