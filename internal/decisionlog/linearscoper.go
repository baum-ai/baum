package decisionlog

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/integrations/linear"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// The names of the Linear scopers on the units they make, as a repository's
// settings pick them (repos.Settings.UnitScoper).
const (
	LinearIssueScoperName   = "linear_issue"
	LinearProjectScoperName = "linear_project"
)

// The methods a Linear scoper member records.
const (
	// MethodLinearIssue is the Linear issue a unit of the issue scoper is.
	MethodLinearIssue = "linear_issue"
	// MethodInProject is a Linear issue of the project a unit is.
	MethodInProject = "in_project"
	// MethodPullNamed is a pull request whose branch, title or description
	// names the issue.
	MethodPullNamed = "pr_named"
)

// Bounds of the Linear scopers.
const (
	// LinearWindow is how far back the Linear scopers read work: open pull
	// requests, and pull requests updated and sessions scoped since.
	LinearWindow = 30 * 24 * time.Hour
	// maxLinearKeys bounds the issue keys one run asks Linear for, the most
	// recently active first.
	maxLinearKeys = 500
	// maxBodyKeys bounds the keys one pull request's description adds.
	maxBodyKeys = 8
	// maxLinearIntent bounds the intent a unit takes from a description.
	maxLinearIntent = 600
)

// IssueLookup reads many Linear issues by key; *linear.Provider is one. An
// error means Linear could not be asked, not that an issue is missing.
type IssueLookup interface {
	LookupIssues(ctx context.Context, keys []string) (map[string]linear.Issue, error)
}

// LinearScoper is a review unit scoper over Linear (README.md, "Linear
// scopers"): a unit per Linear issue, or with Project a unit per Linear
// project, of the pull requests and root sessions that name its issues.
type LinearScoper struct {
	// Project makes a unit per Linear project instead of per issue.
	Project bool
	Store   *Store
	Units   *reviewgroups.Store
	Linear  IssueLookup

	mu sync.Mutex
}

// Name is the scoper's name on its units.
func (x *LinearScoper) Name() string {
	if x.Project {
		return LinearProjectScoperName
	}
	return LinearIssueScoperName
}

// Run scopes the repository's units and saves them, one run at a time. When
// Linear cannot be read the units stay as they are.
func (x *LinearScoper) Run(ctx context.Context, repository string) error {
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
	saved, err := x.Units.ReplaceUnits(ctx, repository, x.Name(), units)
	if err != nil {
		return err
	}
	if !sameUnits(current, saved) {
		_ = x.Store.changed(nil)
	}
	return nil
}

// linearMention is a pull request or root session naming an issue key, and
// where: "branch", "title" or "description" of a pull request, or a session
// scope's issue key sources ("prompt", "branch", "pull_request").
type linearMention struct {
	ref   reviewgroups.Ref
	key   string
	where []string
	// at is the mention's latest activity, in Unix milliseconds.
	at int64
}

