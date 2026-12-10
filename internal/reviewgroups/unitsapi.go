package reviewgroups

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/baum-ai/baum/internal/integrations"
	"github.com/baum-ai/baum/internal/reviewindex"
)

// PullFacts is what the store that lists a repository's pull requests knows of
// one: its title, its state (open, closed or merged) and the issue keys its
// branch and title name.
type PullFacts struct {
	Title     string
	State     string
	IssueKeys []string
}

// SessionFacts is what is known of a root session: the agent that ran it and
// its scope's title.
type SessionFacts struct {
	Agent string
	Title string
}

// CommitFacts is what is known of a commit: its subject and author.
type CommitFacts struct {
	Subject string
	Author  string
}

// MemberFacts are the facts about a repository's pull requests, sessions and
// commits, by number, session ID and SHA; one the reader does not know is
// absent.
type MemberFacts struct {
	Pulls    map[int]PullFacts
	Sessions map[string]SessionFacts
	Commits  map[string]CommitFacts
}

// UnitsAPI serves GET /api/units: the review units a pull request is in, as
// its review page shows them. It has no authentication; the daemon mounts it
// behind its authenticated host.
type UnitsAPI struct {
	Store *Store
	// Index is the review index: a member pull request it lists has a review
	// page, and its title and state are the index's. Nil lists none.
	Index func(context.Context) (reviewindex.Snapshot, error)
	// Cached answers Linear issues by key from what was read lately, without
	// asking Linear: those found, by upper-case key, and the keys not read
	// lately. A key Linear did not find is in neither. Nil reads none.
	Cached func(keys []string) (map[string]integrations.Issue, []string)
	// Issues reads Linear issues by key from Linear, answering those it read
	// by upper-case key and the keys whose request to Linear failed, for
	// POST /api/units/issues; nil reads none. A key Linear does not know,
	// or any key while Linear is not connected, is in neither.
	Issues func(ctx context.Context, keys []string) (map[string]integrations.Issue, []string)
	// Failures answers what failed in the last run of a repository's
	// scopers, by scoper, for GET /api/units/scopers; nil answers none.
	Failures func(repository string) map[string]string
}

// maxIssueReads bounds the keys one POST /api/units/issues reads.
const maxIssueReads = 24

// UnitView is a unit as the pull request page shows it.
type UnitView struct {
	ID     string `json:"id"`
	Scoper string `json:"scoper"`
	// TakenFrom is the scoper a unit of the person's came from.
	TakenFrom string   `json:"taken_from,omitempty"`
	Kind      Kind     `json:"kind"`
	Title     string   `json:"title"`
	Intent    string   `json:"intent"`
	Reasons   []string `json:"reasons"`
	// Choice is why the chooser chose the unit, or which unit it chose
	// over it.
	Choice       string            `json:"choice"`
	PullRequests []UnitPullRequest `json:"pull_requests"`
	Issues       []UnitIssue       `json:"issues"`
	Sessions     []UnitSession     `json:"sessions"`
	// Commits are the unit's commits without a pull request, which approving
	// the unit approves in baum only and merging leaves alone.
	Commits []UnitCommit `json:"commits"`
	// Alternatives are, on GET /api/units/{id}, the units not chosen that
	// share its work (Store.Alternatives), each with the Choice that says
	// which unit was chosen over it and by which rule; ChosenOver marks
	// those it is this one, and ChosenWhy is then the rule.
	Alternatives []UnitView `json:"alternatives,omitempty"`
	ChosenOver   bool       `json:"chosen_over,omitempty"`
	ChosenWhy    string     `json:"chosen_why,omitempty"`
}

