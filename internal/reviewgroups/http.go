package reviewgroups

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/internal/repos"
	"github.com/baum-ai/baum/internal/reviewindex"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/internal/tileview"
	"github.com/baum-ai/baum/internal/uistate"
	"github.com/baum-ai/baum/internal/viewserver"
	"github.com/baum-ai/baum/review"
	"github.com/baum-ai/baum/reviewv2"
	"github.com/baum-ai/baum/tiles"
)

// Registry is the part of *repos.Registry the handler reads: the picked
// repositories and their clones.
type Registry interface {
	Repositories(context.Context) ([]repos.Repository, error)
}

// API serves /api/groups. It has no authentication; the daemon mounts it
// behind its authenticated host.
type API struct {
	Store    *Store
	Registry Registry
	// Index is the review index, for the members' current heads; nil leaves
	// every head unknown, so no group reads as outdated.
	Index func(context.Context) (reviewindex.Snapshot, error)
	// Changed is called after every mutation.
	Changed func()
	// Patch reads one file's patch; nil uses a locallink.Patcher.
	Patch func(context.Context, locallink.PatchRequest) (locallink.PatchResult, error)
	// File reads one file at a commit; nil uses locallink.ReadFile.
	File func(context.Context, locallink.FileRequest) (locallink.FileResult, error)
	// Media reads one image or video at a commit; nil uses
	// locallink.ReadMedia.
	Media func(context.Context, locallink.FileRequest) (locallink.MediaResult, error)
	// Reviews keeps each pull request's review record, where approving a
	// unit records its approvals; nil refuses approving one.
	Reviews *uistate.Store
	// Reviewer posts a unit's approvals to GitHub when asked; nil refuses
	// posting them.
	Reviewer Reviewer
	// Rescope runs the named scopers of the repository and chooses again,
	// after a person's change of a unit: at once for "Use this grouping",
	// after the answer for the other changes (rescope). nil leaves it to the
	// scopers' next run.
	Rescope func(ctx context.Context, repository string, scopers []string)

	// rescoping counts the Rescope runs a change started and has not ended;
	// they run in life, which Close cancels.
	rescoping sync.WaitGroup
	lifeOnce  sync.Once
	life      context.Context
	stop      context.CancelFunc

	patches chan struct{}
	// patcher is the Patcher Handler made when Patch was nil; Close closes it.
	patcher *locallink.Patcher
}

// Close closes the clones the API's own Patcher keeps open. A Patch the
// caller supplied is the caller's to close.
func (h *API) Close() {
	if h.patcher != nil {
		h.patcher.Close()
	}
	// Rescope runs still going stop and are waited for, before the stores
	// they write close.
	h.lifetime()
	h.stop()
	h.rescoping.Wait()
}

// lifetime is the context of the API's own work after an answer, which
// Close cancels.
func (h *API) lifetime() context.Context {
	h.lifeOnce.Do(func() { h.life, h.stop = context.WithCancel(context.Background()) })
	return h.life
}

// View is a group as the API answers it. A stack group has no combined
// review: its Summary reports no versions, with the riskiest member's
// risk_score, and its Overview says what its page shows. A review unit,
// read as a group (Reviewable), says what it is about in Unit.
type View struct {
	Group
	Summary
	Outdated bool `json:"outdated"`
	// Approved are a group's or a stack's members the reader approved at
	// their current head (approvedOf); a unit's are Unit.Approved.
	Approved []int      `json:"approved,omitempty"`
	Overview *Overview  `json:"overview,omitempty"`
	Unit     *UnitAbout `json:"unit,omitempty"`
	// ReadOnly is a unit no longer shown (Store.Saved): its page shows its
	// saved reviews and changes nothing.
	ReadOnly bool `json:"read_only,omitempty"`
}

// UnitAbout is what a review unit's view adds to a group's: its kind, intent
// and scoper. Its members and why they are in it are GET /api/units/{id}'s.
type UnitAbout struct {
	Kind   Kind   `json:"kind"`
	Intent string `json:"intent"`
	Scoper string `json:"scoper"`
	// Commits counts its commits without a pull request.
	Commits int `json:"commits"`
	// Merged and Closed are its pull requests that merged or closed
	// unmerged, Unread its merged ones without a saved review, which its
	// review does not read and which count toward no unit (Unit.isUnit),
	// Approved its open ones the reader approved at their current
	// head and Own the reader's own open ones not approved (SkipOwn): what
	// is left to review is the rest.
	Merged   []int `json:"merged"`
	Closed   []int `json:"closed"`
	Unread   []int `json:"unread"`
	Approved []int `json:"approved"`
	Own      []int `json:"own"`
}

