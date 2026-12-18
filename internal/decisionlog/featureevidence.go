package decisionlog

import (
	"cmp"
	"slices"
	"strings"

	"github.com/baum-ai/baum/features"
	"github.com/baum-ai/baum/features/areas"
	"github.com/baum-ai/baum/features/assign"
)

// Placement evidence (README.md, "Placement evidence"): checks of whether
// what the ranking knows backs the model's placement, made once from the
// data the ranking read and stored with the placement.

// placementChecksVersion names the checks and their thresholds; a change to
// either is a new version.
const placementChecksVersion = "placement-checks-v1"

const (
	// clearlyMore is how many times the chosen feature's evidence another
	// feature must hold to count against the placement.
	clearlyMore = 2.0
	// closeWithin is how far apart two features may be and still be close.
	closeWithin = 1.25
	// minCodeFiles is the least files that are no hub another feature must
	// hold to count against a placement in an existing one.
	minCodeFiles = 3
	// minLinks is the least linked pull requests that support a placement,
	// and minMentions the least that count against it when they are only
	// mentioned.
	minLinks    = 1
	minMentions = 2
	// minLinear is the least pull requests that count against a placement
	// by the item's issue, or support one by its project only; one for the
	// issue supports.
	minLinear = 2
	// half of the item's files that are no hub, held by one existing
	// feature, makes a new feature suspect.
	half = 0.5
)

// Checks of a placement, in the order a failed one gives the reason. A
// close call is only recorded: it never makes a placement unsure.
const (
	checkNewUnit      = "new_unit"
	checkCode         = "code"
	checkLinks        = "links"
	checkLinear       = "linear"
	checkCloseCall    = "close_call"
	checkMissingInput = "missing_input"
)

// Results of a check.
const (
	checkSupports = "supports"
	checkFails    = "fails"
	checkSilent   = "silent"
)

// What an item was placed without.
const (
	missingSource = "source_unavailable"
	missingPaths  = "paths_unknown"
	missingCut    = "input_cut"
)

// featureEvidence is what ties the item to one feature.
type featureEvidence struct {
	ID    string `json:"id,omitempty"`
	Title string `json:"title"`
	// Share is its share of the item's paths, each held path counting one
	// over the features holding it; Files how many it holds, and
	// Distinctive how many of those are no hub files (areas.HubBound).
	Share       float64 `json:"share"`
	Files       int     `json:"files"`
	Distinctive int     `json:"distinctive"`
	// Unread is how many of its pull requests' files were never read.
	Unread int `json:"unread,omitempty"`
	// Links are its pull requests linked to the item, Direct those stacked
	// with it or sharing a session rather than only mentioned.
	Links  int `json:"links"`
	Direct int `json:"direct_links"`
	// Linear are its pull requests naming one of the item's Linear issues
	// or projects, Issues those naming one of its issues.
	Linear int `json:"linear"`
	Issues int `json:"linear_issues"`
}

// Whether a feature's evidence of a kind is enough to count against a
// placement in another.
func (f featureEvidence) codeCounts() bool  { return f.Distinctive >= minCodeFiles }
func (f featureEvidence) linksCount() bool  { return f.Direct > 0 || f.Links >= minMentions }
func (f featureEvidence) issuesCount() bool { return f.Issues >= minLinear }

// placementEvidence is what assessPlacement judges: the feature chosen, ""
// for a new one titled Title, and every feature's evidence.
type placementEvidence struct {
	Chosen, Title string
	// Starts is set when the placement starts the feature: a new one, or
	// one so far known only from the source.
	Starts bool
	// Paths is how many paths the item touches, and Distinctive how many of
	// them are no hub files.
	Paths, Distinctive int
	Missing            []string
	Features           []featureEvidence
}

// placementCheck is one check's result and the other feature it compared
// the chosen one with.
type placementCheck struct {
	Name    string           `json:"name"`
	Result  string           `json:"result"`
	Other   *featureEvidence `json:"other,omitempty"`
	Missing []string         `json:"missing,omitempty"`
}

// placementAssessment is a placement's checks, as stored in its judgment.
type placementAssessment struct {
	Version string `json:"version"`
	// Paths and Distinctive are the item's, as placementEvidence has them.
	Paths       int              `json:"paths"`
	Distinctive int              `json:"distinctive"`
	Chosen      featureEvidence  `json:"chosen"`
	Checks      []placementCheck `json:"checks"`
	Unsure      bool             `json:"unsure"`
	// Reason says in one line why it is unsure, and Favoured is the other
	// feature the evidence points to, if any.
	Reason   string           `json:"reason,omitempty"`
	Favoured *featureEvidence `json:"favoured,omitempty"`
}

