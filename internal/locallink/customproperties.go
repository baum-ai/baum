package locallink

import (
	"context"
	"errors"
	"fmt"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/gitlocal"
)

// MaxCustomProperties caps the definitions CustomPropertiesResult holds.
const MaxCustomProperties = 20000

// CustomPropertiesRequest names the commit whose CSS custom properties to
// read, and where.
type CustomPropertiesRequest struct {
	// Dir is a directory inside the clone; "" means the current directory.
	Dir string
	// Repository is the pull request's "owner/name"; the clone must have a
	// remote for it, as Resolve requires.
	Repository string
	// Head is the commit to read, full or abbreviated.
	Head string
}

// CustomPropertiesResult is the outcome of ReadCustomProperties.
type CustomPropertiesResult struct {
	// Available is true when Properties holds the head's definitions.
	Available bool
	// Properties maps each custom property to its first definition, in the
	// order of gitlocal.Repo.CustomProperties.
	Properties map[string]string
	// Truncated says there were more definitions than MaxCustomProperties,
	// or more output than gitlocal.MaxCustomPropertyBytes (then Properties is
	// empty).
	Truncated bool
	// Code says why Properties is unavailable, when it is.
	Code string
}

// Stable reports whether the answer holds while the document stays the same,
// as FileResult.Stable does.
func (r CustomPropertiesResult) Stable() bool {
	return r.Available || r.Code == CodeTooLarge
}

// ReadCustomProperties reads the CSS custom property definitions of the
// style files at req.Head from the clone containing req.Dir, once the clone
// is matched to req.Repository. It never fetches. A head the clone cannot
// read is an unavailable result, not an error.
func ReadCustomProperties(ctx context.Context, req CustomPropertiesRequest) (CustomPropertiesResult, error) {
	unavailable := func(code string) (CustomPropertiesResult, error) {
		return CustomPropertiesResult{Code: code}, nil
	}
	if req.Head == "" {
		return unavailable(CodeNoHead)
	}
	repo, code, err := openFor(ctx, req.Dir, req.Repository)
	if err != nil || code != "" {
		return CustomPropertiesResult{Code: code}, err
	}
	defer func() { _ = repo.Close() }()
	head, err := repo.ResolveCommit(ctx, req.Head)
	switch {
	case err == nil:
	case errors.Is(err, gitlocal.ErrObjectNotFound):
		return unavailable(CodeCommitsMissing)
	case errors.Is(err, gitlocal.ErrAmbiguous):
		return unavailable(CodeAmbiguousCommit)
	case errors.Is(err, gitlocal.ErrInvalidInput):
		return unavailable(CodeNoHead)
	default:
		return CustomPropertiesResult{}, fmt.Errorf("resolving commit %s: %w", req.Head, err)
	}
	found, err := repo.CustomProperties(ctx, head)
	switch {
	case err == nil:
	case errors.Is(err, bundle.ErrOutputTooLarge):
		return CustomPropertiesResult{Code: CodeTooLarge, Truncated: true}, nil
	case errors.Is(err, gitlocal.ErrPartialClone):
		return unavailable(CodePartialClone)
	default:
		return CustomPropertiesResult{}, fmt.Errorf("reading custom properties: %w", err)
	}
	result := CustomPropertiesResult{Available: true, Properties: make(map[string]string, min(len(found), MaxCustomProperties))}
	for _, property := range found {
		if _, seen := result.Properties[property.Name]; seen {
			continue
		}
		if len(result.Properties) == MaxCustomProperties {
			result.Truncated = true
			break
		}
		result.Properties[property.Name] = property.Value
	}
	return result, nil
}
