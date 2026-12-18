package areas

import (
	"bufio"
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"
)

// Bounds of the input: folders at most TreeDepth deep holding 0.2% of the
// code's lines or a feature weight of 1, at most TreeFolders of them, those
// with most feature work first. A folder whose own files hold at least
// FlatShare of the feature work lists its files with most of it, at most
// FlatFiles of them and Files in all. README openings are at most
// ReadmeRunes long.
const (
	TreeDepth   = 4
	TreeFolders = 400
	FlatShare   = 0.02
	FlatFiles   = 80
	Files       = 300
	ReadmeRunes = 300
)

// CodeFile is a code file of the tree and its lines.
type CodeFile struct {
	Path  string
	Lines int
}

// Tree reports whether a path is a file or folder of the tree's files.
func Tree(files []string) func(string) bool {
	known := map[string]bool{}
	for _, f := range files {
		for p := f; p != "." && p != "" && !known[p]; p = path.Dir(p) {
			known[p] = true
		}
	}
	return func(p string) bool { return known[p] }
}

// WeightAt is the feature weight at or below each path of the weighed
// files: each file and its folders.
func WeightAt(weights map[string]float64) map[string]float64 {
	at := map[string]float64{}
	for file, w := range weights {
		for p := file; p != "." && p != ""; p = path.Dir(p) {
			at[p] += w
		}
	}
	return at
}

// Layout is the tree as the suggestion sees it: its folders, the files of
// its flat folders and those flat folders. weights are the feature weight
// of each file of the tree; readme is a folder's README opening, "" when
// it has none; a file placed already, under an area, is not listed.
func Layout(code []CodeFile, weights map[string]float64, readme func(folder string) string, placed func(file string) bool) (folders []Folder, files []File, flat map[string]bool) {
	byPath := map[string]*Folder{}
	totalLines := 0
	for _, f := range code {
		totalLines += f.Lines
		for p := path.Dir(f.Path); p != "."; p = path.Dir(p) {
			folder := byPath[p]
			if folder == nil {
				folder = &Folder{Path: p}
				byPath[p] = folder
			}
			folder.Files++
			folder.Lines += f.Lines
		}
	}
	var total float64
	own := map[string]float64{}
	for file, w := range weights {
		total += w
		own[path.Dir(file)] += w
		for p := path.Dir(file); p != "."; p = path.Dir(p) {
			if folder := byPath[p]; folder != nil {
				folder.FeatureWeight += w
			}
		}
	}
	flat = map[string]bool{}
	for _, dir := range slices.Sorted(maps.Keys(own)) {
		if dir == "." || own[dir] < total*FlatShare {
			continue
		}
		flat[dir] = true
		var mine []string
		for file := range weights {
			if path.Dir(file) == dir && !placed(file) {
				mine = append(mine, file)
			}
		}
		slices.SortFunc(mine, func(a, b string) int { return cmp.Or(cmp.Compare(weights[b], weights[a]), strings.Compare(a, b)) })
		for _, file := range mine[:min(len(mine), FlatFiles, Files-len(files))] {
			files = append(files, File{Path: file, FeatureWeight: round2(weights[file])})
		}
	}
	var picked []*Folder
	for _, folder := range byPath {
		if strings.Count(folder.Path, "/") < TreeDepth && (float64(folder.Lines) >= float64(totalLines)*0.002 || folder.FeatureWeight >= 1) {
			picked = append(picked, folder)
		}
	}
	slices.SortFunc(picked, func(a, b *Folder) int {
		return cmp.Or(cmp.Compare(b.FeatureWeight, a.FeatureWeight), cmp.Compare(b.Lines, a.Lines), strings.Compare(a.Path, b.Path))
	})
	picked = picked[:min(len(picked), TreeFolders)]
	slices.SortFunc(picked, func(a, b *Folder) int { return strings.Compare(a.Path, b.Path) })
	for _, folder := range picked {
		folder.FeatureWeight = round2(folder.FeatureWeight)
		folder.Readme = readme(folder.Path)
		folders = append(folders, *folder)
	}
	return folders, files, flat
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

// TopFolder is a file's folder at most two levels deep.
func TopFolder(file string) string {
	parts := strings.Split(path.Dir(file), "/")
	return path.Join(parts[:min(2, len(parts))]...)
}

// Shorten is text with its spaces collapsed, cut to runes with an
// ellipsis.
func Shorten(text string, runes int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > runes {
		return string(r[:runes]) + "…"
	}
	return text
}

func lines(text string) *bufio.Scanner {
	scanner := bufio.NewScanner(strings.NewReader(text))
	scanner.Buffer(nil, 1<<20)
	return scanner
}

// Opening is a README's first paragraph of prose: not a heading, badge,
// list, table, code or HTML.
func Opening(text string, runes int) string {
	var para []string
	code := false
	for scanner := lines(text); scanner.Scan(); {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "```") {
			code = !code
			continue
		}
		switch {
		case code:
		case line == "" || strings.ContainsAny(line[:1], "#![<|>-*") || strings.HasPrefix(line, "1."):
			if len(para) > 0 {
				return Shorten(strings.Join(para, " "), runes)
			}
		default:
			para = append(para, line)
		}
	}
	return Shorten(strings.Join(para, " "), runes)
}

// Headings are a markdown document's headings, one per line, outside code,
// at most runes long.
func Headings(text string, runes int) string {
	var out []string
	code := false
	for scanner := lines(text); scanner.Scan(); {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "```") {
			code = !code
		}
		if !code && strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	joined := strings.Join(out, "\n")
	if r := []rune(joined); len(r) > runes {
		return string(r[:runes])
	}
	return joined
}
