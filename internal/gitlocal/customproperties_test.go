package gitlocal

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCustomProperties(t *testing.T) {
	f := newFixture(t)
	write(t, f.dir, "styles/palette.css", ":root {\n  --brand: #0a7f5a;\n  --ink-600: color-mix(in srgb, var(--ink) 75%, white);\n}\n", 0o644)
	write(t, f.dir, "app/Button.vue", "<style>\n.button { --edge: hsl(220deg 70% 50%); --gap: 4px }\n</style>\n", 0o644)
	write(t, f.dir, "app/theme.ts", "export const css = `--not-a-style-file: red;`;\n", 0o644)
	rev := commit(t, f.dir, "styles")
	r := open(t, f.dir, Options{})
	ctx := context.Background()

	got, err := r.CustomProperties(ctx, rev)
	if err != nil {
		t.Fatal(err)
	}
	want := []CustomProperty{
		{"--edge", "hsl(220deg 70% 50%)"},
		{"--gap", "4px"},
		{"--brand", "#0a7f5a"},
		{"--ink-600", "color-mix(in srgb, var(--ink) 75%, white)"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("properties = %q, want %q", got, want)
	}

	got, err = r.CustomProperties(ctx, f.base)
	if err != nil || len(got) != 0 {
		t.Fatalf("a commit without style files = %q, %v; want none", got, err)
	}
	if _, err := r.CustomProperties(ctx, "main"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a ref, not an oid: err = %v, want ErrInvalidInput", err)
	}
	if _, err := r.CustomProperties(ctx, strings.Repeat("b", 40)); err == nil {
		t.Fatal("an unknown commit: want an error")
	}
}
