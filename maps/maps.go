// Package maps holds the pure rules of a repository's layout: what a
// package is and which package each file belongs to. It reads no database
// and no clone.
package maps

import (
	"path"
	"slices"
	"strings"

	"github.com/baum-ai/baum/bundle"
)

// Root is the package of the files directly in the repository's top
// directory.
const Root = "."

// File is one text file of the repository's tree.
type File struct {
	Path string `json:"path"`
	// Lines is its line count, which sizes it on the map.
	Lines int `json:"lines"`
	// Role is bundle.RoleForPath's: code, test, docs, config or migration.
	Role    string `json:"role"`
	Package string `json:"package"`
}

// Package is the unit both maps rate.
type Package struct {
	// Path is its directory, Root for the top one.
	Path string `json:"path"`
	// Readme is set when the directory holds a README.md.
	Readme bool `json:"readme"`
	Files  int  `json:"files"`
	Lines  int  `json:"lines"`
}

// Layout is a repository's packages and files, both by path.
type Layout struct {
	Packages []Package `json:"packages"`
	Files    []File    `json:"files"`
	// readmes and containers are the directories NewLayout found.
	readmes, containers map[string]bool
}

// NewLayout places the files, given as line counts by path, in packages.
// Generated and vendored files are left out.
//
// A package is a directory with a README.md, and a file belongs to the
// nearest one above it. A directory whose README covers other packages
// below it (and the repository's top, README or not) is a container: a
// file under it but in none of those packages belongs to the directory at
// most two levels below the container on its path. So a repository without
// READMEs has its packages at depth 2.
func NewLayout(lines map[string]int) Layout {
	readmes := map[string]bool{}
	topReadme := false
	for p := range lines {
		dir, base := path.Split(p)
		switch {
		case !strings.EqualFold(base, "README.md") || excluded(p):
		case dir == "":
			topReadme = true
		default:
			readmes[strings.TrimSuffix(dir, "/")] = true
		}
	}
	containers := map[string]bool{"": true}
	for dir := range readmes {
		for parent := parentDir(dir); ; parent = parentDir(parent) {
			if readmes[parent] {
				containers[parent] = true
			}
			if parent == "" {
				break
			}
		}
	}
	byPath := map[string]*Package{}
	layout := Layout{Files: []File{}, Packages: []Package{}, readmes: readmes, containers: containers}
	for p, n := range lines {
		if excluded(p) {
			continue
		}
		role := bundle.RoleForPath(p)
		pkg := packageOf(parentDir(p), readmes, containers)
		layout.Files = append(layout.Files, File{Path: p, Lines: n, Role: role, Package: pkg})
		entry := byPath[pkg]
		if entry == nil {
			entry = &Package{Path: pkg, Readme: readmes[pkg] || pkg == Root && topReadme}
			byPath[pkg] = entry
		}
		entry.Files++
		entry.Lines += n
	}
	for _, p := range byPath {
		layout.Packages = append(layout.Packages, *p)
	}
	slices.SortFunc(layout.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	slices.SortFunc(layout.Packages, func(a, b Package) int { return strings.Compare(a.Path, b.Path) })
	return layout
}

// excluded reports a generated or vendored file, which is in no package and
// marks none.
func excluded(p string) bool {
	role := bundle.RoleForPath(p)
	return role == bundle.RoleGenerated || role == bundle.RoleVendored
}

// packageOf is the package of a file in dir ("" for the top).
func packageOf(dir string, readmes, containers map[string]bool) string {
	owner := dir
	for owner != "" && !readmes[owner] {
		owner = parentDir(owner)
	}
	if !containers[owner] {
		return owner
	}
	below := strings.Split(strings.TrimPrefix(strings.TrimPrefix(dir, owner), "/"), "/")
	if below[0] == "" {
		below = nil
	}
	pkg := path.Join(append([]string{owner}, below[:min(2, len(below))]...)...)
	if pkg == "" {
		return Root
	}
	return pkg
}

func parentDir(p string) string {
	dir := path.Dir(p)
	if dir == "." {
		return ""
	}
	return dir
}
