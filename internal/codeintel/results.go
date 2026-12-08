package codeintel

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

const (
	// maxLocations caps the locations one answer lists.
	maxLocations = 500
	// maxHoverBytes caps the hover text.
	maxHoverBytes = 16 << 10
	// previewContext is how many lines before and after a location its
	// preview shows; maxPreviewLineBytes caps each.
	previewContext      = 2
	maxPreviewLineBytes = 400
	// maxReadBytes caps a file read for previews or to open it.
	maxReadBytes = 16 << 20
)

// Where a location is.
const (
	WhereRepo       = "repo"
	WhereDependency = "dependency"
	WhereExternal   = "external"
)

// Location is one place an answer names. Line is 1-based and Character
// counts UTF-16 code units, as the request's coordinates do.
type Location struct {
	// Path is repository-relative (slash-separated) for a repo location and
	// absolute otherwise; Display is what to show for it.
	Path         string        `json:"path"`
	Line         int           `json:"line"`
	Character    int           `json:"character"`
	EndLine      int           `json:"endLine"`
	EndCharacter int           `json:"endCharacter"`
	Where        string        `json:"where"`
	Display      string        `json:"display"`
	Preview      []PreviewLine `json:"preview"`
	// readable is set when the file was read for the preview; only such a
	// location outside the repository may be read with External.
	readable bool
}

// PreviewLine is one line of a location's file, 1-based.
type PreviewLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// Range is a span in the queried file, in the request's coordinates.
type Range struct {
	Line         int `json:"line"`
	Character    int `json:"character"`
	EndLine      int `json:"endLine"`
	EndCharacter int `json:"endCharacter"`
}

// Hover is the information about a symbol, as markdown.
type Hover struct {
	Markdown string `json:"markdown"`
	Range    *Range `json:"range,omitempty"`
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
	End   lspPosition `json:"end"`
}

// lspLocation is a Location or a LocationLink, read as one.
type lspLocation struct {
	URI   string    `json:"uri"`
	Range *lspRange `json:"range"`
	// A LocationLink's.
	TargetURI            string    `json:"targetUri"`
	TargetRange          *lspRange `json:"targetRange"`
	TargetSelectionRange *lspRange `json:"targetSelectionRange"`
}

// rawLocation is a location as a server names it.
type rawLocation struct {
	uri string
	rng lspRange
}

// parseLocations reads a definition-like answer: null, a Location, or an
// array of Locations or LocationLinks. A link's selection range (the name)
// is used over its whole range.
func parseLocations(raw json.RawMessage) []rawLocation {
	raw = bytes.TrimSpace(raw)
	var items []lspLocation
	switch {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")):
		return nil
	case raw[0] == '[':
		if json.Unmarshal(raw, &items) != nil {
			return nil
		}
	default:
		var one lspLocation
		if json.Unmarshal(raw, &one) != nil {
			return nil
		}
		items = []lspLocation{one}
	}
	var out []rawLocation
	for _, item := range items {
		uri, rng := item.URI, item.Range
		if item.TargetURI != "" {
			uri, rng = item.TargetURI, item.TargetSelectionRange
			if rng == nil {
				rng = item.TargetRange
			}
		}
		if uri == "" || rng == nil {
			continue
		}
		out = append(out, rawLocation{uri, *rng})
	}
	return out
}

// uriPath is the file path of a file: URI, or "" for another scheme.
func uriPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" {
		return ""
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		// file:///C:/x is /C:/x.
		p = strings.TrimPrefix(p, "/")
	}
	return filepath.Clean(filepath.FromSlash(p))
}