// Why is why a member is in its unit, as the member records it. A Linear
// issue a member pull request names has no member record: its method is
// named_by and its reason says which pull request names it.
type Why struct {
	Method     string  `json:"method"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

// UnitPullRequest is a member pull request. ReviewPage is whether the app
// lists it, so it has a review page; State is open, closed, merged or "" when
// unknown.
type UnitPullRequest struct {
	Number     int    `json:"number"`
	Title      string `json:"title"`
	State      string `json:"state"`
	URL        string `json:"url"`
	ReviewPage bool   `json:"review_page"`
	Why
}

// UnitIssue is a Linear issue of the unit; Title, State and URL are empty
// when Linear could not be read. Pending is an issue not read from Linear
// lately, which POST /api/units/issues reads.
type UnitIssue struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	State   string `json:"state"`
	URL     string `json:"url"`
	Pending bool   `json:"pending,omitempty"`
	Why
}

// UnitSession is a member root session.
type UnitSession struct {
	ID    string `json:"id"`
	Agent string `json:"agent"`
	Title string `json:"title"`
	Why
}

// UnitCommit is a member commit, one without a pull request: its subject
// and author when known, and its address on the repository's host.
type UnitCommit struct {
	SHA    string `json:"sha"`
	Title  string `json:"title"`
	Author string `json:"author"`
	URL    string `json:"url"`
	// Approved is whether a unit approval approved it, in baum.
	Approved bool `json:"approved"`
	Why
}

// Handler routes GET /api/units.
func (h *UnitsAPI) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/units", h.units)
	mux.HandleFunc("GET /api/units/{id}", h.unit)
	mux.HandleFunc("POST /api/units/issues", h.readIssues)
	mux.HandleFunc("GET /api/units/scopers", h.scopers)
	return mux
}

// scopers answers GET /api/units/scopers?repository=: {"failures": {scoper:
// error}}, what failed in the last run of each of the repository's scopers
// whose last run failed, so its settings say why a grouping made no units.
func (h *UnitsAPI) scopers(w http.ResponseWriter, r *http.Request) {
	failures := map[string]string{}
	if h.Failures != nil {
		if got := h.Failures(r.URL.Query().Get("repository")); got != nil {
			failures = got
		}
	}
	respond(w, http.StatusOK, map[string]any{"failures": failures})
}

func (h *UnitsAPI) units(w http.ResponseWriter, r *http.Request) {
	repository := r.URL.Query().Get("repository")
	number, err := strconv.Atoi(r.URL.Query().Get("pr"))
	if repository == "" || err != nil || number <= 0 {
		failure(w, http.StatusBadRequest, "invalid_request", "A repository and a pull request number are required.")
		return
	}
	units, err := h.Store.UnitsOfPullRequest(r.Context(), repository, number)
	if err != nil {
		failure(w, http.StatusInternalServerError, "internal", "The review units could not be read.")
		return
	}
	if len(units) > 0 {
		// The units' own spelling, which the other stores share.
		repository = units[0].Repository
	}
	views, err := h.views(r.Context(), repository, units)
	if err != nil {
		failure(w, http.StatusInternalServerError, "internal", "The review units could not be read.")
		return
	}
	respond(w, http.StatusOK, map[string]any{"units": views})
}

// unit answers GET /api/units/{id}: {"unit": UnitView}, as the unit's page
// shows it, with its alternatives, or {"combined_into": {"id","title"}} for a
// unit combined into another. A unit no longer shown that has saved
// versions (Store.Saved) is answered too, without alternatives: its page
// shows its saved reviews, read only. Saved comes before unit_removed, so a
// removed unit with saved reviews still opens. A live unit not shown
// without them, such as one left with fewer than two pull requests, is
// not_a_unit (404).
func (h *UnitsAPI) unit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	u, err := h.Store.Unit(r.Context(), id)
	shown := err == nil
	if errors.Is(err, ErrUnitNotFound) {
		// A unit combined into another leads to it.
		var into Unit
		if into, err = h.Store.CombinedInto(r.Context(), id); err == nil {
			respond(w, http.StatusOK, map[string]any{"combined_into": map[string]string{"id": into.ID, "title": into.Group().Name}})
			return
		}
		removed := errors.Is(err, ErrUnitRemoved)
		if errors.Is(err, ErrUnitNotFound) {
			var saved *Unit
			if _, saved, err = h.Store.Saved(r.Context(), id); err == nil {
				u = *saved
			}
		}
		switch {
		case err == nil:
		case removed && (errors.Is(err, ErrUnitNotFound) || errors.Is(err, ErrNotFound)):
			// Only a removed unit without saved reviews is known to be
			// gone for good.
			failure(w, http.StatusNotFound, "unit_removed", "The review unit was removed.")
			return
		case errors.Is(err, ErrUnitNotFound) || errors.Is(err, ErrNotFound):
			// A chosen unit left with fewer than two pull requests, without
			// saved reviews, is no unit now; one not chosen is not found.
			if live, _ := readUnits(r.Context(), h.Store.db, liveUnits, `id=? AND chosen=1 AND `+scoperUnits, id); len(live) > 0 {
				failure(w, http.StatusNotFound, "not_a_unit", "The review unit is no longer a unit.")
				return
			}
			failure(w, http.StatusNotFound, "not_found", "The review unit was not found.")
			return
		}
	}
	var alternatives []Unit
	if err == nil && shown {
		alternatives, err = h.Store.Alternatives(r.Context(), u)
	}
	var views []UnitView
	if err == nil {
		views, err = h.views(r.Context(), u.Repository, append([]Unit{u}, alternatives...))
	}
	if err != nil {
		failure(w, http.StatusInternalServerError, "internal", "The review unit could not be read.")
		return
	}
	views[0].Alternatives = views[1:]
	for i := range views[0].Alternatives {
		why, over := strings.CutPrefix(alternatives[i].Choice, chosenOver(u))
		// The person's own change needs no rule: the page says they chose it.
		if why = strings.TrimSpace(why); why == personWins {
			why = ""
		}
		views[0].Alternatives[i].ChosenOver, views[0].Alternatives[i].ChosenWhy = over, why
	}
	respond(w, http.StatusOK, map[string]any{"unit": views[0]})
}

// views describes units of repository with their members' titles, states and
// Linear issues.
func (h *UnitsAPI) views(ctx context.Context, repository string, units []Unit) ([]UnitView, error) {
	out := []UnitView{}
	if len(units) == 0 {
		return out, nil
	}
	var pulls []int
	var sessions, commits []string
	for _, u := range units {
		for _, m := range u.Members {
			switch m.Type {
			case MemberPullRequest:
				n, _ := strconv.Atoi(m.ID)
				pulls = append(pulls, n)
			case MemberSession:
				sessions = append(sessions, m.ID)
			case MemberCommit:
				commits = append(commits, m.ID)
			}
		}
	}
	facts := MemberFacts{}
	if h.Store.Facts != nil {
		var err error
		if facts, err = h.Store.Facts(ctx, repository, pulls, sessions, commits); err != nil {
			return nil, err
		}
	}
	listed := map[int]reviewindex.Entry{}
	if h.Index != nil {
		if snapshot, err := h.Index(ctx); err == nil {
			for _, e := range snapshot.Entries {
				if _, seen := listed[e.PullRequest.Number]; strings.EqualFold(e.PullRequest.Repository, repository) && (!seen || !e.Historical) {
					listed[e.PullRequest.Number] = e
				}
			}
		}
	}
	approved, err := h.Store.approvedCommits(ctx, repository, commits)
	if err != nil {
		return nil, err
	}
	for _, u := range units {
		v := UnitView{ID: u.ID, Scoper: u.Scoper, Kind: u.Kind, Title: u.Title, Intent: u.Intent, Reasons: u.Reasons, Choice: u.Choice, TakenFrom: u.TakenFrom,
			PullRequests: []UnitPullRequest{}, Issues: []UnitIssue{}, Sessions: []UnitSession{}, Commits: []UnitCommit{}}
		if v.Reasons == nil {
			v.Reasons = []string{}
		}
		for _, m := range u.Members {
			why := Why{Method: m.Method, Confidence: m.Confidence, Reason: m.Reason}
			switch m.Type {
			case MemberPullRequest:
				n, _ := strconv.Atoi(m.ID)
				p := UnitPullRequest{Number: n, Title: facts.Pulls[n].Title, State: facts.Pulls[n].State, URL: pullURL(repository, n), Why: why}
				if e, ok := listed[n]; ok {
					p.ReviewPage, p.Title, p.State = true, e.PullRequest.Title, pullState(e, p.State)
					if e.PullRequest.URL != "" {
						p.URL = e.PullRequest.URL
					}
				}
				v.PullRequests = append(v.PullRequests, p)
			case MemberSession:
				f := facts.Sessions[m.ID]
				v.Sessions = append(v.Sessions, UnitSession{ID: m.ID, Agent: f.Agent, Title: f.Title, Why: why})
			case MemberLinearIssue:
				v.Issues = append(v.Issues, UnitIssue{Key: strings.ToUpper(m.ID), Why: why})
			case MemberCommit:
				f := facts.Commits[m.ID]
				v.Commits = append(v.Commits, UnitCommit{SHA: m.ID, Title: f.Subject, Author: f.Author, URL: commitURL(repository, m.ID), Approved: approved[m.ID], Why: why})
			}
		}
		slices.SortStableFunc(v.PullRequests, func(a, b UnitPullRequest) int { return a.Number - b.Number })
		v.Issues = h.issues(v.Issues, v.PullRequests, facts)
		out = append(out, v)
	}
	return out, nil
}

// issues completes a unit's Linear issue members from what Linear answered
// lately and adds the issues its pull requests' branches and titles name,
// without asking Linear, so the units never wait on it. A member keeps its
// key when Linear did not find it; a named key is listed when Linear found
// it, so a title naming UTF-8 lists nothing. A key not read lately is
// pending, for the page to read when the unit is opened.
func (h *UnitsAPI) issues(members []UnitIssue, pulls []UnitPullRequest, facts MemberFacts) []UnitIssue {
	keys := []string{}
	named := map[string][]string{}
	for _, m := range members {
		keys = append(keys, m.Key)
	}
	for _, p := range pulls {
		for _, key := range facts.Pulls[p.Number].IssueKeys {
			key = strings.ToUpper(key)
			if !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
			if !slices.ContainsFunc(members, func(m UnitIssue) bool { return m.Key == key }) && !slices.Contains(named[key], "#"+strconv.Itoa(p.Number)) {
				named[key] = append(named[key], "#"+strconv.Itoa(p.Number))
			}
		}
	}
	if len(keys) == 0 || h.Cached == nil {
		return members
	}
	found, unread := h.Cached(keys)
	out := slices.Clone(members)
	for i, m := range out {
		if issue, ok := found[m.Key]; ok {
			out[i].Key, out[i].Title, out[i].State, out[i].URL = issue.Key, issue.Title, issue.State, issue.URL
		}
		out[i].Pending = slices.Contains(unread, m.Key)
	}
	for _, key := range keys {
		if len(named[key]) == 0 {
			continue
		}
		why := Why{Method: "named_by", Confidence: namedConfidence, Reason: "Named by the branch or title of " + strings.Join(named[key], ", ") + "."}
		if issue, ok := found[key]; ok && !slices.ContainsFunc(out, func(m UnitIssue) bool { return m.Key == issue.Key }) {
			out = append(out, UnitIssue{Key: issue.Key, Title: issue.Title, State: issue.State, URL: issue.URL, Why: why})
		} else if slices.Contains(unread, key) {
			out = append(out, UnitIssue{Key: key, Pending: true, Why: why})
		}
	}
	return out
}

// namedConfidence is how sure a branch or title naming an issue makes its
// pull request part of it, as the Linear scopers weigh it.
const namedConfidence = 0.9

// readIssues answers POST /api/units/issues {"keys":[...]}: the Linear issues
// Linear reads of at most maxIssueReads keys, by upper-case key, and as
// unread the keys whose request to Linear failed, which the page offers to
// read again. A key Linear does not know, or any key while Linear is not
// connected, is in neither.
func (h *UnitsAPI) readIssues(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Keys []string `json:"keys"`
	}
	if !decode(w, r, &req) {
		return
	}
	read, unread := map[string]integrations.Issue{}, []string{}
	if h.Issues != nil && len(req.Keys) > 0 {
		found, failed := h.Issues(r.Context(), req.Keys[:min(len(req.Keys), maxIssueReads)])
		if found != nil {
			read = found
		}
		unread = append(unread, failed...)
	}
	respond(w, http.StatusOK, map[string]any{"issues": read, "unread": unread})
}

// pullState is an index entry's state in lower case, a merged one "merged";
// an entry whose state the index does not know keeps fallback.
func pullState(e reviewindex.Entry, fallback string) string {
	switch state := strings.ToLower(e.PullRequest.State); state {
	case "", "unknown":
		return fallback
	default:
		return state
	}
}

// pullURL is a pull request's address on its host: owner/name is GitHub's,
// host/owner/name that host's.
func pullURL(repository string, number int) string {
	return repositoryURL(repository, "/pull/"+strconv.Itoa(number))
}

// commitURL is a commit's address on its host.
func commitURL(repository, sha string) string {
	return repositoryURL(repository, "/commit/"+sha)
}

func repositoryURL(repository, path string) string {
	switch len(strings.Split(repository, "/")) {
	case 2:
		return "https://github.com/" + repository + path
	case 3:
		return "https://" + repository + path
	}
	return ""
}
