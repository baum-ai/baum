// Package areas holds the product areas' rules (features/README.md,
// "Areas"): which area a file belongs to, a feature's primary and secondary
// areas from its footprint, and the suggestion call's input, prompt, schema
// and reply. It makes no call and reads no database.
package areas

import (
	_ "embed"
	"encoding/json"
	"maps"
	"math"
	"path"
	"slices"
	"strings"

	"github.com/baum-ai/baum/decisions"
)

// Version is the suggestion prompt's version. A released prompt is never
// edited; a change is a new version.
const Version = "feature-areas-v3"

//go:embed prompts/feature-areas-v3.txt
var prompt string

// SecondaryShare is the share of a feature's footprint weight an area other
// than its primary one must hold, strictly more, to be a secondary area.
const SecondaryShare = 0.2

// Bounds of a reply.
const (
	MaxAreas       = 60
	MaxName        = 60
	MaxDescription = 300
	MaxReason      = 300
	MaxPaths       = 120
)

// Clean is a path as an area holds it: relative, slash-separated, without a
// leading "./" or a trailing "/"; false for one that names no file or
// folder below the repository's top.
func Clean(p string) (string, bool) {
	p = strings.TrimSpace(p)
	if p == "" || strings.Contains(p, "\\") || path.IsAbs(p) {
		return "", false
	}
	p = path.Clean(p)
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return "", false
	}
	return p, true
}

// Holding is the longest path at or above a file that an area holds, ""
// when none does. owners maps each path to its area.
func Holding(owners map[string]string, file string) string {
	for p := file; p != "." && p != "/" && p != ""; p = path.Dir(p) {
		if _, ok := owners[p]; ok {
			return p
		}
	}
	return ""
}

// Owner is the area a file belongs to: the one holding the longest path at
// or above it; "" when none does.
func Owner(owners map[string]string, file string) string {
	if p := Holding(owners, file); p != "" {
		return owners[p]
	}
	return ""
}

// Weighed is a file of a footprint and its weight.
type Weighed struct {
	Path   string
	Weight float64
}

// Membership is a feature's areas: its primary area ("" when no area holds
// any of its weight), and the share of its whole footprint weight each area
// holds, "" for the weight under no area.
type Membership struct {
	Primary string
	Shares  map[string]float64
}

// Secondary are its areas other than the primary one holding more than
// SecondaryShare, sorted.
func (m Membership) Secondary() []string {
	var out []string
	for area, share := range m.Shares {
		if area != "" && area != m.Primary && share > SecondaryShare {
			out = append(out, area)
		}
	}
	slices.Sort(out)
	return out
}

// A hub file is one more than HubShare of the features touch, and more
// than HubFeatures of them, so a small repository's files shared by a few
// features are not hubs.
const (
	HubShare    = 0.1
	HubFeatures = 3
)

// HubBound is how many of features may touch a file before it is a hub.
func HubBound(features int) float64 { return max(HubFeatures, HubShare*float64(features)) }

// Distinctive are the footprints, by feature, with a hub file's weight
// scaled by the hub bound over the features touching it: a file more than
// the bound touch counts for less, in proportion. A shared API client or
// stylesheet then does not decide which area a feature is in.
func Distinctive(footprints map[string][]Weighed) map[string][]Weighed {
	touching := map[string]int{}
	for _, files := range footprints {
		for _, f := range files {
			touching[f.Path]++
		}
	}
	bound := HubBound(len(footprints))
	out := make(map[string][]Weighed, len(footprints))
	for feature, files := range footprints {
		scaled := make([]Weighed, len(files))
		for i, f := range files {
			scaled[i] = Weighed{Path: f.Path, Weight: f.Weight * math.Min(1, bound/float64(touching[f.Path]))}
		}
		out[feature] = scaled
	}
	return out
}

// Members are the features' memberships: each one's primary area by its
// footprint with hub files scaled down (Distinctive), keeping its current
// area until another holds strictly more; its shares, and so its secondary
// areas, by its footprint as it is. overrides are the areas people set, by
// feature: one is the feature's primary area whatever its footprint, its
// shares staying the footprint's. The caller leaves out an override that no
// longer holds.
func Members(owners map[string]string, footprints map[string][]Weighed, current, overrides map[string]string) map[string]Membership {
	scaled := Distinctive(footprints)
	out := make(map[string]Membership, len(footprints))
	for feature, files := range footprints {
		m := Member(owners, files, "")
		if m.Primary = overrides[feature]; m.Primary == "" {
			m.Primary = Member(owners, scaled[feature], current[feature]).Primary
		}
		out[feature] = m
	}
	return out
}

// Member derives a feature's membership from its footprint. The primary
// area holds most weight; current, its primary area so far, keeps it until
// another holds strictly more. Weight under no area never makes a primary
// area.
func Member(owners map[string]string, files []Weighed, current string) Membership {
	weights := map[string]float64{}
	var total float64
	for _, f := range files {
		weights[Owner(owners, f.Path)] += f.Weight
		total += f.Weight
	}
	m := Membership{Shares: map[string]float64{}}
	best := 0.0
	if weights[current] > 0 && current != "" {
		m.Primary, best = current, weights[current]
	}
	// Sorted, so a tie between two other areas goes the same way each time.
	for _, area := range slices.Sorted(maps.Keys(weights)) {
		if w := weights[area]; area != "" && w > best {
			m.Primary, best = area, w
		}
		if total > 0 {
			m.Shares[area] = weights[area] / total
		}
	}
	return m
}