// pathURI is the file: URI of an absolute path.
func pathURI(p string) string {
	p = filepath.ToSlash(p)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// places say where files are, to classify and show the paths servers name.
type places struct {
	// roots are the worktree and the clone's working tree, each as given
	// and with links resolved.
	roots []string
	home  string
	// goroot is $GOROOT, for showing the standard library's files.
	goroot string
}

func newPlaces(worktree, clone, home, goroot string) places {
	var roots []string
	for _, dir := range []string{worktree, clone} {
		if dir == "" {
			continue
		}
		roots = append(roots, filepath.Clean(dir))
		if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != filepath.Clean(dir) {
			roots = append(roots, resolved)
		}
	}
	return places{roots: roots, home: home, goroot: goroot}
}

// within is p relative to dir, slash-separated, when p is dir or below it.
func within(dir, p string) (string, bool) {
	if dir == "" {
		return "", false
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// classify says where an absolute path is, and the path and display a
// location there gets.
func (pl places) classify(abs string) (where, p, display string) {
	for _, root := range pl.roots {
		rel, ok := within(root, abs)
		if !ok || rel == "." {
			continue
		}
		if slices.ContainsFunc(strings.Split(rel, "/"), func(part string) bool { return dependencyNames[part] }) {
			return WhereDependency, abs, rel
		}
		return WhereRepo, rel, rel
	}
	return WhereExternal, abs, pl.shorten(abs)
}

// cargoRegistry is the index directory of cargo's registry sources, which
// says nothing to a reader.
var cargoRegistry = regexp.MustCompile(`/\.cargo/registry/src/[^/]+/`)

// shorten writes $GOROOT and the home directory as such, and leaves out
// cargo's registry index directory.
func (pl places) shorten(abs string) string {
	display := filepath.ToSlash(abs)
	if rel, ok := within(pl.goroot, abs); ok && pl.goroot != "" {
		display = "$GOROOT/" + rel
	} else if rel, ok := within(pl.home, abs); ok && pl.home != "" {
		display = "~/" + rel
	}
	return cargoRegistry.ReplaceAllString(display, "/.cargo/registry/.../")
}

// fileLines reads files' lines once each, for previews and conversions.
type fileLines map[string][]string

func (f fileLines) get(p string) []string {
	if lines, ok := f[p]; ok {
		return lines
	}
	var lines []string
	if data, err := readCapped(p, maxReadBytes); err == nil && bytes.IndexByte(data, 0) < 0 {
		lines = strings.Split(string(data), "\n")
		for i, line := range lines {
			lines[i] = strings.TrimSuffix(line, "\r")
		}
	}
	f[p] = lines
	return lines
}

func readCapped(p string, limit int64) ([]byte, error) {
	file, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(&limitedReader{file, limit})
	return buf.Bytes(), err
}

type limitedReader struct {
	r interface{ Read([]byte) (int, error) }
	n int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errTooLarge
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.r.Read(p)
	l.n -= int64(n)
	return n, err
}

// mapper turns a server's locations into the API's.
type mapper struct {
	places   places
	worktree string
	// root is the worktree with links resolved; trusted are the directories,
	// links resolved, whose files outside the repository may be read: the
	// linked dependencies, the toolchains' sources and the module caches.
	root     string
	trusted  []string
	encoding string
	lines    fileLines
}

// readable reports whether file, with links resolved, is under one of dirs.
func readable(file string, dirs ...string) bool {
	resolved, err := filepath.EvalSymlinks(file)
	if err != nil {
		return false
	}
	for _, dir := range dirs {
		if _, ok := within(dir, resolved); ok && dir != "" {
			return true
		}
	}
	return false
}

// location maps one server location; ok is false for one that names no
// file. Only a file in the worktree, or under a trusted directory, is read
// for the preview: a pull request can commit a link to anywhere, and a
// server can name any path. Any other location outside the repository is
// external with no preview, and External will not read it.
func (mp mapper) location(uri string, rng lspRange) (Location, bool) {
	abs := uriPath(uri)
	if abs == "" {
		return Location{}, false
	}
	where, p, display := mp.places.classify(abs)
	file := abs
	if where == WhereRepo {
		// Read the head's file, whichever checkout the server named.
		file = filepath.Join(mp.worktree, filepath.FromSlash(p))
	}
	var lines []string
	switch {
	case where == WhereRepo && readable(file, mp.root):
		lines = mp.lines.get(file)
	case where != WhereRepo && readable(file, mp.trusted...):
		lines = mp.lines.get(file)
	case where == WhereDependency:
		where, display = WhereExternal, mp.places.shorten(abs)
	}
	loc := Location{Path: p, Where: where, Display: display,
		Line: rng.Start.Line + 1, Character: mp.utf16(lines, rng.Start),
		EndLine: rng.End.Line + 1, EndCharacter: mp.utf16(lines, rng.End),
		readable: lines != nil}
	loc.Preview = preview(lines, rng.Start.Line)
	return loc, true
}

func (mp mapper) utf16(lines []string, pos lspPosition) int {
	if mp.encoding == "" || mp.encoding == encodingUTF16 || pos.Line < 0 || pos.Line >= len(lines) {
		return pos.Character
	}
	return fromEncoding(lines[pos.Line], pos.Character, mp.encoding)
}

// preview is the lines around line (0-based), each capped.
func preview(lines []string, line int) []PreviewLine {
	out := []PreviewLine{}
	for i := max(line-previewContext, 0); i <= line+previewContext && i < len(lines); i++ {
		out = append(out, PreviewLine{Line: i + 1, Text: cutUTF8(lines[i], maxPreviewLineBytes)})
	}
	return out
}

// locations maps, deduplicates, sorts and caps an answer: the queried file's
// locations first, then the repository's, its dependencies' and the rest,
// each by path and position.
func (mp mapper) locations(raw json.RawMessage, queried string) ([]Location, bool) {
	seen := map[[5]any]bool{}
	out := []Location{}
	for _, item := range parseLocations(raw) {
		loc, ok := mp.location(item.uri, item.rng)
		if !ok {
			continue
		}
		key := [5]any{loc.Path, loc.Line, loc.Character, loc.EndLine, loc.EndCharacter}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, loc)
	}
	rank := func(l Location) int {
		switch {
		case l.Where == WhereRepo && l.Path == queried:
			return 0
		case l.Where == WhereRepo:
			return 1
		case l.Where == WhereDependency:
			return 2
		}
		return 3
	}
	slices.SortStableFunc(out, func(a, b Location) int {
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra - rb
		}
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return a.Character - b.Character
	})
	truncated := len(out) > maxLocations
	if truncated {
		out = out[:maxLocations]
	}
	return out, truncated
}

// hover reads a hover answer: its contents as markdown (MarkupContent, a
// MarkedString or an array of them) and the range in the queried file,
// whose lines convert the range when the server counts otherwise. Empty
// contents are no hover.
func (mp mapper) hover(raw json.RawMessage, lines []string) *Hover {
	var answer struct {
		Contents json.RawMessage `json:"contents"`
		Range    *lspRange       `json:"range"`
	}
	if json.Unmarshal(raw, &answer) != nil {
		return nil
	}
	text := strings.TrimSpace(hoverMarkdown(answer.Contents))
	if text == "" {
		return nil
	}
	h := &Hover{Markdown: cutUTF8(text, maxHoverBytes)}
	if r := answer.Range; r != nil {
		h.Range = &Range{Line: r.Start.Line + 1, Character: mp.utf16(lines, r.Start), EndLine: r.End.Line + 1, EndCharacter: mp.utf16(lines, r.End)}
	}
	return h
}

func hoverMarkdown(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	switch raw[0] {
	case '"':
		var s string
		_ = json.Unmarshal(raw, &s)
		return s
	case '[':
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return ""
		}
		var parts []string
		for _, item := range items {
			if part := strings.TrimSpace(hoverMarkdown(item)); part != "" {
				parts = append(parts, part)
			}
		}
		return strings.Join(parts, "\n\n")
	case '{':
		var object struct {
			Kind     *string `json:"kind"`
			Value    string  `json:"value"`
			Language string  `json:"language"`
		}
		if json.Unmarshal(raw, &object) != nil {
			return ""
		}
		if object.Kind != nil {
			if *object.Kind == "markdown" {
				return object.Value
			}
			return fence("", object.Value)
		}
		return fence(object.Language, object.Value)
	}
	return ""
}

// fence is value as a fenced code block, with a fence longer than any run of
// backticks in it.
func fence(language, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	longest, run := 0, 0
	for _, r := range value {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	marks := strings.Repeat("`", max(3, longest+1))
	return marks + language + "\n" + value + "\n" + marks
}

// repoPath checks a request's path: relative, slash-separated, clean, inside
// the repository.
func repoPath(p string) bool {
	if p == "" || len(p) > 4096 || strings.ContainsRune(p, 0) || strings.Contains(p, "\\") || path.IsAbs(p) || path.Clean(p) != p || p == "." {
		return false
	}
	if filepath.IsAbs(filepath.FromSlash(p)) || filepath.VolumeName(filepath.FromSlash(p)) != "" {
		return false
	}
	return p != ".." && !strings.HasPrefix(p, "../")
}
