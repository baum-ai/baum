// Package generatetest is a stub model backend for tests of "the generation pipeline":
// it returns canned documents without calling a model, and records the run
// directories it was given.
package generatetest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/bundle"
)

// Backend is an agent.Backend and a generate.CheckedBackend whose runs a test
// scripts. With no RunFunc it returns Document(request.Directory) as the model
// "stub-model", with usage.
type Backend struct {
	// BackendName defaults to claude.
	BackendName string
	CheckErr    error
	Version     string
	RunFunc     func(ctx context.Context, request agent.Request, n int) (agent.Result, error)

	mu sync.Mutex
	// Requests are the requests received, in order. Directories are the run
	// directories of them, and Existed whether each held a bundle.json and a
	// checkout when the backend ran.
	Requests []agent.Request
	Existed  []bool
}

// Name implements agent.Backend.
func (b *Backend) Name() string {
	if b.BackendName == "" {
		return agent.BackendClaude
	}
	return b.BackendName
}

// Check implements generate.CheckedBackend.
func (b *Backend) Check(context.Context) (string, error) { return b.Version, b.CheckErr }

// Run implements agent.Backend.
func (b *Backend) Run(ctx context.Context, request agent.Request) (agent.Result, error) {
	b.mu.Lock()
	n := len(b.Requests)
	b.Requests = append(b.Requests, request)
	_, bundleErr := os.Stat(filepath.Join(request.Directory, "bundle.json"))
	_, headErr := os.Stat(filepath.Join(request.Directory, "head"))
	b.Existed = append(b.Existed, bundleErr == nil && headErr == nil)
	b.mu.Unlock()
	if b.RunFunc != nil {
		return b.RunFunc(ctx, request, n)
	}
	if IsV2Stage(request.Stage) {
		document, err := V2Reply(request)
		if err != nil {
			return agent.Result{}, err
		}
		return agent.Result{Document: document, Model: "stub-model", Calls: 1, Tokens: 100, Usage: agent.Usage{Input: 60, Output: 40}}, nil
	}
	document, err := Document(request.Directory, nil)
	if err != nil {
		return agent.Result{}, err
	}
	return agent.Result{Document: document, Model: "stub-model", Calls: 1, Tokens: 100, Usage: agent.Usage{Input: 60, Output: 40}}, nil
}

// Document builds a valid model document for the bundle the loop wrote into
// dir: one section holding every hunk, anchored at the first. edit, when not
// nil, changes the decoded document before it is encoded.
func Document(dir string, edit func(map[string]any)) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "bundle.json"))
	if err != nil {
		return nil, err
	}
	return DocumentFor(raw, edit)
}

// DocumentFor is Document for the encoded bundle, for a stub that sees only
// the prompt.
func DocumentFor(raw []byte, edit func(map[string]any)) ([]byte, error) {
	var b bundle.Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	if len(b.Diff) == 0 {
		return nil, fmt.Errorf("the bundle has no hunks")
	}
	ids := make([]string, len(b.Diff))
	for i, hunk := range b.Diff {
		ids[i] = hunk.ID
	}
	document := map[string]any{
		"schema": "baum.review/1",
		"summary": map[string]any{
			"text": "Adds notes, settings and a renamed guide.", "review_exchange": map[string]any{"summary": "No reviews available."},
			"context": map[string]any{"area": map[string]any{
				"text": "The demo app keeps notes and settings beside its guide.",
				"refs": []any{map[string]any{"path": b.Diff[0].Path, "symbol": nil}},
			}},
			"change_kind": "feature", "implements": []any{}, "release_note": nil, "breaking_change": nil, "attention": nil,
			"recommendation": nil,
			"authorship":     map[string]any{"declared": "unknown", "declared_tools": []any{}, "anchors": []any{}},
		},
		"relations": []any{},
		"sections": []any{map[string]any{
			"id": "sec_changes", "title": "Changes", "kind": "logical", "hunks": ids,
			"summary":   map[string]any{"text": "The whole change.", "anchors": []any{map[string]any{"type": "hunk", "id": ids[0]}}},
			"attention": map[string]any{"text": "Check the settings handling.", "refs": []any{"rsk_settings", "ev_unit"}},
			"assessment": map[string]any{
				"level": 3, "factors": []any{"untrusted_input"},
				"reasons": []any{map[string]any{"text": "Settings come from the environment.", "anchors": []any{map[string]any{"type": "hunk", "id": ids[0]}}}},
			},
			"risks": []any{map[string]any{
				"id": "rsk_settings", "tier": "medium", "category": "data_integrity", "source": "model",
				"text": "Settings are read from the environment without validation.", "finding": nil,
				"anchors": []any{map[string]any{"type": "hunk", "id": ids[0]}},
			}},
			"evidence": []any{map[string]any{
				"id": "ev_unit", "kind": "test", "claim": "The change is covered by the demo tests.", "status": "asserted", "source": "model",
				"anchors": []any{map[string]any{"type": "hunk", "id": ids[0]}}, "detail": nil,
			}},
			"blocks": []any{},
		}},
	}
	if edit != nil {
		edit(document)
	}
	return json.Marshal(document)
}