// results are the checks' results by name.
func (a *placementAssessment) results() map[string]string {
	out := map[string]string{}
	for _, c := range a.Checks {
		out[c.Name] = c.Result
	}
	return out
}

// shareSlack absorbs the rounding of summed shares.
const shareSlack = 1e-9

func compareShare(a, b float64) int {
	if a > b+shareSlack {
		return 1
	} else if b > a+shareSlack {
		return -1
	}
	return 0
}

// assessPlacement judges a placement by its evidence: unsure when a check
// other than the close call fails and none supports it.
func assessPlacement(e placementEvidence) placementAssessment {
	chosen := featureEvidence{ID: e.Chosen, Title: e.Title}
	var others []featureEvidence
	for _, f := range e.Features {
		if e.Chosen != "" && f.ID == e.Chosen {
			chosen = f
		} else {
			others = append(others, f)
		}
	}
	out := placementAssessment{Version: placementChecksVersion, Paths: e.Paths, Distinctive: e.Distinctive, Chosen: chosen}
	add := func(name, result string, other *featureEvidence) {
		out.Checks = append(out.Checks, placementCheck{Name: name, Result: result, Other: other})
	}

	if e.Starts {
		// It holds no code yet: only a feature already holding much of it
		// counts against it, and unknown files, none or only hub files tell
		// nothing.
		result, holder := checkSilent, mostHeld(others)
		switch {
		case e.Distinctive == 0 || slices.Contains(e.Missing, missingPaths):
		case holder != nil && holder.codeCounts() && float64(holder.Distinctive) >= half*float64(e.Distinctive):
			result = checkFails
		default:
			result = checkSupports
		}
		add(checkNewUnit, result, holder)
		add(checkCode, checkSilent, nil)
	} else {
		result, holder := compareCode(chosen, others)
		add(checkNewUnit, checkSilent, nil)
		add(checkCode, result, holder)
	}
	result, other := linkSignal.compare(chosen, others)
	add(checkLinks, result, other)
	result, other = linearSignal.compare(chosen, others)
	add(checkLinear, result, other)
	rival := closeRival(chosen, others)
	add(checkCloseCall, map[bool]string{true: checkFails, false: checkSilent}[rival != nil], rival)
	missing := placementCheck{Name: checkMissingInput, Result: checkSilent, Missing: e.Missing}
	if len(e.Missing) > 0 {
		missing.Result = checkFails
	}
	out.Checks = append(out.Checks, missing)

	if slices.ContainsFunc(out.Checks, func(c placementCheck) bool { return c.Result == checkSupports }) {
		return out
	}
	for _, c := range out.Checks {
		if c.Result == checkFails && c.Name != checkCloseCall {
			out.Unsure, out.Reason, out.Favoured = true, unsureReason(out, c), c.Other
			break
		}
	}
	return out
}

// strongest is the last of list by order, then by all evidence and the id;
// nil for none.
func strongest(list []featureEvidence, order func(a, b featureEvidence) int) *featureEvidence {
	var best *featureEvidence
	for _, f := range list {
		if best == nil || cmp.Or(order(f, *best), compareFeatures(f, *best)) > 0 {
			best = &f
		}
	}
	return best
}

// compareFeatures orders features by their evidence, then the first id.
func compareFeatures(a, b featureEvidence) int {
	return cmp.Or(compareShare(a.Share, b.Share), linkSignal.order(a, b), linearSignal.order(a, b), cmp.Compare(b.ID, a.ID))
}

// mostHeld is the feature holding most of the item's files that are no hub,
// nil when none holds any.
func mostHeld(list []featureEvidence) *featureEvidence {
	best := strongest(list, func(a, b featureEvidence) int { return cmp.Compare(a.Distinctive, b.Distinctive) })
	if best == nil || best.Distinctive == 0 {
		return nil
	}
	return best
}

// which are those of list that keep.
func which(list []featureEvidence, keep func(featureEvidence) bool) []featureEvidence {
	return slices.DeleteFunc(slices.Clone(list), func(f featureEvidence) bool { return !keep(f) })
}

// compareCode checks the code, and returns the feature compared with: for
// the chosen feature when it has more of it than any other, against it when
// one with enough files that are no hub, and more of them, has clearly more.
// Nothing counts against a chosen feature whose files are not all read.
func compareCode(chosen featureEvidence, others []featureEvidence) (string, *featureEvidence) {
	order := func(a, b featureEvidence) int { return compareShare(a.Share, b.Share) }
	most := strongest(which(others, func(f featureEvidence) bool { return f.Share > 0 }), order)
	if chosen.Share > 0 && (most == nil || compareShare(chosen.Share, most.Share) > 0) {
		return checkSupports, most
	}
	against := strongest(which(others, func(f featureEvidence) bool {
		return chosen.Unread == 0 && f.codeCounts() && f.Distinctive > chosen.Distinctive
	}), order)
	if against != nil && compareShare(against.Share, clearlyMore*chosen.Share) >= 0 {
		return checkFails, against
	}
	return checkSilent, most
}

