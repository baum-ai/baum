package locallink

import (
	"context"
	"maps"
	"testing"

	"github.com/baum-ai/baum/internal/locallink/linktest"
)

func TestReadCustomPropertiesKeepsEachNamesFirstDefinition(t *testing.T) {
	f := linktest.New(t)
	writeIn(t, f, "a/palette.css", ":root {\n  --brand: #0a7f5a;\n  --text-secondary: var(--ink-600);\n}\n")
	writeIn(t, f, "b/dark.css", "[data-theme=dark] { --brand: #3fb68b; --ink-600: #888 }\n")
	linktest.Git(t, f.Repo, "add", "-A")
	linktest.Git(t, f.Repo, "commit", "-q", "-m", "Palette")
	head := linktest.Git(t, f.Repo, "rev-parse", "HEAD")

	got, err := ReadCustomProperties(context.Background(), CustomPropertiesRequest{Dir: f.Repo, Repository: linktest.Repository, Head: head})
	if err != nil || !got.Available || got.Truncated {
		t.Fatalf("result = %+v, %v", got, err)
	}
	want := map[string]string{"--brand": "#0a7f5a", "--text-secondary": "var(--ink-600)", "--ink-600": "#888"}
	if !maps.Equal(got.Properties, want) {
		t.Fatalf("properties = %v, want %v", got.Properties, want)
	}

	missing, err := ReadCustomProperties(context.Background(), CustomPropertiesRequest{Dir: f.Repo, Repository: linktest.Repository})
	if err != nil || missing.Available || missing.Code != CodeNoHead {
		t.Fatalf("no head: %+v, %v", missing, err)
	}
}