// unitView is a review unit's view as a group with summary: states are its
// members' states (memberStates), records the review records
// (reviewRecords), own the reader's pull requests (Authored) and reviewed
// those with a saved review (savedReviews; nil when not known).
func unitView(g Group, u Unit, summary Summary, current map[int]string, states map[int]string, records map[string]uistate.Record, own, reviewed map[int]bool) View {
	about := &UnitAbout{Kind: u.Kind, Intent: u.Intent, Scoper: u.Scoper, Commits: len(u.Commits()), Merged: []int{}, Closed: []int{}, Unread: []int{}, Approved: []int{}, Own: []int{}}
	// verdicts are the open members with a known head, by what the reader
	// did about each (UnitOutdated).
	closed, verdicts := map[int]bool{}, map[int]string{}
	for _, n := range g.Members {
		switch states[n] {
		case StateMerged:
			about.Merged = append(about.Merged, n)
			if reviewed != nil && !reviewed[n] {
				about.Unread = append(about.Unread, n)
			}
		case StateClosed:
			about.Closed = append(about.Closed, n)
			closed[n] = true
		default:
			if current[n] == "" {
				break
			}
			verdicts[n] = memberVerdict(records[reviewKey(g.Repository, n)].Value, current[n], own[n])
			switch verdicts[n] {
			case SkipApproved:
				about.Approved = append(about.Approved, n)
			case SkipOwn:
				about.Own = append(about.Own, n)
			}
		}
	}
	// A commit that joined or left since the version outdates it too.
	commits := len(summary.Reviewed) > 0 && !sameSet(u.Commits(), summary.ReviewedCommits)
	return View{Group: g, Summary: summary, Outdated: commits || UnitOutdated(g.Members, summary.Reviewed, current, closed, verdicts, summary.ReviewedApproved), Unit: about}
}

const maxPatchReads = 4

