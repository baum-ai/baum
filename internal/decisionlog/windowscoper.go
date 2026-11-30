package decisionlog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/integrations/linear"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewgroups"
)

// WindowScoperName names the time-window scoper on its units, as a
// repository's settings pick it (repos.Settings.UnitScoper).
const WindowScoperName = "time_window"

// The methods a time-window scoper member records.
const (
	// MethodMergedInWindow is a pull request merged in the window.
	MethodMergedInWindow = "merged_in_window"
	// MethodOpenInWindow is an open pull request last updated in the window.
	MethodOpenInWindow = "open_in_window"
	// MethodPushedInWindow is a commit of the default branch, in the window,
	// that no pull request holds.
	MethodPushedInWindow = "pushed_in_window"
)

// maxUnitCommits bounds the commits of one time-window unit, as
// reviewgroups.MaxUnitPullRequests bounds its pull requests: a unit's review reads its
// commits as evidence within reviewgroups.MaxUnitEvidence, so each keeps a
// few KiB of message, file list and patch.
const maxUnitCommits = 24

// windowCommitSchema keeps the subject of each commit a time-window unit holds,
// for the unit's page (UnitFacts).
const windowCommitSchema = `CREATE TABLE IF NOT EXISTS window_commit(
  repository TEXT NOT NULL, sha TEXT NOT NULL, subject TEXT NOT NULL, author TEXT NOT NULL, committed_at INTEGER NOT NULL,
  PRIMARY KEY(repository, sha));`

// CycleLookup reads a Linear team's cycles; *linear.Provider is one.
type CycleLookup interface {
	Cycles(ctx context.Context, team string, since, until time.Time) ([]linear.Cycle, error)
}

// Mainline lists the commits of a repository's default branch (its
// first-parent history) committed from since up to until, newest first.
// LocalMainline is the daemon's.
type Mainline func(ctx context.Context, repository, branch string, since, until time.Time) ([]gitlocal.LogCommit, error)

// WindowScoper is the time-window review unit scoper (README.md, "Time-window
// scoper"): a unit per sprint, the Linear cycle when Linear is connected and a
// team the repository's branches name has cycles, else a window of the
// repository's set length, of the pull requests merged in it and the commits
// that landed on the default branch in it without a pull request.
type WindowScoper struct {
	Store    *Store
	Units    *reviewgroups.Store
	Registry Registry
	// Cycles reads Linear cycles; nil uses date windows only.
	Cycles CycleLookup
	// Mainline reads the default branch's commits; nil reads none.
	Mainline Mainline

	mu sync.Mutex
}

// Name is the scoper's name on its units.
func (x *WindowScoper) Name() string { return WindowScoperName }

