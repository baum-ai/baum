package decisionlog

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/baum-ai/baum/features/areas"
)

// Sources (README.md, "Areas", "Sources"): lists of named entries with code
// paths, kept outside the feature log, that the area suggestion is given.

// AreaSource is one source.
type AreaSource interface {
	// Kind names the source; its entries are marked seen under it.
	Kind() string
	// Read gives the repository's entries, whose IDs are unique and lasting
	// within the source. present is false when the repository has no such
	// source; an error is a read that failed. It may be called on every
	// areas' pass (FeatureTick), so one that is slow keeps its last answer.
	Read(ctx context.Context, repository, dir string, layout MapLayout) (entries []areas.SourceEntry, present bool, err error)
}

const (
	// AreaSourceEntries is the most entries one suggestion is sent, new ones
	// first; new ones past it stay unseen.
	AreaSourceEntries = 200
	// areaSourcesDone is areaSourcesSeen's Last after a successful call.
	areaSourcesDone = "done"
)

// areaSourcesSeen is what the suggestion was sent from sources: the IDs of
// the entries of each source read, by its kind. Last is how the last
// suggestion ended when only sources asked for it (areaSourcesDone or
// areaFailed), "" when the last was about anything else: the suggestion key
// keeps what the last one about the map itself was about.
type areaSourcesSeen struct {
	Seen map[string][]string `json:"seen,omitempty"`
	Last string              `json:"last,omitempty"`
}

func (s areaSourcesSeen) read(kind string) bool {
	_, ok := s.Seen[kind]
	return ok
}

// saveAreaSources writes the repository's sources state when it changed.
func saveAreaSources(ctx context.Context, tx *sql.Tx, repository string, before, after areaSourcesSeen) error {
	was, err := json.Marshal(before)
	if err != nil {
		return err
	}
	now, err := json.Marshal(after)
	if err != nil || string(was) == string(now) {
		return err
	}
	return setAreaState(ctx, tx, repository, "sources_seen_json", string(now))
}

// areaSourceRead is what the sources gave: the entries to send, whether one
// is new, and the kinds that were read.
type areaSourceRead struct {
	entries []areas.SourceEntry
	fresh   bool
	kinds   []string
}

// mark is seen once the entries were sent in a successful call.
func (r areaSourceRead) mark(seen areaSourcesSeen) areaSourcesSeen {
	out := areaSourcesSeen{Seen: map[string][]string{}, Last: seen.Last}
	for kind, ids := range seen.Seen {
		out.Seen[kind] = slices.Clone(ids)
	}
	for _, kind := range r.kinds {
		ids := orEmpty(out.Seen[kind])
		for _, e := range r.entries {
			if e.Kind == kind {
				ids = append(ids, e.ID)
			}
		}
		slices.Sort(ids)
		out.Seen[kind] = slices.Compact(ids)
	}
	return out
}

// readAreaSources reads the sources, those never read before first. When
// the wait since the last suggestion is not over (waited), only a new entry
// of one of those asks for a suggestion, so the others are read only with
// one. An entry's ID gets its kind before it, and is made valid text, as it is
// stored; entries without a name or a
// path in the default branch's tree are left out, and so not seen.
func (w *FeatureWorker) readAreaSources(ctx context.Context, repository, dir string, seen areaSourcesSeen, tree *areaTree, waited bool) (areaSourceRead, error) {
	var out areaSourceRead
	sources := slices.Clone(w.AreaSources)
	slices.SortStableFunc(sources, func(a, b AreaSource) int {
		switch x, y := seen.read(a.Kind()), seen.read(b.Kind()); {
		case x == y:
			return 0
		case y:
			return -1
		}
		return 1
	})
	sent := map[string]bool{}
	for _, source := range sources {
		kind := source.Kind()
		if !waited && !out.fresh && seen.read(kind) {
			break
		}
		entries, ok, err := w.readAreaSource(ctx, source, repository, dir, tree.layout)
		if err != nil {
			return out, err
		}
		if !ok {
			continue
		}
		out.kinds = append(out.kinds, kind)
		for _, e := range entries {
			id := strings.ToValidUTF8(kind+":"+e.ID, "\uFFFD")
			entry := areas.SourceEntry{ID: id, Kind: kind, Name: areas.Clip(e.Name, areas.MaxName), Detail: areas.Clip(e.Detail, areas.MaxDescription),
				New: !slices.Contains(seen.Seen[kind], id)}
			for _, raw := range e.Paths {
				if p, ok := areas.Clean(strings.TrimSuffix(raw, "/")); ok && tree.has(p) && !slices.Contains(entry.Paths, p) && len(entry.Paths) < areas.MaxPaths {
					entry.Paths = append(entry.Paths, p)
				}
			}
			if e.ID == "" || entry.Name == "" || len(entry.Paths) == 0 || sent[id] {
				continue
			}
			sent[id] = true
			out.fresh = out.fresh || entry.New
			out.entries = append(out.entries, entry)
		}
	}
	slices.SortStableFunc(out.entries, func(a, b areas.SourceEntry) int {
		switch {
		case a.New == b.New:
			return 0
		case a.New:
			return -1
		}
		return 1
	})
	out.entries = out.entries[:min(len(out.entries), AreaSourceEntries)]
	return out, nil
}

// readAreaSource reads one source; false when the repository lacks it, or
// when reading it failed, now or in the last FeatureBackoff. The error is an
// interruption.
func (w *FeatureWorker) readAreaSource(ctx context.Context, source AreaSource, repository, dir string, layout MapLayout) ([]areas.SourceEntry, bool, error) {
	key := repository + "\n" + source.Kind()
	w.mu.Lock()
	retry := w.sourceRetryAt[key]
	w.mu.Unlock()
	if w.now().Before(retry) {
		return nil, false, nil
	}
	entries, present, err := source.Read(ctx, repository, dir, layout)
	if err == nil {
		return entries, present, nil
	}
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	w.mu.Lock()
	if w.sourceRetryAt == nil {
		w.sourceRetryAt = map[string]time.Time{}
	}
	w.sourceRetryAt[key] = w.now().Add(FeatureBackoff)
	w.mu.Unlock()
	w.logger().Warn("areas: source not read; it is read again later", "repository", repository, "source", source.Kind(), "error", err)
	return nil, false, nil
}