// Handler routes /api/groups.
func (h *API) Handler() http.Handler {
	h.patches = make(chan struct{}, maxPatchReads)
	if h.Patch == nil {
		h.patcher = new(locallink.Patcher)
		h.Patch = h.patcher.Patch
	}
	if h.File == nil {
		h.File = locallink.ReadFile
	}
	if h.Media == nil {
		h.Media = locallink.ReadMedia
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/groups", h.list)
	mux.HandleFunc("POST /api/groups", h.create)
	mux.HandleFunc("GET /api/groups/{id}", h.get)
	mux.HandleFunc("PATCH /api/groups/{id}", h.update)
	mux.HandleFunc("DELETE /api/groups/{id}", h.remove)
	mux.HandleFunc("POST /api/groups/{id}/combine", h.combine)
	mux.HandleFunc("POST /api/groups/{id}/split", h.split)
	mux.HandleFunc("POST /api/groups/{id}/use", h.use)
	mux.HandleFunc("GET /api/groups/{id}/versions", h.versions)
	mux.HandleFunc("GET /api/groups/{id}/document", h.document)
	mux.HandleFunc("GET /api/groups/{id}/patch", h.patch)
	mux.HandleFunc("GET /api/groups/{id}/file", h.file)
	mux.HandleFunc("GET /api/groups/{id}/media", h.media)
	mux.HandleFunc("GET /api/groups/{id}/attachments/{attachment}", h.attachment)
	mux.HandleFunc("POST /api/groups/{id}/approve", h.approve)
	return mux
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func failure(w http.ResponseWriter, status int, code, message string) {
	respond(w, status, map[string]string{"code": code, "message": message})
}

// fail answers an error of the store or the rules.
func fail(w http.ResponseWriter, err error) {
	var refused *InvalidError
	switch {
	case errors.As(err, &refused):
		failure(w, http.StatusBadRequest, refused.Code, refused.Message)
	case errors.Is(err, ErrNotFound), errors.Is(err, store.ErrNotFound):
		failure(w, http.StatusNotFound, "not_found", "The review group or its review was not found.")
	case errors.Is(err, ErrConflict):
		failure(w, http.StatusConflict, "conflict", err.Error())
	default:
		failure(w, http.StatusInternalServerError, "internal", "The review group could not be read or saved.")
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		failure(w, http.StatusBadRequest, CodeInvalid, "The request is not valid JSON for this route.")
		return false
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		failure(w, http.StatusBadRequest, CodeInvalid, "Send one JSON request.")
		return false
	}
	return true
}

func (h *API) changed() {
	if h.Changed != nil {
		h.Changed()
	}
}

// snapshot is the review index, empty without one or when it cannot be read.
func (h *API) snapshot(ctx context.Context) reviewindex.Snapshot {
	if h.Index == nil {
		return reviewindex.Snapshot{}
	}
	snapshot, err := h.Index(ctx)
	if err != nil {
		return reviewindex.Snapshot{}
	}
	return snapshot
}

// heads are the open pull requests' current heads by repository identity.
func heads(snapshot reviewindex.Snapshot) map[string]map[int]string {
	out := map[string]map[int]string{}
	for _, entry := range snapshot.Entries {
		if entry.Historical || entry.PullRequest.HeadSHA == "" {
			continue
		}
		repository := strings.ToLower(entry.PullRequest.Repository)
		if out[repository] == nil {
			out[repository] = map[int]string{}
		}
		out[repository][entry.PullRequest.Number] = entry.PullRequest.HeadSHA
	}
	return out
}

// Authored are the reader's own pull requests the review index lists, by
// repository: a unit approval leaves them (SkipOwn).
func Authored(snapshot reviewindex.Snapshot) map[string]map[int]bool {
	out := map[string]map[int]bool{}
	for _, entry := range snapshot.Entries {
		if !entry.PullRequest.AuthoredByMe {
			continue
		}
		repository := strings.ToLower(entry.PullRequest.Repository)
		if out[repository] == nil {
			out[repository] = map[int]bool{}
		}
		out[repository][entry.PullRequest.Number] = true
	}
	return out
}

// memberStates are a repository's pull requests' states ("open", "merged"
// or "closed"), as Facts reads them; none without Facts or when it fails,
// since they only mark a unit review outdated and count a unit's done work.
func (h *API) memberStates(ctx context.Context, repository string, pulls []int) map[int]string {
	if h.Store.Facts == nil || len(pulls) == 0 {
		return nil
	}
	facts, err := h.Store.Facts(ctx, repository, pulls, nil, nil)
	if err != nil {
		slog.Debug("review groups: read unit members' states", "repository", repository, "error", err)
		return nil
	}
	out := map[int]string{}
	for number, pull := range facts.Pulls {
		out[number] = pull.State
	}
	return out
}

// savedReviews are a repository's pull requests with a saved review
// (Store.Reviewed); nil when that is not known.
func (h *API) savedReviews(ctx context.Context, repository string) map[int]bool {
	if h.Store.Reviewed == nil {
		return nil
	}
	reviewed, err := h.Store.Reviewed(ctx, repository)
	if err != nil {
		slog.Debug("review groups: read saved reviews", "repository", repository, "error", err)
		return nil
	}
	return reviewed
}

// reviewRecords are the pull requests' review records by key; none without
// Reviews or when they cannot be read, since they only count a unit's
// approved members.
func (h *API) reviewRecords() map[string]uistate.Record {
	if h.Reviews == nil {
		return nil
	}
	records, err := h.Reviews.Records("review")
	if err != nil {
		return nil
	}
	return records
}

// approvedOf are those of a repository's pull requests the reader approved
// at their current head, by their review records.
func approvedOf(repository string, pulls []int, current map[int]string, records map[string]uistate.Record) []int {
	var out []int
	for _, n := range pulls {
		if approvedAt(records[reviewKey(repository, n)].Value, current[n]) {
			out = append(out, n)
		}
	}
	return out
}

// view answers one group. A stack group's combined review versions, which
// releases before stack overviews wrote, stay stored but are not reported.
// unit is the review unit g is, as Reviewable reads it; nil for a group.
func (h *API) view(ctx context.Context, g Group, unit *Unit, snapshot reviewindex.Snapshot) (View, error) {
	if g.Stack {
		summary, err := h.Store.StackSummary(ctx, g.ID)
		if err != nil {
			return View{}, err
		}
		return stackView(g, snapshot, summary, h.reviewRecords()), nil
	}
	summary, err := h.Store.Summary(ctx, g.ID)
	if err != nil {
		return View{}, err
	}
	current := heads(snapshot)[g.Repository]
	if unit != nil {
		return unitView(g, *unit, summary, current, h.memberStates(ctx, g.Repository, g.Members), h.reviewRecords(), Authored(snapshot)[g.Repository], h.savedReviews(ctx, g.Repository)), nil
	}
	return View{Group: g, Summary: summary, Outdated: Outdated(g.Members, summary.Reviewed, current), Approved: approvedOf(g.Repository, g.Members, current, h.reviewRecords())}, nil
}

// stackView is a stack group's view: its overview from the members' saved
// reviews and its summary, the members the reader approved (records), and
// no combined review.
func stackView(g Group, snapshot reviewindex.Snapshot, summary *StackSummary, records map[string]uistate.Record) View {
	o, risk := overview(g, memberReviews(g, snapshot), summary)
	return View{Group: g, Summary: Summary{Reviewed: []ReviewedMember{}, RiskScore: risk}, Overview: &o, Approved: approvedOf(g.Repository, g.Members, heads(snapshot)[g.Repository], records)}
}

func (h *API) list(w http.ResponseWriter, r *http.Request) {
	groups, err := h.Store.List(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	summaries, err := h.Store.Summaries(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	stackSummaries, err := h.Store.stackSummaries(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	snapshot := h.snapshot(r.Context())
	current, own := heads(snapshot), Authored(snapshot)
	records := h.reviewRecords()
	views := make([]View, 0, len(groups))
	for _, g := range groups {
		if g.Stack {
			var summary *StackSummary
			if stored, ok := stackSummaries[g.ID]; ok {
				summary = &stored
			}
			views = append(views, stackView(g, snapshot, summary, records))
			continue
		}
		summary, ok := summaries[g.ID]
		if !ok {
			summary = Summary{Reviewed: []ReviewedMember{}}
		}
		views = append(views, View{Group: g, Summary: summary, Outdated: Outdated(g.Members, summary.Reviewed, current[g.Repository]), Approved: approvedOf(g.Repository, g.Members, current[g.Repository], records)})
	}
	// Review units follow the groups, as Reviewable reads them: those with a
	// pull request the index lists, open or saved, so the list keeps to
	// what the app can show rather than growing with all history.
	units, err := h.Store.AllUnits(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	listed := map[string]map[int]bool{}
	for _, entry := range snapshot.Entries {
		repository := strings.ToLower(entry.PullRequest.Repository)
		if listed[repository] == nil {
			listed[repository] = map[int]bool{}
		}
		listed[repository][entry.PullRequest.Number] = true
	}
	shown := []Unit{}
	pulls := map[string][]int{}
	for _, u := range units {
		g := u.Group()
		if slices.ContainsFunc(g.Members, func(n int) bool { return listed[g.Repository][n] }) {
			shown = append(shown, u)
			pulls[g.Repository] = append(pulls[g.Repository], g.Members...)
		}
	}
	// The members' states, read once per repository.
	states, reviewed := map[string]map[int]string{}, map[string]map[int]bool{}
	for repository, numbers := range pulls {
		slices.Sort(numbers)
		states[repository] = h.memberStates(r.Context(), repository, slices.Compact(numbers))
		reviewed[repository] = h.savedReviews(r.Context(), repository)
	}
	for _, u := range shown {
		g := u.Group()
		summary, ok := summaries[g.ID]
		if !ok {
			summary = Summary{Reviewed: []ReviewedMember{}}
		}
		views = append(views, unitView(g, u, summary, current[g.Repository], states[g.Repository], records, own[g.Repository], reviewed[g.Repository]))
	}
	respond(w, http.StatusOK, map[string]any{"available": true, "groups": views})
}

func (h *API) get(w http.ResponseWriter, r *http.Request) {
	g, unit, saved, err := h.readable(r.Context(), r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	v, err := h.view(r.Context(), g, unit, h.snapshot(r.Context()))
	if err != nil {
		fail(w, err)
		return
	}
	v.ReadOnly = saved
	respond(w, http.StatusOK, v)
}

// readable reads what the routes that read a group's page and saved
// reviews answer: a group or a shown unit (Reviewable), else a unit no
// longer shown with saved versions (Store.Saved, saved true).
func (h *API) readable(ctx context.Context, id string) (Group, *Unit, bool, error) {
	g, unit, err := h.Store.Reviewable(ctx, id)
	if errors.Is(err, ErrNotFound) {
		g, unit, err = h.Store.Saved(ctx, id)
		return g, unit, err == nil, err
	}
	return g, unit, false, err
}

// pickedRepository is the registry's identity of a picked repository, by
// any spelling of its name.
func (h *API) pickedRepository(ctx context.Context, name string) (repos.Repository, error) {
	picked, err := h.Registry.Repositories(ctx)
	if err != nil {
		return repos.Repository{}, err
	}
	for _, repository := range picked {
		if strings.EqualFold(repository.Repository, name) {
			return repository, nil
		}
	}
	return repos.Repository{}, &InvalidError{Code: CodeNotPicked, Message: "Pick the repository in baum before grouping its pull requests."}
}

func (h *API) create(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Name    string `json:"name"`
		Members []struct {
			Repository string `json:"repository"`
			Number     int    `json:"number"`
		} `json:"members"`
	}
	if !decode(w, r, &request) {
		return
	}
	if len(request.Members) == 0 {
		fail(w, invalid("A review group has %d to %d pull requests.", MinMembers, MaxMembers))
		return
	}
	numbers := make([]int, 0, len(request.Members))
	for _, member := range request.Members {
		if !strings.EqualFold(member.Repository, request.Members[0].Repository) {
			failure(w, http.StatusBadRequest, CodeCrossRepository, "A review group's pull requests must be in one repository. Groups across repositories are not supported yet.")
			return
		}
		numbers = append(numbers, member.Number)
	}
	repository, err := h.pickedRepository(r.Context(), request.Members[0].Repository)
	if err != nil {
		fail(w, err)
		return
	}
	g, err := h.Store.Create(r.Context(), repository.Repository, request.Name, numbers)
	if err != nil {
		fail(w, err)
		return
	}
	h.changed()
	v, err := h.view(r.Context(), g, nil, h.snapshot(r.Context()))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusCreated, v)
}

func (h *API) update(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Name    *string `json:"name"`
		Members []int   `json:"members"`
		// Remove names a review unit's members of any type to take out.
		Remove []Ref `json:"remove"`
	}
	if !decode(w, r, &request) {
		return
	}
	var snapshot reviewindex.Snapshot
	if request.Members != nil {
		snapshot = h.snapshot(r.Context())
	}
	g, err := h.Update(r.Context(), r.PathValue("id"), func(g Group) (*string, []int, error) {
		return request.Name, request.Members, openJoining(snapshot, g, request.Members)
	}, request.Remove...)
	h.answer(w, r, http.StatusOK, g, err)
}

// openJoining refuses a pull request joining g that the index has not as an
// open pull request of g's repository. Without an index it refuses none.
func openJoining(snapshot reviewindex.Snapshot, g Group, members []int) error {
	if len(snapshot.Entries) == 0 {
		return nil
	}
	joinable := map[int]bool{}
	for _, e := range snapshot.Entries {
		// A discovery of open pull requests may leave their state out.
		open := e.PullRequest.State == "" || strings.EqualFold(e.PullRequest.State, "open")
		if open && !e.Historical && strings.EqualFold(e.PullRequest.Repository, g.Repository) {
			joinable[e.PullRequest.Number] = true
		}
	}
	for _, n := range members {
		if !joinable[n] && !slices.Contains(g.Members, n) {
			return invalid("#%d is not an open pull request of %s.", n, g.Repository)
		}
	}
	return nil
}

// answer responds with the view of g after a change, read again as
// Reviewable reads it so a unit has its unit, or with err. A candidate the
// person keeps, which a change leaves not chosen, is read too.
func (h *API) answer(w http.ResponseWriter, r *http.Request, status int, g Group, err error) {
	var unit *Unit
	if err == nil {
		g, unit, err = h.Store.reviewable(r.Context(), liveUnits, g.ID)
	}
	if err != nil {
		fail(w, err)
		return
	}
	v, err := h.view(r.Context(), g, unit, h.snapshot(r.Context()))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, status, v)
}

// Update is what PATCH /api/groups/{id} does: Store.UpdateWith, then
// Changed after a save. A proposal's save goes through it too.
func (h *API) Update(ctx context.Context, id string, edit func(Group) (name *string, members []int, err error), remove ...Ref) (Group, error) {
	g, rescope, displaced, err := h.Store.update(ctx, id, edit, remove...)
	if err != nil {
		return Group{}, err
	}
	if rescope {
		h.rescope(g.Repository, scopersOf(displaced))
	}
	h.changed()
	return g, nil
}

// scopersOf names the scopers of units, each once.
func scopersOf(units []Unit) []string {
	var scopers []string
	for _, u := range units {
		if name := cmp.Or(u.TakenFrom, u.Scoper); !slices.Contains(scopers, name) {
			scopers = append(scopers, name)
		}
	}
	return scopers
}

// rescope runs after a unit's change, without holding up its answer, the
// scopers of the units the change took open work from and chooses again
// (Rescope; with no scopers, it only chooses), so work a unit gave up has a
// unit soon, then tells the app (Changed). It runs until Close.
func (h *API) rescope(repository string, scopers []string) {
	if h.Rescope == nil {
		return
	}
	life := h.lifetime()
	h.rescoping.Add(1)
	go func() {
		defer h.rescoping.Done()
		h.Rescope(life, repository, scopers)
		if life.Err() == nil {
			h.changed()
		}
	}()
}

// combine serves POST /api/groups/{id}/combine {"unit"}: Store.Combine of
// the unit the request names into id.
func (h *API) combine(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Unit string `json:"unit"`
	}
	if !decode(w, r, &request) {
		return
	}
	g, displaced, err := h.Store.Combine(r.Context(), r.PathValue("id"), request.Unit)
	if err == nil {
		if len(displaced) > 0 {
			h.rescope(g.Repository, scopersOf(displaced))
		}
		h.changed()
	}
	h.answer(w, r, http.StatusOK, g, err)
}

// split serves POST /api/groups/{id}/split {"name","members":[Ref]}:
// Store.Split, answering the new unit (201). The scoper of the unit split
// runs again after the answer, so work it left has a unit.
func (h *API) split(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Name    string `json:"name"`
		Members []Ref  `json:"members"`
	}
	if !decode(w, r, &request) {
		return
	}
	g, rescope, err := h.Store.split(r.Context(), r.PathValue("id"), request.Name, request.Members)
	if err == nil {
		h.rescope(g.Repository, scopersOf(rescope))
		h.changed()
	}
	h.answer(w, r, http.StatusCreated, g, err)
}

// use serves POST /api/groups/{id}/use {"from"}: Store.UseUnit, "Use
// this grouping" on the page of unit from, which shares id's work. The
// scopers of the units it replaced run again (Rescope) before it answers.
func (h *API) use(w http.ResponseWriter, r *http.Request) {
	var request struct {
		From string `json:"from"`
	}
	if !decode(w, r, &request) {
		return
	}
	g, replaced, err := h.Store.UseUnit(r.Context(), r.PathValue("id"), request.From)
	if scopers := scopersOf(replaced); err == nil && h.Rescope != nil && len(scopers) > 0 {
		h.Rescope(r.Context(), g.Repository, scopers)
	}
	if err == nil {
		h.changed()
	}
	h.answer(w, r, http.StatusOK, g, err)
}

func (h *API) remove(w http.ResponseWriter, r *http.Request) {
	if err := h.Store.Delete(r.Context(), r.PathValue("id")); err != nil {
		fail(w, err)
		return
	}
	h.changed()
	w.WriteHeader(http.StatusNoContent)
}

func (h *API) versions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	g, _, _, err := h.readable(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	if g.Stack {
		// A stack has no combined review; one an earlier release wrote
		// stays stored, unlisted.
		respond(w, http.StatusOK, []VersionInfo{})
		return
	}
	versions, err := h.Store.Versions(r.Context(), id)
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, http.StatusOK, versions)
}

