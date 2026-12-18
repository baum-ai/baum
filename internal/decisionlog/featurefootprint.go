package decisionlog

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/baum-ai/baum/bundle"
)

// Footprints (README.md, "Footprints"): the files each feature touched,
// weighed by its pull requests and its sessions on their own, derived from
// the placements and stored per feature version.

// footprintSchema is the derived footprint of each feature of a version.
const footprintSchema = `
CREATE TABLE IF NOT EXISTS feature_footprint(
  version_id INTEGER NOT NULL, repository TEXT NOT NULL, feature_id TEXT NOT NULL, path TEXT NOT NULL,
  weight REAL NOT NULL, pulls_json TEXT NOT NULL, decisions_json TEXT NOT NULL,
  PRIMARY KEY(version_id, repository, feature_id, path));
CREATE INDEX IF NOT EXISTS feature_footprint_path ON feature_footprint(version_id, repository, path);`

// FootprintFile is one file of a feature's footprint: its weight, and the
// pull requests and decisions behind it.
type FootprintFile struct {
	Path         string   `json:"path"`
	Weight       float64  `json:"weight"`
	PullRequests []int    `json:"pull_requests"`
	Decisions    []string `json:"decisions"`
}

// counted reports a file a footprint counts: code, tests and migrations.
func counted(p string) bool {
	switch bundle.RoleForPath(p) {
	case bundle.RoleCode, bundle.RoleTest, bundle.RoleMigration:
		return true
	}
	return false
}

