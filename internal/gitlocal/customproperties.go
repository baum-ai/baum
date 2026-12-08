package gitlocal

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
)

// MaxCustomPropertyBytes caps what CustomProperties reads: git grep's output,
// one line per definition. Past it the call fails with
// bundle.ErrOutputTooLarge.
const MaxCustomPropertyBytes = 4 << 20

// customPropertyFiles are the files whose CSS custom properties
// CustomProperties reads: stylesheets and the component formats that hold
// them.
var customPropertyFiles = []string{
	"*.css", "*.scss", "*.sass", "*.less", "*.pcss", "*.postcss", "*.styl",
	"*.vue", "*.svelte", "*.astro",
}

// customPropertyPattern is a definition, `--name: value`, its value up to
// the `;`, `{` or `}` that ends it or the end of the line (POSIX extended,
// for git grep -E).
const customPropertyPattern = `--[A-Za-z0-9_-]+[[:space:]]*:[^;{}]*`

// CustomProperty is one CSS custom property definition.
type CustomProperty struct {
	Name, Value string
}

// CustomProperties lists the CSS custom property definitions of the style
// files at commit, in git grep's order: by path, then line. It reads the
// commit's blobs from the private mirror (never the working tree) and fetches
// nothing; a value that runs onto another line is cut at the line's end.
func (r *Repo) CustomProperties(ctx context.Context, commit string) ([]CustomProperty, error) {
	if !validOID(commit) {
		return nil, ErrInvalidInput
	}
	done, err := r.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	args := append([]string{
		"grep", "--no-color", "--no-textconv", "-I", "-h", "-o", "-E", "-e", customPropertyPattern, commit, "--",
	}, customPropertyFiles...)
	out, err := r.read(ctx, MaxCustomPropertyBytes, args...)
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
		// git grep found nothing.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []CustomProperty
	for line := range bytes.Lines(out) {
		name, value, ok := strings.Cut(strings.TrimSpace(string(line)), ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if ok && strings.HasPrefix(name, "--") && value != "" {
			found = append(found, CustomProperty{Name: name, Value: value})
		}
	}
	return found, nil
}