// Scope returns a unit per Linear issue (or project) the window's pull
// requests and sessions name, keeping the IDs of current units of the same
// issues, else of removed ones.
func (x *LinearScoper) Scope(ctx context.Context, repository string, current []reviewgroups.Unit) ([]reviewgroups.Unit, error) {
	mentions, err := x.Store.linearMentions(ctx, repository, x.Store.now().Add(-LinearWindow).UnixMilli())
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
	keys = keys[:min(len(keys), maxLinearKeys)]
	issues, err := x.Linear.LookupIssues(ctx, keys)
	if err != nil {
		return nil, err
	}
	// Each unit is keyed by its issue's current identifier, or its project's
	// ID; text keys Linear does not know (UTF-8) make none.
	drafts := map[string]*linearDraft{}
	var order []string
	for _, m := range mentions {
		issue, ok := issues[m.key]
		group := issue.Key
		if x.Project {
			group = issue.ProjectID
		}
		if !ok || group == "" {
			continue
		}
		d := drafts[group]
		if d == nil {
			d = &linearDraft{issues: map[string]linear.Issue{}, members: map[reviewgroups.Ref]*linearNamed{}}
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
		for _, part := range drafts[group].parts() {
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

// linearDraft is one unit's issues and the work naming them.
type linearDraft struct {
	issues  map[string]linear.Issue
	members map[reviewgroups.Ref]*linearNamed
	refs    []reviewgroups.Ref
	// firm is whether a branch, title, closing words or pull request names
	// an issue.
	firm bool
	// part and of number a part cut from a draft with too many pull
	// requests (parts); of is 0 for a whole draft.
	part, of, pulls int
}

// parts cuts a draft whose work holds more than reviewgroups.MaxUnitPullRequests pull
// requests into the fewest parts of consecutive pull request numbers that
// fit, as even as they come, as the session scoper cuts one session's work.
// Each part holds the issues its pull requests name (the first also those
// only sessions name) and the sessions naming any of them.
func (d *linearDraft) parts() []*linearDraft {
	var pulls []reviewgroups.Ref
	for _, ref := range d.refs {
		if ref.Type == reviewgroups.MemberPullRequest {
			pulls = append(pulls, ref)
		}
	}
	n := (len(pulls) + reviewgroups.MaxUnitPullRequests - 1) / reviewgroups.MaxUnitPullRequests
	if n <= 1 {
		return []*linearDraft{d}
	}
	slices.SortFunc(pulls, func(a, b reviewgroups.Ref) int {
		x, _ := strconv.Atoi(a.ID)
		y, _ := strconv.Atoi(b.ID)
		return x - y
	})
	out := make([]*linearDraft, n)
	placed := map[string]bool{}
	for i := range out {
		part := &linearDraft{issues: map[string]linear.Issue{}, members: map[reviewgroups.Ref]*linearNamed{}, firm: true, part: i + 1, of: n, pulls: len(pulls)}
		for _, ref := range pulls[i*len(pulls)/n : (i+1)*len(pulls)/n] {
			part.members[ref], part.refs = d.members[ref], append(part.refs, ref)
			for _, k := range d.members[ref].keys {
				part.issues[k], placed[k] = d.issues[k], true
			}
		}
		out[i] = part
	}
	for k, issue := range d.issues {
		if !placed[k] {
			out[0].issues[k] = issue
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

// linearNamed is what one pull request or session named of a draft's
// issues: where it named each key.
type linearNamed struct {
	keys  []string
	where map[string][]string
}

func (d *linearDraft) add(m linearMention, key string) {
	n := d.members[m.ref]
	if n == nil {
		n = &linearNamed{where: map[string][]string{}}
		d.members[m.ref] = n
		d.refs = append(d.refs, m.ref)
	}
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
// that place names it firmly (a branch, title, closing words such as "Fixes"
// or a pull request) rather than in passing (a description or prompt).
var linearPlaces = []linearPlace{
	{"branch", "branch", true}, {"title", "title", true}, {"closes", "description's closing words", true}, {"pull_request", "pull requests", true},
	{"description", "description", false}, {"prompt", "prompts", false},
}

type linearPlace struct {
	where, words string
	firm         bool
}

// unit makes the draft a unit: its issues, then the pull requests and
// sessions naming them, each with why it belongs. Title and intent are the
// issue's, or the project's; both are text people wrote, which a review
// quotes.
func (d *linearDraft) unit(repository string, project bool) reviewgroups.Unit {
	keys := make([]string, 0, len(d.issues))
	for k := range d.issues {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, compareKeys)
	first := d.issues[keys[0]]
	u := reviewgroups.Unit{Repository: repository}
	if project {
		u.Title = cmp.Or(strings.TrimSpace(first.Project), "Linear project")
		u.Intent = brief(first.ProjectDescription)
		if u.Intent == "" {
			u.Intent = "The work on the Linear project " + u.Title + "."
		}
		u.Reasons = []string{
			fmt.Sprintf("Pull requests and sessions of the last %d days that name issues of the Linear project: %s.", int(LinearWindow.Hours()/24), strings.Join(keys, ", ")),
			"The title and intent are the Linear project's.",
		}
	} else {
		u.Title = cmp.Or(strings.TrimSpace(first.Title), first.Key)
		u.Intent = cmp.Or(brief(first.Description), u.Title)
		u.Reasons = []string{
			fmt.Sprintf("Pull requests and sessions of the last %d days that name the Linear issue %s.", int(LinearWindow.Hours()/24), first.Key),
			"The title and intent are the Linear issue's.",
		}
	}
	if d.of > 1 {
		u.Title = fmt.Sprintf("%s (%d of %d)", u.Title, d.part, d.of)
		u.Reasons = append(u.Reasons, fmt.Sprintf("Its %d pull requests are more than a unit holds (%d); this is part %d of %d, by number.",
			d.pulls, reviewgroups.MaxUnitPullRequests, d.part, d.of))
	}
	for _, k := range keys {
		m := reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberLinearIssue, ID: k}, Method: MethodLinearIssue, Confidence: 1,
			Reason: "The Linear issue this unit is."}
		if project {
			m.Method, m.Reason = MethodInProject, "An issue of the Linear project "+u.Title+" that the unit's work names."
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
		var parts []string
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
			parts = append(parts, k+" in its "+strings.Join(words, " and "))
		}
		m.Reason = "Names " + strings.Join(parts, "; ") + "."
		u.Members = append(u.Members, m)
	}
	return u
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
// short, else its lines up to maxLinearIntent bytes, marked as cut.
func brief(text string) string {
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if len(text) <= maxLinearIntent {
		return text
	}
	cut := maxLinearIntent
	if i := strings.LastIndexByte(text[:cut], '\n'); i > maxLinearIntent/3 {
		cut = i
	}
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + " …"
}

// linearMentions reads the issue keys the repository's work since since
// names: each open pull request's, or one updated since, branch, title and
// description keys after closing words (maxBodyKeys at most), its other
// description keys when it names none of those, and each root session's
// scope keys, its prompts' only when its branches and pull requests name
// none, when its scope was extracted since.
func (s *Store) linearMentions(ctx context.Context, repository string, since int64) ([]linearMention, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT number, title, body, head_ref, updated_at FROM pull_request
WHERE repository=? COLLATE NOCASE AND (state='open' OR updated_at>=?) ORDER BY number`, repository, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []linearMention
	for rows.Next() {
		var number int
		var title, body, head string
		var updated int64
		if err := rows.Scan(&number, &title, &body, &head, &updated); err != nil {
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
					out = append(out, linearMention{ref: ref, key: r.Value, at: updated})
				}
				if !slices.Contains(out[i].where, where) {
					out[i].where = append(out[i].where, where)
				}
			}
		}
		add(bundle.BranchKeyText(head), "branch", -1)
		add(title, "title", -1)
		add(closingKeys(body), "closes", maxBodyKeys)
		// A description's other keys (a stack's dependencies, related work)
		// count only for a pull request that names no issue firmly.
		if len(named) == 0 {
			add(body, "description", maxBodyKeys)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sessions, err := s.unitSessions(ctx, repository)
	if err != nil {
		return nil, err
	}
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
			out = append(out, linearMention{ref: reviewgroups.SessionRef(session.scope.SessionID), key: k.Key, where: k.Sources, at: at})
		}
	}
	return out, nil
}

// closing matches Linear's closing words (close, fix, resolve, complete in
// any form) or "Part of", and the list of issue keys or Linear issue links
// after them, separated by commas, "and" or "&".
var closing = regexp.MustCompile(`(?i)\b(?:clos(?:e[sd]?|ing)|fix(?:e[sd]|ing)?|resolv(?:e[sd]?|ing)|complet(?:e[sd]?|ing)|part of)\b[\s:]+(` +
	closingItem + `(?:\s*(?:,|&|\band\b)\s*` + closingItem + `)*)`)

// closingItem is one issue key or Linear issue link, with the link's title.
const closingItem = `(?:https://linear\.app/[\w-]+/issue/)?[a-z][a-z0-9]*-[0-9]+\b(?:/[\w-]*)?`

var closingKey = regexp.MustCompile(`(?i)(?:https://linear\.app/[\w-]+/issue/)?([a-z][a-z0-9]*-[0-9]+)\b(?:/[\w-]*)?`)

// closingKeys is the keys of text that follow closing words, upper-cased and
// one to a line, for bundle.ExtractReferences to read.
func closingKeys(text string) string {
	var keys []string
	for _, m := range closing.FindAllStringSubmatch(text, -1) {
		for _, k := range closingKey.FindAllStringSubmatch(m[1], -1) {
			keys = append(keys, strings.ToUpper(k[1]))
		}
	}
	return strings.Join(keys, "\n")
}