// Run scopes the repository's units and saves them, one run at a time. When
// Linear or the default branch cannot be read the units stay as they are.
func (x *WindowScoper) Run(ctx context.Context, repository string) error {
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

// window is one sprint: from start up to end.
type window struct {
	start, end time.Time
	cycle      *linear.Cycle
	days       int
	prs        []windowPull
	commits    []gitlocal.LogCommit
}

type windowPull struct {
	number int
	merged bool
	at     time.Time
	// title, head and base are its title and branches; base is "" when it
	// is the default branch.
	title, head, base string
}

// Scope returns the units of the current and the previous window of the
// last LinearWindow with work in them, keeping the IDs of the current units,
// else of removed ones, sharing most of their members.
func (x *WindowScoper) Scope(ctx context.Context, repository string, current []reviewgroups.Unit) ([]reviewgroups.Unit, error) {
	now := x.Store.now()
	since := now.Add(-LinearWindow)
	windows, err := x.windows(ctx, repository, since, now)
	if err != nil {
		return nil, err
	}
	// Recent work only: the sprint under way and the one that just ended.
	windows = windows[max(0, len(windows)-2):]
	links, kinds, err := x.Store.windowLinks(ctx, repository, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	place := func(at time.Time) *window {
		for i := range windows {
			if !at.Before(windows[i].start) && at.Before(windows[i].end) {
				return &windows[i]
			}
		}
		return nil
	}
	pulls, err := x.Store.windowPulls(ctx, repository, since.UnixMilli())
	if err != nil {
		return nil, err
	}
	for _, p := range pulls {
		if w := place(p.at); w != nil && !p.at.After(now) {
			w.prs = append(w.prs, p)
		}
	}
	commits, branch, err := x.unpulledCommits(ctx, repository, since, now)
	if err != nil {
		return nil, err
	}
	for _, c := range commits {
		at, err := time.Parse(time.RFC3339, c.Date)
		if err != nil {
			continue
		}
		if w := place(at); w != nil {
			w.commits = append(w.commits, c)
		}
	}
	var units []reviewgroups.Unit
	for _, w := range windows {
		units = append(units, w.units(repository, branch, links, kinds)...)
	}
	removed, err := x.Units.RemovedUnits(ctx, repository, x.Name())
	if err != nil {
		return nil, err
	}
	weight := func(m reviewgroups.Member) int {
		if m.AddedBy == x.Name() {
			return 1
		}
		return 0
	}
	carryIDs(units, current, weight)
	carryIDs(units, removed, weight)
	return units, nil
}

// windows are the sprints overlapping since to now: the Linear cycles of the
// first team the repository's branches name that has some, else windows of
// the repository's set length, starting on a Monday (UTC) every so many days.
// A failed Linear request fails; Linear not connected is no cycles.
func (x *WindowScoper) windows(ctx context.Context, repository string, since, now time.Time) ([]window, error) {
	if x.Cycles != nil {
		prefixes, err := x.Store.issuePrefixes(ctx, repository)
		if err != nil {
			return nil, err
		}
		// A prefix need not be a team (UTF of UTF-8): try the first few.
		for _, team := range prefixes[:min(len(prefixes), 3)] {
			cycles, err := x.Cycles.Cycles(ctx, team, since, now)
			if errors.Is(err, linear.ErrNotConnected) {
				break
			}
			if err != nil {
				return nil, err
			}
			if len(cycles) == 0 {
				continue
			}
			out := make([]window, len(cycles))
			for i := range cycles {
				out[i] = window{start: cycles[i].StartsAt, end: cycles[i].EndsAt, cycle: &cycles[i]}
			}
			return out, nil
		}
	}
	days := 0
	if x.Registry != nil {
		settings, _, err := x.Registry.RepositorySettings(ctx, repository)
		if err != nil {
			return nil, err
		}
		days = settings.WindowDays()
	}
	days = cmp.Or(days, repos.DefaultUnitWindowDays)
	length := time.Duration(days) * 24 * time.Hour
	// 2024-01-01 is a Monday.
	anchor := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	start := anchor.Add(since.Sub(anchor) / length * length)
	if start.After(since) {
		start = start.Add(-length)
	}
	var out []window
	for ; start.Before(now); start = start.Add(length) {
		out = append(out, window{start: start, end: start.Add(length), days: days})
	}
	return out, nil
}

// squashed matches the subject GitHub gives a squashed or merged pull request.
var squashed = regexp.MustCompile(`\(#\d+\)\s*$|^Merge pull request #\d+ `)

// unpulledCommits lists the default branch's commits from since to now that
// no pull request holds: neither a pull request's merge commit nor one of its
// commits, nor the rest of a rebase merge's run (the commits before its merge
// commit that GitHub committed with it, at the same second, at most the pull
// request's commits less one), nor a subject GitHub gives a squashed or
// merged pull request, nor a bot's. It keeps their subjects for the units'
// pages, and returns the branch read.
func (x *WindowScoper) unpulledCommits(ctx context.Context, repository string, since, now time.Time) ([]gitlocal.LogCommit, string, error) {
	if x.Mainline == nil {
		return nil, "", nil
	}
	branches, err := x.Store.defaultBranches(ctx, repository)
	if err != nil {
		return nil, "", err
	}
	var commits []gitlocal.LogCommit
	var branch string
	for _, b := range branches {
		if commits, err = x.Mainline(ctx, repository, b, since, now); err == nil {
			branch = b
			break
		}
	}
	if branch == "" {
		return nil, "", fmt.Errorf("reading the default branch of %s: %w", repository, err)
	}
	if len(commits) == 0 {
		return nil, branch, nil
	}
	shas := make([]any, 0, 2*len(commits)+2)
	shas = append(shas, repository)
	for _, c := range commits {
		shas = append(shas, c.SHA)
	}
	// held maps each commit a pull request holds to its pull request's
	// commit count when it is the pull request's merge commit, else to 0.
	held := map[string]int{}
	marks := strings.Repeat(",?", len(commits)-1)
	rows, err := x.Store.db.QueryContext(ctx, `SELECT p.merge_commit_sha, (SELECT COUNT(*) FROM pull_commit c WHERE c.repository=p.repository AND c.number=p.number)
FROM pull_request p WHERE p.repository=? COLLATE NOCASE AND p.merge_commit_sha IN (?`+marks+`)
UNION ALL SELECT sha, 0 FROM pull_commit WHERE repository=? COLLATE NOCASE AND sha IN (?`+marks+`)`, append(shas, shas...)...)
	if err != nil {
		return nil, "", err
	}
	for rows.Next() {
		var sha string
		var n int
		if err := rows.Scan(&sha, &n); err != nil {
			_ = rows.Close()
			return nil, "", err
		}
		held[strings.ToLower(sha)] = max(held[strings.ToLower(sha)], n)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, "", err
	}
	drop := make([]bool, len(commits))
	for i, c := range commits {
		n, ok := held[strings.ToLower(c.SHA)]
		if !ok {
			continue
		}
		drop[i] = true
		if len(c.Parents) > 1 {
			continue
		}
		// commits are newest first: a rebase merge's run follows its merge
		// commit, committed with it.
		for j := i + 1; j < len(commits) && (n == 0 || j-i < n); j++ {
			if commits[j].Committer != c.Committer || commits[j].Date != c.Date {
				break
			}
			drop[j] = true
		}
	}
	var kept []gitlocal.LogCommit
	for i, c := range commits {
		if !drop[i] && !squashed.MatchString(c.Subject) && !strings.Contains(c.Author, "[bot]") && !strings.Contains(c.Committer, "[bot]") {
			kept = append(kept, c)
		}
	}
	commits = kept
	tx, err := x.Store.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = tx.Rollback() }()
	for _, c := range commits {
		at, _ := time.Parse(time.RFC3339, c.Date)
		if _, err := tx.ExecContext(ctx, `INSERT INTO window_commit(repository, sha, subject, author, committed_at) VALUES (?,?,?,?,?)
ON CONFLICT(repository, sha) DO UPDATE SET subject=excluded.subject, author=excluded.author, committed_at=excluded.committed_at`,
			strings.ToLower(repository), c.SHA, c.Subject, c.Author, at.UnixMilli()); err != nil {
			return nil, "", err
		}
	}
	return commits, branch, tx.Commit()
}

// windowPulls are the repository's pull requests, not by bots, merged since,
// or open, not a draft and updated since: each at when it merged or was last
// updated.
func (s *Store) windowPulls(ctx context.Context, repository string, since int64) ([]windowPull, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT number, merged_at IS NOT NULL, COALESCE(merged_at, updated_at), title, head_ref,
CASE WHEN base_ref=default_branch THEN '' ELSE base_ref END FROM pull_request
WHERE repository=? COLLATE NOCASE AND bot=0 AND (merged_at>=? OR (state='open' AND draft=0 AND updated_at>=?)) ORDER BY number`, repository, since, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []windowPull
	for rows.Next() {
		var p windowPull
		var at int64
		if err := rows.Scan(&p.number, &p.merged, &at, &p.title, &p.head, &p.base); err != nil {
			return nil, err
		}
		p.at = time.UnixMilli(at)
		out = append(out, p)
	}
	return out, rows.Err()
}

// windowLinks reads what links the repository's pull requests: by number,
// the Linear issue keys a branch, title or closing words name ("issue:KEY")
// and the root sessions that opened it or made commits in it
// ("session:ID"), with those sessions' kinds.
func (s *Store) windowLinks(ctx context.Context, repository string, since int64) (map[int][]string, map[int][]reviewgroups.Kind, error) {
	links, kinds := map[int][]string{}, map[int][]reviewgroups.Kind{}
	mentions, err := s.linearMentions(ctx, repository, since)
	if err != nil {
		return nil, nil, err
	}
	for _, m := range mentions {
		firm := slices.ContainsFunc(linearPlaces, func(p linearPlace) bool { return p.firm && slices.Contains(m.where, p.where) })
		if n, err := strconv.Atoi(m.ref.ID); err == nil && m.ref.Type == reviewgroups.MemberPullRequest && firm {
			links[n] = append(links[n], "issue:"+m.key)
		}
	}
	sessions, err := s.unitSessions(ctx, repository)
	if err != nil {
		return nil, nil, err
	}
	for _, session := range sessions {
		for _, p := range session.pulls {
			links[p.Number] = append(links[p.Number], "session:"+session.scope.SessionID)
			if session.scope.Kind != "" {
				kinds[p.Number] = append(kinds[p.Number], session.scope.Kind)
			}
		}
	}
	return links, kinds, nil
}

// units makes the window's units. Pull requests linked by a Linear issue, a
// session (links) or a stack (one based on another's branch) make a unit of
// their own; the rest, with the commits, are cut by time (windowParts).
// Each unit's kind is the one most of its pull requests' sessions give.
func (w window) units(repository, branch string, links map[int][]string, kinds map[int][]reviewgroups.Kind) []reviewgroups.Unit {
	if len(w.prs) == 0 && len(w.commits) == 0 {
		return nil
	}
	branch = cmp.Or(branch, "the default branch")
	// Union the pull requests sharing a link, the first holder of each.
	root := make([]int, len(w.prs))
	find := func(i int) int {
		for root[i] != i {
			i = root[i]
		}
		return i
	}
	holder := map[string]int{}
	shared := map[string]bool{}
	for i, p := range w.prs {
		root[i] = i
		keys := append(slices.Clone(links[p.number]), "branch:"+p.head)
		if p.base != "" {
			keys = append(keys, "branch:"+p.base)
		}
		for _, k := range keys {
			if j, ok := holder[k]; ok {
				root[find(i)], shared[k] = find(j), true
			} else {
				holder[k] = i
			}
		}
	}
	groups := map[int][]windowPull{}
	var order []int
	for i, p := range w.prs {
		r := find(i)
		if groups[r] == nil {
			order = append(order, r)
		}
		groups[r] = append(groups[r], p)
	}
	span := w.span()
	title, intent := span, ""
	reasons := []string{}
	if w.cycle != nil {
		title = cmp.Or(strings.TrimSpace(w.cycle.Name), fmt.Sprintf("%s cycle %d", w.cycle.Team, w.cycle.Number)) + " · " + span
		intent = brief(w.cycle.Description)
		reasons = append(reasons, fmt.Sprintf("The work of the Linear cycle %s of team %s (%s): pull requests merged in it, open ones updated in it, and commits that landed on %s in it without a pull request.",
			cmp.Or(strings.TrimSpace(w.cycle.Name), strconv.Itoa(w.cycle.Number)), w.cycle.Team, span, branch))
	} else {
		reasons = append(reasons, fmt.Sprintf("The work of the %d-day window %s: pull requests merged in it, open ones updated in it, and commits that landed on %s in it without a pull request.", w.days, span, branch),
			"Windows start on a Monday (UTC) and are as long as the repository's settings say; with Linear connected, a team's cycles are the windows.")
	}
	var out []reviewgroups.Unit
	add := func(title string, extra []string, parts [][]reviewgroups.Member, prs, commits int) {
		for i, members := range parts {
			u := reviewgroups.Unit{Repository: repository, Title: title, Reasons: append(slices.Clone(reasons), extra...), Members: members}
			u.Intent = cmp.Or(intent, windowWork("The work of "+span, members, branch))
			var unitKinds []reviewgroups.Kind
			for _, number := range u.PullRequests() {
				unitKinds = append(unitKinds, kinds[number]...)
			}
			u.Kind = mostKind(unitKinds)
			if len(parts) > 1 {
				u.Title = fmt.Sprintf("%s (%d of %d)", title, i+1, len(parts))
				var held []string
				if prs > 0 {
					held = append(held, plural(prs, "pull request", "pull requests"))
				}
				if commits > 0 {
					held = append(held, plural(commits, "commit", "commits"))
				}
				u.Reasons = append(u.Reasons, fmt.Sprintf("Its %s are more than a unit holds (%d pull requests and %d commits); this is part %d of %d, by time.",
					joinAnd(held), reviewgroups.MaxUnitPullRequests, maxUnitCommits, i+1, len(parts)))
			}
			out = append(out, u)
		}
	}
	var rest []windowPull
	for _, r := range order {
		group := groups[r]
		if len(group) == 1 {
			rest = append(rest, group[0])
			continue
		}
		var issues []string
		var session, stack bool
		for _, p := range group {
			for _, k := range append(slices.Clone(links[p.number]), "branch:"+p.head, "branch:"+p.base) {
				switch kind, value, _ := strings.Cut(k, ":"); {
				case !shared[k]:
				case kind == "issue" && !slices.Contains(issues, value):
					issues = append(issues, value)
				case kind == "session":
					session = true
				case kind == "branch":
					stack = true
				}
			}
		}
		var by []string
		if len(issues) > 0 {
			slices.SortFunc(issues, compareKeys)
			by = append(by, "name the Linear issue "+strings.Join(issues, ", "))
		}
		if session {
			by = append(by, "came from the same agent session")
		}
		if stack {
			by = append(by, "are stacked on each other's branches")
		}
		// The first pull request opened leads the title.
		lead := group[0]
		add(title+" · "+cmp.Or(strings.TrimSpace(lead.title), fmt.Sprintf("#%d", lead.number)),
			[]string{"Its pull requests belong together: they " + joinAnd(by) + "."}, w.parts(group, nil, branch), len(group), 0)
	}
	if len(rest) > 0 || len(w.commits) > 0 {
		var extra []string
		if len(rest) < len(w.prs) {
			extra = append(extra, "Its pull requests share no Linear issue, session or stack with others of the window.")
		}
		add(title, extra, w.parts(rest, w.commits, branch), len(rest), len(w.commits))
	}
	return out
}

// parts cuts pull requests and commits into the fewest parts that fit
// reviewgroups.MaxUnitPullRequests pull requests and maxUnitCommits
// commits, by time (pull requests at when they merged or were last
// updated), as even as the members that need the most parts come.
func (w window) parts(prs []windowPull, commits []gitlocal.LogCommit, branch string) [][]reviewgroups.Member {
	type item struct {
		at     time.Time
		pull   *windowPull
		commit *gitlocal.LogCommit
	}
	items := make([]item, 0, len(prs)+len(commits))
	for i := range prs {
		items = append(items, item{at: prs[i].at, pull: &prs[i]})
	}
	for i := range commits {
		at, _ := time.Parse(time.RFC3339, commits[i].Date)
		items = append(items, item{at: at, commit: &commits[i]})
	}
	slices.SortStableFunc(items, func(a, b item) int { return a.at.Compare(b.at) })
	// The kind of member that needs more parts sets their sizes, evenly; the
	// other only keeps within its bound.
	byPulls, byCommits := (len(prs)+reviewgroups.MaxUnitPullRequests-1)/reviewgroups.MaxUnitPullRequests, (len(commits)+maxUnitCommits-1)/maxUnitCommits
	perPull, perCommit := reviewgroups.MaxUnitPullRequests, maxUnitCommits
	if byPulls >= byCommits {
		perPull = (len(prs) + byPulls - 1) / max(byPulls, 1)
	} else {
		perCommit = (len(commits) + byCommits - 1) / byCommits
	}
	var parts [][]reviewgroups.Member
	pulls, ncommits := 0, 0
	for _, it := range items {
		full := (it.pull != nil && pulls == perPull) || (it.commit != nil && ncommits == perCommit)
		if len(parts) == 0 || full {
			parts, pulls, ncommits = append(parts, nil), 0, 0
		}
		var m reviewgroups.Member
		switch {
		case it.pull != nil && it.pull.merged:
			pulls++
			m = reviewgroups.Member{Ref: reviewgroups.PullRequestRef(it.pull.number), Method: MethodMergedInWindow, Confidence: 1,
				Reason: "Merged on " + it.at.UTC().Format("Jan 2") + "."}
		case it.pull != nil:
			pulls++
			m = reviewgroups.Member{Ref: reviewgroups.PullRequestRef(it.pull.number), Method: MethodOpenInWindow, Confidence: 0.8,
				Reason: "Open, last updated on " + it.at.UTC().Format("Jan 2") + "."}
		default:
			ncommits++
			m = reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: it.commit.SHA}, Method: MethodPushedInWindow, Confidence: 0.9,
				Reason: fmt.Sprintf("Landed on %s on %s, in no pull request.", branch, it.at.UTC().Format("Jan 2"))}
		}
		parts[len(parts)-1] = append(parts[len(parts)-1], m)
	}
	return parts
}

// windowWork says what members hold: "<lead>: 2 pull requests merged, 1
// open pull request and 3 commits that landed on main without a pull
// request."
func windowWork(lead string, members []reviewgroups.Member, branch string) string {
	var merged, open, commits int
	for _, m := range members {
		switch m.Method {
		case MethodMergedInWindow:
			merged++
		case MethodOpenInWindow:
			open++
		case MethodPushedInWindow:
			commits++
		}
	}
	var parts []string
	if merged > 0 {
		parts = append(parts, plural(merged, "pull request", "pull requests")+" merged")
	}
	if open > 0 {
		parts = append(parts, plural(open, "open pull request", "open pull requests"))
	}
	if commits > 0 {
		parts = append(parts, plural(commits, "commit", "commits")+" that landed on "+branch+" without a pull request")
	}
	return lead + ": " + joinAnd(parts) + "."
}

// joinAnd joins items as "a, b and c".
func joinAnd(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// span is the window's days, its last day included: "Nov 16 – Nov 29, 2026".
func (w window) span() string {
	last := w.end.Add(-time.Nanosecond).UTC()
	return w.start.UTC().Format("Jan 2") + " – " + last.Format("Jan 2, 2006")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// LocalMainline is the daemon's Mainline: it fetches the branch from the
// first available clone's remote for the repository into gitlocal.DefaultRef
// and lists its first-parent history there, the latest
// gitlocal.MaxFirstParentCommits commits.
func LocalMainline(registry FeatureRegistry) Mainline {
	return func(ctx context.Context, repository, branch string, since, until time.Time) ([]gitlocal.LogCommit, error) {
		list, err := registry.Repositories(ctx)
		if err != nil {
			return nil, err
		}
		for _, r := range list {
			if !strings.EqualFold(r.Repository, repository) {
				continue
			}
			for _, c := range r.Clones {
				if !c.Available {
					continue
				}
				clone, remote, err := openClone(ctx, c.Path, repository)
				if err != nil {
					return nil, err
				}
				defer func() { _ = clone.Close() }()
				head, err := clone.FetchBranch(ctx, remote, branch)
				if err != nil {
					return nil, err
				}
				commits, _, err := clone.FirstParentLog(ctx, head, since, until, gitlocal.MaxFirstParentCommits)
				return commits, err
			}
		}
		return nil, fmt.Errorf("no available clone of %s", repository)
	}
}