// version loads the version the request names (?version=, the latest when
// absent) of a group, or a review unit, that exists. A stack group has none
// to read.
func (h *API) version(w http.ResponseWriter, r *http.Request) (Group, store.Version, bool) {
	id := r.PathValue("id")
	g, _, _, err := h.readable(r.Context(), id)
	if err == nil && g.Stack {
		err = ErrStackOverview
	}
	if err != nil {
		fail(w, err)
		return Group{}, store.Version{}, false
	}
	n := 0
	if raw := r.URL.Query().Get("version"); raw != "" {
		if n, err = strconv.Atoi(raw); err != nil || n < 0 {
			failure(w, http.StatusBadRequest, CodeInvalid, "version must be a nonnegative number")
			return Group{}, store.Version{}, false
		}
	}
	var version store.Version
	if n == 0 {
		version, err = h.Store.Latest(r.Context(), id)
	} else {
		version, err = h.Store.Version(r.Context(), id, n)
	}
	if err != nil {
		fail(w, err)
		return Group{}, store.Version{}, false
	}
	if len(version.Document) > viewserver.MaxDocumentBytes {
		failure(w, http.StatusRequestEntityTooLarge, "too_large", "stored document too large")
		return Group{}, store.Version{}, false
	}
	return g, version, true
}