// signal is a kind of evidence with a strong and a weak form: pull requests
// linked directly or only mentioned, or sharing an issue or only a project.
// The weak form counts only between features equal in the strong one.
type signal struct {
	strong, total func(featureEvidence) int
	// least is the least in all that supports a placement without any of
	// the strong form, one of which is enough; minStrong and
	// minWeak the least of a form that counts against one, minWeak 0 when
	// it never does.
	least, minStrong, minWeak int
}

var (
	linkSignal = signal{
		strong: func(f featureEvidence) int { return f.Direct }, total: func(f featureEvidence) int { return f.Links },
		least: minLinks, minStrong: 1, minWeak: minMentions,
	}
	linearSignal = signal{
		strong: func(f featureEvidence) int { return f.Issues }, total: func(f featureEvidence) int { return f.Linear },
		least: minLinear, minStrong: minLinear,
	}
)

func (s signal) weak(f featureEvidence) int { return s.total(f) - s.strong(f) }

func (s signal) order(a, b featureEvidence) int {
	return cmp.Or(cmp.Compare(s.strong(a), s.strong(b)), cmp.Compare(s.weak(a), s.weak(b)))
}

// compare checks the signal, and returns the feature compared with: for the
// chosen feature when it has enough and is ahead of every other, against it
// when another has enough and clearly more.
func (s signal) compare(chosen featureEvidence, others []featureEvidence) (string, *featureEvidence) {
	most := strongest(which(others, func(f featureEvidence) bool { return s.total(f) > 0 }), s.order)
	if (s.strong(chosen) > 0 || s.total(chosen) >= s.least) && (most == nil || s.order(chosen, *most) > 0) {
		return checkSupports, most
	}
	clearly := func(theirs, own, least int) bool {
		return theirs >= least && float64(theirs) >= clearlyMore*float64(own)
	}
	against := strongest(which(others, func(f featureEvidence) bool {
		switch strong := s.strong(f); {
		case strong > s.strong(chosen):
			return clearly(strong, s.strong(chosen), s.minStrong)
		case strong == s.strong(chosen) && s.minWeak > 0:
			return clearly(s.weak(f), s.weak(chosen), s.minWeak)
		}
		return false
	}), s.order)
	if against != nil {
		return checkFails, against
	}
	return checkSilent, most
}

// near reports whether the signal does not tell the chosen feature from
// the rival: the strong form is close and the chosen one is not ahead in
// the weak one. More of the weak form elsewhere tells nothing.
func (s signal) near(chosen, rival featureEvidence) bool {
	return near(float64(s.strong(chosen)), float64(s.strong(rival))) &&
		float64(s.weak(chosen)) <= closeWithin*float64(s.weak(rival))
}

func near(a, b float64) bool { return compareShare(max(a, b), closeWithin*min(a, b)) <= 0 }

// closeRival is the other of the two features with most evidence when the
// chosen one is among them and no kind of it tells them apart, nil
// otherwise.
func closeRival(chosen featureEvidence, others []featureEvidence) *featureEvidence {
	if chosen.Share <= 0 && chosen.Links == 0 && chosen.Linear == 0 || len(others) == 0 {
		return nil
	}
	ranked := slices.SortedFunc(slices.Values(others), func(a, b featureEvidence) int { return compareFeatures(b, a) })
	rival := ranked[0]
	// Evidence too weak to count against a placement makes no close call.
	if rival.Distinctive == 0 && !rival.linksCount() && !rival.issuesCount() {
		return nil
	}
	if len(ranked) > 1 {
		// Two others ahead of it: it is not one of the best two.
		second := ranked[1]
		second.ID = chosen.ID
		if compareFeatures(second, chosen) > 0 {
			return nil
		}
	}
	if near(chosen.Share, rival.Share) && linkSignal.near(chosen, rival) && linearSignal.near(chosen, rival) {
		return &rival
	}
	return nil
}

// named is the feature's title, "" for none.
func (f *featureEvidence) named() string {
	if f == nil {
		return ""
	}
	return f.Title
}

func placedIn(f featureEvidence) string {
	if f.ID == "" {
		return "Started " + f.Title
	}
	return "Placed in " + f.Title
}

