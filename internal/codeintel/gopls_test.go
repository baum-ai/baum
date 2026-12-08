package codeintel

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A real gopls, when this machine has one: go to definition across two files
// of a module, and hover.
func TestRealGopls(t *testing.T) {
	gopls, err := exec.LookPath("gopls")
	if err != nil {
		t.Skip("gopls is not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go is not installed")
	}
	clone, _ := newClone(t)
	write(t, filepath.Join(clone, "go.mod"), "module example.com/widgets\n\ngo 1.21\n")
	write(t, filepath.Join(clone, "use.go"), "package main\n\nfunc use() string {\n\treturn helper()\n}\n")
	write(t, filepath.Join(clone, "helper.go"), "package main\n\n// helper says hello.\nfunc helper() string { return \"hello\" }\n")
	gitIn(t, clone, "add", "-A")
	gitIn(t, clone, "commit", "-q", "-m", "Module")
	head := gitIn(t, clone, "rev-parse", "HEAD")
	m := New(Options{Dir: filepath.Join(t.TempDir(), "code-intel")})
	t.Cleanup(m.Close)
	m.locate = locator{lookPath: func(name string) (string, error) {
		if name == "gopls" {
			return gopls, nil
		}
		return exec.LookPath(name)
	}}
	target := Target{Clone: clone, Repository: repository, Head: head}
	// gopls may take a while to load the module the first time.
	var answer Answer
	deadline := time.Now().Add(2 * time.Minute)
	for {
		answer, err = m.Query(context.Background(), target, Query{Kind: KindDefinition, Path: "use.go", Line: 4, Character: 9})
		if err != nil {
			t.Fatal(err)
		}
		if len(answer.Locations) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if len(answer.Locations) != 1 {
		t.Fatalf("definition = %+v", answer)
	}
	loc := answer.Locations[0]
	if loc.Where != WhereRepo || loc.Path != "helper.go" || loc.Line != 4 || loc.Character != 5 || loc.EndCharacter != 11 {
		t.Errorf("definition = %+v", loc)
	}
	hover, err := m.Query(context.Background(), target, Query{Kind: KindHover, Path: "use.go", Line: 4, Character: 9})
	if err != nil || hover.Hover == nil {
		t.Fatalf("hover = %+v, %v", hover, err)
	}
	if want := "func helper() string"; !strings.Contains(hover.Hover.Markdown, want) {
		t.Errorf("hover = %q", hover.Hover.Markdown)
	}
}