// Folder is one folder of the repository's tree as the suggestion sees it:
// its code files and lines below it, the feature weight its files hold and
// the first paragraph of its README, when it has one.
type Folder struct {
	Path          string  `json:"path"`
	Files         int     `json:"files"`
	Lines         int     `json:"lines"`
	FeatureWeight float64 `json:"feature_weight"`
	Readme        string  `json:"readme,omitempty"`
}

// File is a file of a folder holding many files of its own, with the
// feature weight it holds.
type File struct {
	Path          string  `json:"path"`
	FeatureWeight float64 `json:"feature_weight"`
}

// Feature is a feature as the suggestion sees it: its title, description,
// the folders holding most of its footprint and its Linear projects.
type Feature struct {
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Folders     []string `json:"folders"`
	Projects    []string `json:"projects,omitempty"`
}

// Area is an existing area as the suggestion sees it. Parent is the id of
// the area it sits in, "" at the top level; Boundaries say what it leaves
// to other areas. Pinned are the fields a person set ("name",
// "description", "paths", "state", "parent"); Large marks an area holding
// too much of the code directly, which the call may give children.
type Area struct {
	ID          string   `json:"id"`
	Parent      string   `json:"parent,omitempty"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Boundaries  string   `json:"boundaries,omitempty"`
	Paths       []string `json:"paths"`
	Pinned      []string `json:"pinned,omitempty"`
	Large       bool     `json:"large,omitempty"`
}

// Retired is an area a person retired, which the call must not make again.
type Retired struct {
	Name  string   `json:"name"`
	Paths []string `json:"paths"`
}

// SourceEntry is a named entry with code paths that a source outside the
// feature log gives the suggestion. Its ID names its source too; New marks
// one no suggestion was sent yet.
type SourceEntry struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	Detail string   `json:"detail,omitempty"`
	Paths  []string `json:"paths"`
	New    bool     `json:"new,omitempty"`
}

// Input is the suggestion call's input. Product is the repository's
// PRODUCT.md, shortened; Readme its top README's opening. Files are those
// with most feature work in folders holding much of it in files of their
// own. Unmapped are the folders whose feature work is under no area, and
// Sources the sources' entries.
type Input struct {
	Product  string    `json:"product,omitempty"`
	Readme   string    `json:"readme,omitempty"`
	Folders  []Folder  `json:"folders"`
	Files    []File    `json:"files,omitempty"`
	Features []Feature `json:"features"`
	Areas    []Area    `json:"areas"`
	Retired  []Retired `json:"retired,omitempty"`
	Unmapped []string  `json:"unmapped,omitempty"`

	Sources []SourceEntry `json:"sources,omitempty"`
}

// Suggested is an area of a reply: an existing one by its id, or a new one
// with an empty id. Parent is where a new one sits: an existing area's id,
// the name of a new area of the same reply, or "" for the top level; the
// host ignores it for an existing one. Sources are the ids of the input's
// source entries it rests on; the host checks they were sent.
type Suggested struct {
	ID          string   `json:"id"`
	Parent      string   `json:"parent"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Paths       []string `json:"paths"`
	Reason      string   `json:"reason"`
	Sources     []string `json:"sources,omitempty"`
}

// Reply is a suggestion reply.
type Reply struct {
	Areas []Suggested `json:"areas"`
}

// Schema is the reply's schema for an input without sources.
var Schema = schema(false)

// schema is the reply's schema. An area names its sources only when the
// input has some.
func schema(sources bool) map[string]any {
	list := map[string]any{"type": "array", "items": map[string]any{"type": "string"}}
	required := []string{"id", "parent", "name", "description", "paths", "reason"}
	properties := map[string]any{
		"id": map[string]any{"type": "string"}, "parent": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"},
		"description": map[string]any{"type": "string"}, "reason": map[string]any{"type": "string"},
		"paths": list,
	}
	if sources {
		required, properties["sources"] = append(required, "sources"), list
	}
	return map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"areas"},
		"properties": map[string]any{"areas": map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "additionalProperties": false, "required": required, "properties": properties,
		}}},
	}
}

// Request is the suggestion call for the input.
func Request(in Input, maxOutputTokens int64) (decisions.ModelRequest, error) {
	user, err := json.Marshal(in)
	if err != nil {
		return decisions.ModelRequest{}, err
	}
	return decisions.ModelRequest{System: prompt, User: string(user), SchemaName: "feature_areas", Schema: schema(len(in.Sources) > 0), MaxOutputTokens: maxOutputTokens}, nil
}

// Parse reads a reply within its bounds: text, the parent too, is trimmed
// and clipped,
// paths that are not clean relative ones are dropped, as are areas left
// without a name or a path and those past MaxAreas. Whether a path is in
// the tree is the host's to check.
func Parse(data []byte) (Reply, error) {
	var reply Reply
	if err := json.Unmarshal(data, &reply); err != nil {
		return reply, err
	}
	kept := reply.Areas[:0]
	for _, a := range reply.Areas {
		a.Name, a.Description, a.Reason = Clip(a.Name, MaxName), Clip(a.Description, MaxDescription), Clip(a.Reason, MaxReason)
		a.Parent = Clip(a.Parent, MaxName)
		paths := a.Paths[:0]
		for _, p := range a.Paths {
			if clean, ok := Clean(strings.TrimSuffix(p, "/")); ok && len(paths) < MaxPaths {
				paths = append(paths, clean)
			}
		}
		if a.Paths = paths; a.Name != "" && len(paths) > 0 && len(kept) < MaxAreas {
			kept = append(kept, a)
		}
	}
	reply.Areas = kept
	return reply, nil
}

// Clip is text trimmed, with its spaces collapsed, and at most runes long.
func Clip(text string, runes int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > runes {
		return string(r[:runes])
	}
	return text
}