// footprintOf is a feature's footprint, by path. Each pull request, and
// each session on its own, weighs 1, spread evenly over the files it
// counts; one that counts none adds nothing.
func footprintOf(f *candidateFeature) []FootprintFile {
	byPath := map[string]*FootprintFile{}
	spread := func(paths []string, add func(*FootprintFile, string)) {
		kept := slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(paths))), func(p string) bool { return !counted(p) })
		for _, p := range kept {
			file := byPath[p]
			if file == nil {
				file = &FootprintFile{Path: p, PullRequests: []int{}, Decisions: []string{}}
				byPath[p] = file
			}
			file.Weight += 1 / float64(len(kept))
			add(file, p)
		}
	}
	for _, pull := range slices.SortedFunc(slices.Values(f.PullRequests), func(a, b candidatePull) int { return cmp.Compare(a.Number, b.Number) }) {
		spread(pull.Paths, func(file *FootprintFile, _ string) { file.PullRequests = append(file.PullRequests, pull.Number) })
	}
	sessions := slices.SortedFunc(maps.Keys(f.Cited), func(a, b SessionKey) int { return cmp.Or(cmp.Compare(a.Agent, b.Agent), cmp.Compare(a.ID, b.ID)) })
	for _, key := range sessions {
		cited := f.Cited[key]
		paths := make([]string, len(cited))
		for i, c := range cited {
			paths[i] = c.Path
		}
		spread(paths, func(file *FootprintFile, p string) {
			for _, c := range cited {
				if c.Path == p {
					file.Decisions = append(file.Decisions, c.Decision)
				}
			}
		})
	}
	out := make([]FootprintFile, 0, len(byPath))
	for _, file := range byPath {
		slices.Sort(file.Decisions)
		file.Decisions = slices.Compact(file.Decisions)
		out = append(out, *file)
	}
	slices.SortFunc(out, func(a, b FootprintFile) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// RefreshFootprints derives the footprints of the repository's current
// feature version again, after placement and consolidation, and rewrites
// those of the features whose footprint changed. A feature merged into
// another keeps none; the one it went into holds its pull requests.
func (s *Store) RefreshFootprints(ctx context.Context, repository string) (int, error) {
	version, err := liveVersion(ctx, s.db, repository, false, s.now())
	if err != nil || version == 0 {
		return 0, err
	}
	found, err := s.candidateFeatures(ctx, version, repository, time.Time{}, "")
	if err != nil {
		return 0, err
	}
	want := map[string][]FootprintFile{}
	for _, f := range found {
		if f.materialized {
			want[f.ID] = footprintOf(f)
		}
	}
	stored, err := s.footprints(ctx, version, repository, "")
	if err != nil {
		return 0, err
	}
	changed := 0
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		for id := range stored {
			if _, ok := want[id]; !ok {
				if _, err := tx.ExecContext(ctx, `DELETE FROM feature_footprint WHERE version_id=? AND repository=? AND feature_id=?`, version, repository, id); err != nil {
					return err
				}
				changed++
			}
		}
		for _, id := range slices.Sorted(maps.Keys(want)) {
			if footprintsEqual(stored[id], want[id]) {
				continue
			}
			changed++
			if _, err := tx.ExecContext(ctx, `DELETE FROM feature_footprint WHERE version_id=? AND repository=? AND feature_id=?`, version, repository, id); err != nil {
				return err
			}
			for _, file := range want[id] {
				pulls, _ := json.Marshal(file.PullRequests)
				decisions, _ := json.Marshal(file.Decisions)
				if _, err := tx.ExecContext(ctx, `INSERT INTO feature_footprint(version_id, repository, feature_id, path, weight, pulls_json, decisions_json) VALUES (?,?,?,?,?,?,?)`,
					version, repository, id, file.Path, file.Weight, string(pulls), string(decisions)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return changed, err
}

func footprintsEqual(a, b []FootprintFile) bool {
	return slices.EqualFunc(a, b, func(x, y FootprintFile) bool {
		return x.Path == y.Path && x.Weight == y.Weight && slices.Equal(x.PullRequests, y.PullRequests) && slices.Equal(x.Decisions, y.Decisions)
	})
}

// footprints are the stored footprints of the version's features, or of
// one when feature is set, each by path.
func (s *Store) footprints(ctx context.Context, version int64, repository, feature string) (map[string][]FootprintFile, error) {
	return readFootprints(ctx, s.db, version, repository, feature)
}

func readFootprints(ctx context.Context, q rowsQuerier, version int64, repository, feature string) (map[string][]FootprintFile, error) {
	type row struct {
		feature string
		file    FootprintFile
		pulls   string
		cited   string
	}
	rows, err := collect(func(rows *sql.Rows) (row, error) {
		var r row
		return r, rows.Scan(&r.feature, &r.file.Path, &r.file.Weight, &r.pulls, &r.cited)
	})(q.QueryContext(ctx, `SELECT feature_id, path, weight, pulls_json, decisions_json FROM feature_footprint
WHERE version_id=?1 AND repository=?2 AND (?3 = '' OR feature_id=?3) ORDER BY feature_id, path`, version, repository, feature))
	if err != nil {
		return nil, err
	}
	out := map[string][]FootprintFile{}
	for _, r := range rows {
		if err := json.Unmarshal([]byte(r.pulls), &r.file.PullRequests); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(r.cited), &r.file.Decisions); err != nil {
			return nil, err
		}
		out[r.feature] = append(out[r.feature], r.file)
	}
	return out, nil
}

// FootprintFolder is the files of a footprint directly in one folder
// ("." for the repository's top): their weight and count.
type FootprintFolder struct {
	Path   string  `json:"path"`
	Weight float64 `json:"weight"`
	Files  int     `json:"files"`
}

// FootprintShownFile is a file of a footprint as its page lists it.
type FootprintShownFile struct {
	Path         string  `json:"path"`
	Weight       float64 `json:"weight"`
	PullRequests []int   `json:"pull_requests"`
}

// Footprint is a feature's footprint as its page shows it: the total
// weight (one per pull request or session on its own that counted a file),
// its files grouped by the folder they are in, and its FootprintShownFiles
// heaviest files of FileCount; both heaviest first.
type Footprint struct {
	Weight    float64              `json:"weight"`
	FileCount int                  `json:"file_count"`
	Folders   []FootprintFolder    `json:"folders"`
	Files     []FootprintShownFile `json:"files"`
}

// FootprintShownFiles is how many files a footprint's detail lists.
const FootprintShownFiles = 100

// footprintView groups the files by the folder each is directly in, a
// plain directory grouping, and keeps the heaviest files.
func footprintView(files []FootprintFile) Footprint {
	byPath := map[string]*FootprintFolder{}
	out := Footprint{FileCount: len(files), Folders: []FootprintFolder{}, Files: []FootprintShownFile{}}
	for _, file := range files {
		out.Weight += file.Weight
		dir := path.Dir(file.Path)
		folder := byPath[dir]
		if folder == nil {
			folder = &FootprintFolder{Path: dir}
			byPath[dir] = folder
		}
		folder.Weight += file.Weight
		folder.Files++
	}
	for _, folder := range byPath {
		out.Folders = append(out.Folders, *folder)
	}
	heaviest := func(aw, bw float64, ap, bp string) int { return cmp.Or(cmp.Compare(bw, aw), strings.Compare(ap, bp)) }
	slices.SortFunc(out.Folders, func(a, b FootprintFolder) int { return heaviest(a.Weight, b.Weight, a.Path, b.Path) })
	sorted := slices.SortedFunc(slices.Values(files), func(a, b FootprintFile) int { return heaviest(a.Weight, b.Weight, a.Path, b.Path) })
	for _, file := range sorted[:min(len(sorted), FootprintShownFiles)] {
		out.Files = append(out.Files, FootprintShownFile{Path: file.Path, Weight: file.Weight, PullRequests: file.PullRequests})
	}
	return out
}

// RelatedFeature is another feature of the version sharing files with one:
// Shared is the weight they share, the smaller of the two on each file.
type RelatedFeature struct {
	ID     string  `json:"id"`
	Title  string  `json:"title"`
	Shared float64 `json:"shared_weight"`
	Files  int     `json:"shared_files"`
}

// relatedFeatures are the features sharing most weight with feature, at
// most limit.
func (s *Store) relatedFeatures(ctx context.Context, version int64, repository, feature string, limit int) ([]RelatedFeature, error) {
	found, err := collect(func(rows *sql.Rows) (RelatedFeature, error) {
		var r RelatedFeature
		return r, rows.Scan(&r.ID, &r.Title, &r.Shared, &r.Files)
	})(s.db.QueryContext(ctx, `SELECT o.feature_id, f.title, SUM(MIN(a.weight, o.weight)) AS shared, COUNT(*) FROM feature_footprint a
JOIN feature_footprint o ON o.version_id=a.version_id AND o.repository=a.repository AND o.path=a.path AND o.feature_id != a.feature_id
JOIN feature f ON f.id=o.feature_id AND f.merged_into IS NULL
WHERE a.version_id=?1 AND a.repository=?2 AND a.feature_id=?3
GROUP BY o.feature_id ORDER BY shared DESC, o.feature_id LIMIT ?4`, version, repository, feature, limit))
	if found == nil {
		found = []RelatedFeature{}
	}
	return found, err
}

// FeatureFootprint is a feature's footprint and related features, empty
// before its version's footprints are derived.
func (s *Store) FeatureFootprint(ctx context.Context, id string) (Footprint, []RelatedFeature, error) {
	var version int64
	var repository string
	if err := s.db.QueryRowContext(ctx, `SELECT version_id, repository FROM feature WHERE id=?`, id).Scan(&version, &repository); err != nil {
		return Footprint{}, nil, err
	}
	stored, err := s.footprints(ctx, version, repository, id)
	if err != nil {
		return Footprint{}, nil, err
	}
	related, err := s.relatedFeatures(ctx, version, repository, id, 6)
	return footprintView(stored[id]), related, err
}
