package locallink

import (
	"context"
	"errors"
	"fmt"

	"github.com/baum-ai/baum/internal/gitlocal"
)

// HeadRequest names a pull request's head commit and the clone to find it
// in, as FileRequest does without a path.
type HeadRequest struct {
	Dir        string
	Repository string
	Head       string
}

// Head is the outcome of OpenHead.
type Head struct {
	// Repo is the open clone, set when OID is; the caller closes it.
	Repo *gitlocal.Repo
	// OID is the full id of the head commit.
	OID string
	// Code and Reason say why the head cannot be read, when it cannot.
	Code, Reason string
}

// OpenHead opens the clone containing req.Dir, once one of its remotes is
// req.Repository, and resolves req.Head there, as ReadFile does before it
// reads a file. It never fetches. A clone that cannot answer, or that lacks
// the head, is a Head with a Code and a Reason for people, not an error.
func OpenHead(ctx context.Context, req HeadRequest) (Head, error) {
	if req.Head == "" {
		return Head{Code: CodeNoHead, Reason: "the review does not name its head commit"}, nil
	}
	repo, code, err := openFor(ctx, req.Dir, req.Repository)
	if err != nil {
		return Head{}, err
	}
	switch code {
	case "":
	case CodeNotAClone:
		return Head{Code: code, Reason: "the review's clone is not a git clone with a working tree"}, nil
	case CodeRemoteMismatch:
		return Head{Code: code, Reason: "none of the clone's remotes is " + req.Repository}, nil
	default:
		return Head{Code: code, Reason: "the review does not name its repository"}, nil
	}
	oid, err := repo.ResolveCommit(ctx, req.Head)
	unavailable := func(code, reason string) (Head, error) {
		_ = repo.Close()
		return Head{Code: code, Reason: reason}, nil
	}
	switch {
	case err == nil:
		return Head{Repo: repo, OID: oid}, nil
	case errors.Is(err, gitlocal.ErrObjectNotFound):
		return unavailable(CodeCommitsMissing, "this clone does not have the pull request's head commit; fetch it with git")
	case errors.Is(err, gitlocal.ErrAmbiguous):
		return unavailable(CodeAmbiguousCommit, "the abbreviated commit id "+req.Head+" matches more than one commit in this clone")
	case errors.Is(err, gitlocal.ErrInvalidInput):
		return unavailable(CodeNoHead, "the review's head is not a commit id")
	}
	_ = repo.Close()
	return Head{}, fmt.Errorf("resolving commit %s: %w", req.Head, err)
}