func (h *API) document(w http.ResponseWriter, r *http.Request) {
	_, version, ok := h.version(w, r)
	if !ok {
		return
	}
	// A version an earlier release stored may hold section and risk tiles,
	// which the schema no longer has.
	document, err := review.DropStoredTiles(version.Document)
	if err != nil {
		document = version.Document
	}
	// A baum.review/2 version is served as a pull request's tile route
	// serves one: its tiles' frames registered, its hunks' links derived.
	if reviewv2.IsV2(document) {
		if served := tileview.Serve(document, nil, nil, tiles.Options{}); served.Problem == "" {
			document = served.Document
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(document)
}

// patchDocument is what the patch route reads of a group review.
type patchDocument struct {
	Review struct {
		Repository string `json:"repository"`
	} `json:"review"`
	Stack struct {
		Members []ReviewedMember `json:"members"`
	} `json:"stack"`
	Index struct {
		Hunks []struct {
			ID       string `json:"id"`
			Path     string `json:"path"`
			OldPath  string `json:"old_path"`
			NewRange []int  `json:"new_range"`
		} `json:"hunks"`
		FileComparisons []struct {
			BaseRevision string `json:"base_revision"`
			Changes      []struct {
				Path string `json:"path"`
			} `json:"changes"`
		} `json:"file_comparisons"`
	} `json:"index"`
}

// comparedRange is the commits one member's comparison is between.
type comparedRange struct{ head, base string }

// comparisons are the ranges of the members that change path, in the
// group's order.
func (doc patchDocument) comparisons(path string) []comparedRange {
	var ranges []comparedRange
	for i, member := range doc.Stack.Members {
		if i >= len(doc.Index.FileComparisons) {
			break
		}
		comparison := doc.Index.FileComparisons[i]
		for _, change := range comparison.Changes {
			if change.Path == path {
				ranges = append(ranges, comparedRange{member.HeadSHA, comparison.BaseRevision})
				break
			}
		}
	}
	return ranges
}

var hunkHeader = regexp.MustCompile(`(?m)^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// holdsRange reports whether patch has a hunk whose new side is the range.
func holdsRange(patch string, start, count int) bool {
	for _, match := range hunkHeader.FindAllStringSubmatch(patch, -1) {
		c, _ := strconv.Atoi(match[1])
		d := 1
		if match[2] != "" {
			d, _ = strconv.Atoi(match[2])
		}
		if c == start && d == count {
			return true
		}
	}
	return false
}

// patch answers the patch of a file the group review cites, from the member
// whose comparison changes it: the one whose patch holds the cited hunk's
// range when several do, else the first. The answer is {"patch": null} when
// no member's patch can be read, as for a pull request.
func (h *API) patch(w http.ResponseWriter, r *http.Request) {
	g, version, ok := h.version(w, r)
	if !ok {
		return
	}
	path, hunk := r.URL.Query().Get("path"), r.URL.Query().Get("hunk")
	var doc patchDocument
	if path == "" || json.Unmarshal(version.Document, &doc) != nil {
		http.NotFound(w, r)
		return
	}
	cited, start, count := false, 0, -1
	for _, item := range doc.Index.Hunks {
		if item.Path != path {
			continue
		}
		cited = true
		if item.ID == hunk && len(item.NewRange) == 2 {
			start, count = item.NewRange[0], item.NewRange[1]
		}
	}
	if !cited {
		http.NotFound(w, r)
		return
	}
	candidates := doc.comparisons(path)
	clone := h.clone(r.Context(), g.Repository)
	answer := map[string]*string{"patch": nil}
	if clone == "" || len(candidates) == 0 {
		respond(w, http.StatusOK, answer)
		return
	}
	select {
	case h.patches <- struct{}{}:
		defer func() { <-h.patches }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	for _, c := range candidates {
		result, err := h.Patch(ctx, locallink.PatchRequest{Dir: clone, Repository: doc.Review.Repository, Head: c.head, MergeBase: c.base, Path: path})
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			failure(w, http.StatusInternalServerError, "internal", "cannot read this patch")
			return
		}
		if !result.Available {
			continue
		}
		if answer["patch"] == nil {
			answer["patch"] = &result.Patch
		}
		if count < 0 || holdsRange(result.Patch, start, count) {
			answer["patch"] = &result.Patch
			break
		}
	}
	respond(w, http.StatusOK, answer)
}

// file serves GET /api/groups/{id}/file?version=<n>&path=<path>: one file the
// version's document cites (locallink.CitedFiles), as it is at the review's
// head (its top member's for a stack whose document names none), read from
// a registered clone, as
//
//	{"path":"...","content":"..."|null,"truncated":false}
//
// as a pull request's GET /api/file answers. A path the document does not
// cite is 404 without running git; a directory, a binary file, a path the head
// lacks or a missing clone answer "content": null.
func (h *API) file(w http.ResponseWriter, r *http.Request) {
	g, version, ok := h.version(w, r)
	if !ok {
		return
	}
	path := r.URL.Query().Get("path")
	if _, cited := locallink.CitedFiles(version.Document)[path]; path == "" || !cited {
		http.NotFound(w, r)
		return
	}
	var doc struct {
		Review struct {
			Repository string `json:"repository"`
			Head       string `json:"head"`
		} `json:"review"`
		Stack struct {
			Members []ReviewedMember `json:"members"`
		} `json:"stack"`
	}
	_ = json.Unmarshal(version.Document, &doc)
	head := doc.Review.Head
	if head == "" && len(doc.Stack.Members) > 0 {
		head = doc.Stack.Members[len(doc.Stack.Members)-1].HeadSHA
	}
	answer := struct {
		Path      string  `json:"path"`
		Content   *string `json:"content"`
		Truncated bool    `json:"truncated"`
	}{Path: path}
	clone := h.clone(r.Context(), g.Repository)
	if clone == "" || head == "" {
		respond(w, http.StatusOK, answer)
		return
	}
	select {
	case h.patches <- struct{}{}:
		defer func() { <-h.patches }()
	case <-r.Context().Done():
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	result, err := h.File(ctx, locallink.FileRequest{Dir: clone, Repository: doc.Review.Repository, Head: head, Path: path})
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		failure(w, http.StatusInternalServerError, "internal", "cannot read this file")
		return
	}
	if result.Available {
		answer.Content, answer.Truncated = &result.Content, result.Truncated
	}
	respond(w, http.StatusOK, answer)
}

// media serves GET /api/groups/{id}/media?version=<n>&path=<path>&side=
// before|after: the bytes of an image or a video the version's document says
// changed, as a pull request's GET /api/media answers: after the last member
// that changes it (the default), or before the first, where a renamed file
// has its old path. Whatever has none is 404.
func (h *API) media(w http.ResponseWriter, r *http.Request) {
	g, version, ok := h.version(w, r)
	if !ok {
		return
	}
	path, side := r.URL.Query().Get("path"), r.URL.Query().Get("side")
	var doc patchDocument
	if path == "" || json.Unmarshal(version.Document, &doc) != nil {
		http.NotFound(w, r)
		return
	}
	var ranges []comparedRange
	for _, item := range doc.Index.Hunks {
		if item.Path == path || (side == locallink.MediaBefore && item.OldPath == path) {
			ranges = doc.comparisons(item.Path)
			break
		}
	}
	clone := h.clone(r.Context(), g.Repository)
	if clone == "" || len(ranges) == 0 {
		http.NotFound(w, r)
		return
	}
	commit := ""
	switch side {
	case "", locallink.MediaAfter:
		commit = ranges[len(ranges)-1].head
	case locallink.MediaBefore:
		commit = ranges[0].base
	}
	// The pool bounds the read, not the answer, which for a video lasts as
	// long as it is played.
	read := func() (locallink.MediaResult, error) {
		select {
		case h.patches <- struct{}{}:
			defer func() { <-h.patches }()
		case <-r.Context().Done():
			return locallink.MediaResult{}, r.Context().Err()
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		return h.Media(ctx, locallink.FileRequest{Dir: clone, Repository: doc.Review.Repository, Head: commit, Path: path})
	}
	result, err := read()
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		failure(w, http.StatusInternalServerError, "internal", "cannot read this file")
		return
	}
	locallink.ServeMedia(w, r, result)
}

// attachment answers GET /api/groups/{id}/attachments/{attachment}?version=
// n: an image or a clip of the version (the latest without one), as a pull
// request's GET /api/attachments/{id} does.
func (h *API) attachment(w http.ResponseWriter, r *http.Request) {
	_, version, ok := h.version(w, r)
	if !ok {
		return
	}
	image, err := h.Store.Attachment(r.Context(), r.PathValue("id"), version.Metadata.Version, r.PathValue("attachment"))
	if err != nil {
		fail(w, err)
		return
	}
	var content io.ReadSeeker = bytes.NewReader(image.Bytes)
	if image.Path != "" {
		file, err := os.Open(image.Path)
		if err != nil {
			fail(w, err)
			return
		}
		defer file.Close()
		content = file
	}
	w.Header().Set("Content-Type", image.ContentType)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	// ServeContent answers range requests, which video playback makes.
	http.ServeContent(w, r, "", time.Time{}, content)
}

// clone is the path of an available registered clone of repository, "" when
// there is none.
func (h *API) clone(ctx context.Context, repository string) string {
	picked, err := h.Registry.Repositories(ctx)
	if err != nil {
		return ""
	}
	for _, r := range picked {
		if !strings.EqualFold(r.Repository, repository) {
			continue
		}
		for _, c := range r.Clones {
			if c.Available {
				return c.Path
			}
		}
	}
	return ""
}