// unsureReason is the one line that says what the failed check c found.
func unsureReason(a placementAssessment, c placementCheck) string {
	start := placedIn(a.Chosen) + ", but "
	in := " in " + c.Other.named()
	switch c.Name {
	case checkNewUnit:
		// Held files are counted among those that are no hub.
		amount, code := "half", "its code is"
		if float64(c.Other.Distinctive) > half*float64(a.Distinctive) {
			amount = "most"
		}
		if a.Distinctive < a.Paths {
			code = "its code that few changes share is"
		}
		return start + amount + " of " + code + in
	case checkCode:
		switch {
		case c.Other.Share > half:
			return start + "most of its code is" + in
		case c.Other.Files > a.Chosen.Files:
			return start + "more of its code is" + in
		}
		return start + "more of its code that few changes share is" + in
	case checkLinks:
		if c.Other.Direct > a.Chosen.Direct {
			return start + "more pull requests stacked with it or sharing a session are" + in
		}
		return start + "it mentions more pull requests" + in
	case checkLinear:
		return start + "more pull requests for the same Linear issue are" + in
	}
	switch c.Missing[0] {
	case missingSource:
		return start + "its own source was not available"
	case missingPaths:
		return start + "the files it touches are not known"
	}
	return start + "the model was not shown all of its files or decisions"
}

// evidence is what the ranking knows of the item, pull when it is a pull
// request, naming issues, and each feature. A feature holds the files its
// pull requests and its own sessions touched, not those under the folders a
// map build gave it. The item's own placement is no evidence for the
// feature it is in.
func (c rankedCandidates) evidence(item assign.Item, pull placedPull, issues []features.Issue, chosen, title string, source *SourceContext) placementEvidence {
	paths := item.Paths()
	out := placementEvidence{Chosen: chosen, Title: title, Starts: chosen == "", Paths: len(paths)}
	if source == nil || source.Resolution == resolutionMap || source.Resolution == resolutionRepository {
		out.Missing = append(out.Missing, missingSource)
	}
	// A session says what it touched only by the files its decisions cite.
	if item.PullRequest != nil && !pull.PathsKnown || item.Session != nil && len(paths) == 0 {
		out.Missing = append(out.Missing, missingPaths)
	}
	if assign.Truncated(item) {
		out.Missing = append(out.Missing, missingCut)
	}
	held, holders := make([][]string, len(c.found)), map[string]int{}
	for i, f := range c.found {
		touched := f.touched(pull.Number)
		for _, p := range paths {
			if touched[p] {
				held[i] = append(held[i], p)
				holders[p]++
			}
		}
	}
	bound := areas.HubBound(len(c.found))
	distinctive := func(p string) bool { return float64(holders[p]) <= bound }
	for _, p := range paths {
		if distinctive(p) {
			out.Distinctive++
		}
	}
	named := map[string]bool{}
	for _, issue := range issues {
		named["issue "+issue.Key] = true
		if issue.Project != "" {
			named["project "+issue.Project] = true
		}
	}
	for i, f := range c.found {
		if f.ID == chosen {
			out.Starts = !f.materialized
		}
		e := featureEvidence{ID: f.ID, Title: strings.Join(strings.Fields(f.Title), " "), Files: len(held[i])}
		for _, p := range held[i] {
			e.Share += 1 / float64(holders[p]) / float64(len(paths))
			if distinctive(p) {
				e.Distinctive++
			}
		}
		for _, p := range f.PullRequests {
			if p.Number == pull.Number {
				continue
			}
			if p.unread {
				e.Unread++
			}
			n := int32(p.Number)
			direct := slices.Contains(f.Links.Stacked, n) || slices.Contains(f.Links.SharedSessions, n)
			if direct {
				e.Direct++
			}
			if direct || slices.Contains(f.Links.Mentioned, n) {
				e.Links++
			}
			issue, project := false, false
			for _, i := range c.linear.issues[p.Number] {
				issue, project = issue || named["issue "+i.Key], project || named["project "+i.Project]
			}
			if issue {
				e.Issues++
			}
			if issue || project {
				e.Linear++
			}
		}
		out.Features = append(out.Features, e)
	}
	return out
}

// touched are the files the feature's pull requests, other than number, and
// its sessions on their own touched.
func (f *candidateFeature) touched(number int) map[string]bool {
	out := map[string]bool{}
	for _, p := range f.PullRequests {
		if p.Number == number {
			continue
		}
		for _, path := range slices.Concat(p.Paths, p.recorded) {
			out[path] = true
		}
	}
	for _, cited := range f.Cited {
		for _, c := range cited {
			out[c.Path] = true
		}
	}
	return out
}
