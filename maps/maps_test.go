package maps

import (
	"slices"
	"strings"
	"testing"
)

func TestNewLayoutPackages(t *testing.T) {
	layout := NewLayout(map[string]int{
		"README.md":                         5,
		"go.mod":                            3,
		"oss/README.md":                     10,
		"oss/go.mod":                        4,
		"oss/app/README.md":                 2,
		"oss/app/src/main.tsx":              40,
		"oss/app/src/deep/x.tsx":            8,
		"oss/internal/store/README.md":      1,
		"oss/internal/store/store.go":       100,
		"oss/internal/gitlocal/git.go":      50,
		"oss/internal/gitlocal/sub/more.go": 5,
		"oss/cmd/baum/main.go":              20,
		"ui/src/routes/page.tsx":            30,
		"ui/src/routes/page_test.tsx":       12,
		"ui/pnpm-lock.yaml":                 9000,
		"oss/third_party/lib/lib.go":        70,
		"oss/app/vendor/lib/README.md":      3,
		"tools/x.go":                        6,
	})
	got := map[string]string{}
	for _, f := range layout.Files {
		got[f.Path] = f.Package
	}
	for path, want := range map[string]string{
		// The top is a container: its own files are Root's.
		"README.md": Root, "go.mod": Root,
		// oss's README covers packages below it, so it is a container too.
		"oss/README.md": "oss", "oss/go.mod": "oss",
		// A leaf package holds everything under it.
		"oss/app/src/main.tsx": "oss/app", "oss/app/src/deep/x.tsx": "oss/app",
		"oss/internal/store/store.go": "oss/internal/store",
		// Files in no README package go to at most two levels below their
		// container.
		"oss/internal/gitlocal/git.go": "oss/internal/gitlocal", "oss/internal/gitlocal/sub/more.go": "oss/internal/gitlocal",
		"oss/cmd/baum/main.go":   "oss/cmd/baum",
		"ui/src/routes/page.tsx": "ui/src", "ui/src/routes/page_test.tsx": "ui/src",
		"tools/x.go": "tools",
	} {
		if got[path] != want {
			t.Errorf("%s: package %q, want %q", path, got[path], want)
		}
	}
	// A vendored README marks no package: oss/app stays a leaf.
	for _, left := range []string{"ui/pnpm-lock.yaml", "oss/third_party/lib/lib.go", "oss/app/vendor/lib/README.md"} {
		if _, ok := got[left]; ok {
			t.Errorf("%s is listed", left)
		}
	}
	if !slices.IsSortedFunc(layout.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) }) {
		t.Error("files are not sorted")
	}
	var paths []string
	for _, p := range layout.Packages {
		paths = append(paths, p.Path)
	}
	if !layout.Packages[0].Readme {
		t.Fatal("the top has a README")
	}
	want := []string{Root, "oss", "oss/app", "oss/cmd/baum", "oss/internal/gitlocal", "oss/internal/store", "tools", "ui/src"}
	if !slices.Equal(paths, want) {
		t.Fatalf("packages = %v", paths)
	}
	app := layout.Packages[2]
	if app != (Package{Path: "oss/app", Readme: true, Files: 3, Lines: 50}) {
		t.Fatalf("oss/app = %+v", app)
	}
	if layout.Packages[7].Readme {
		t.Fatal("ui/src has no README")
	}
}

func TestNewLayoutEmpty(t *testing.T) {
	layout := NewLayout(nil)
	if layout.Files == nil || layout.Packages == nil || len(layout.Files)+len(layout.Packages) != 0 {
		t.Fatalf("layout = %#v", layout)
	}
}