// TwoSections splits the stub document into a section of the first hunk,
// sec_changes, and one of the others, sec_rest, so one can fail while the
// other is written. Pass it as Document's edit.
func TwoSections(d map[string]any) {
	section := d["sections"].([]any)[0].(map[string]any)
	hunks := section["hunks"].([]string)
	first, second := map[string]any{}, map[string]any{}
	for key, value := range section {
		first[key], second[key] = value, value
	}
	first["hunks"] = hunks[:1]
	second["id"], second["title"], second["hunks"] = "sec_rest", "The rest", hunks[1:]
	anchor := []any{map[string]any{"type": "hunk", "id": hunks[1]}}
	second["summary"] = map[string]any{"text": "The rest of the change.", "anchors": anchor}
	second["attention"] = nil
	second["risks"], second["evidence"] = []any{}, []any{}
	second["assessment"] = map[string]any{"level": 2, "factors": []any{}, "reasons": []any{map[string]any{"text": "Small.", "anchors": anchor}}}
	d["sections"] = []any{first, second}
}

// IsV2Stage reports whether stage is a level call of a baum.review/2 run
// (agent/orchestrate).
func IsV2Stage(stage string) bool {
	return stage == "map" || stage == "context" || stage == "overview" ||
		strings.HasPrefix(stage, "section-") || strings.HasPrefix(stage, "tile-")
}

// V2Reply returns a valid reply for one level call of a baum.review/2 run
// against the bundle.json in request.Directory: one logical section covering
// every hunk, or two when twoSections is false/true via V2ReplyWith.
func V2Reply(request agent.Request) ([]byte, error) {
	return V2ReplyWith(request, false)
}

// V2ReplyWith returns a valid baum.review/2 level reply for request. With
// twoSections and at least two hunks in the bundle, the map splits them into
// sec_changes and sec_rest so tests can fail or retry one section.
func V2ReplyWith(request agent.Request, twoSections bool) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(request.Directory, "bundle.json"))
	if err != nil {
		return nil, err
	}
	var b bundle.Bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	if len(b.Diff) == 0 {
		return nil, fmt.Errorf("the bundle has no hunks")
	}
	ids := make([]string, len(b.Diff))
	for i, h := range b.Diff {
		ids[i] = h.ID
	}
	cite := func(id string) []any {
		return []any{map[string]any{"type": "hunk", "id": id, "lines": nil}}
	}
	var reply any
	switch {
	case request.Stage == "map":
		var sections []any
		if twoSections && len(ids) >= 2 {
			sections = []any{
				map[string]any{
					"id": "sec_changes", "title": "Changes", "kind": "logical", "hunks": ids[:1],
					"gist": "Changes the first file.", "scope": nil, "level": 3,
					"level_reasons": []any{map[string]any{"text": "Settings come from the environment.", "cites": cite(ids[0])}},
				},
				map[string]any{
					"id": "sec_rest", "title": "The rest", "kind": "logical", "hunks": ids[1:],
					"gist": "Changes the rest of the files.", "scope": nil, "level": 2,
					"level_reasons": []any{map[string]any{"text": "Small.", "cites": cite(ids[1])}},
				},
			}
		} else {
			sections = []any{
				map[string]any{
					"id": "sec_changes", "title": "Changes", "kind": "logical", "hunks": ids,
					"gist": "The whole change.", "scope": nil, "level": 3,
					"level_reasons": []any{map[string]any{"text": "Settings come from the environment.", "cites": cite(ids[0])}},
				},
			}
		}
		reply = map[string]any{"change_kind": "feature", "sections": sections, "tiles": []any{}}
	case strings.HasPrefix(request.Stage, "section-"):
		hunkID := ids[0]
		if request.Stage == "section-sec-rest" && len(ids) >= 2 {
			hunkID = ids[1]
		}
		reply = map[string]any{
			"keep": false,
			"body": []any{
				map[string]any{"type": "prose", "title": nil, "kind": nil, "text": "The whole change.", "items": nil, "tile": nil},
				map[string]any{"type": "points", "title": nil, "kind": nil, "text": nil, "items": []any{
					map[string]any{"text": "Updates the code.", "more": nil, "tone": nil, "cites": cite(hunkID)},
				}, "tile": nil},
			},
			"risks": []any{}, "tiles": []any{}, "propose": nil,
		}
	case request.Stage == "context":
		reply = map[string]any{
			"area":       map[string]any{"text": "The demo app keeps notes and settings beside its guide.", "files": []string{b.Diff[0].Path}},
			"reached_by": map[string]any{"text": "", "files": []string{}},
			"contracts":  map[string]any{"text": "", "files": []string{}},
			"related":    map[string]any{"text": "", "files": []string{}},
		}
	case request.Stage == "overview":
		reply = map[string]any{
			"summary":     "Adds notes, settings and a renamed guide.",
			"verdict":     map[string]any{"decision": "approve", "text": "Merge it.", "points": []any{}},
			"risk_why":    "Settings come from the environment.",
			"screenshots": []any{},
			"videos":      []any{},
			"diagram":     nil,
			"intent":      []any{},
		}
	case strings.HasPrefix(request.Stage, "tile-"):
		reply = map[string]any{}
	default:
		return nil, fmt.Errorf("unexpected v2 stage %q", request.Stage)
	}
	return json.Marshal(reply)
}
