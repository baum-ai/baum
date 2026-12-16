package viewserver

import (
	"context"
	"net/http"

	"github.com/baum-ai/baum/internal/locallink"
)

// MediaFunc reads one image or video at commit from this machine, for GET
// /api/media, which only asks about a path the document cites. It must read
// the commit's tree, never the file system, and it should stop when ctx ends.
type MediaFunc func(ctx context.Context, review Review, commit, path string) (locallink.MediaResult, error)

// handleMedia serves GET /api/media?path=<repository-relative path>&side=
// before|after: the bytes of an image or a video the current document cites,
// read from the clone at the document's head (after, the default) or at the
// commit its patches start from (before), where a renamed file has its old
// path. The answer is the file itself, with range requests, for an <img> or a
// <video>. Whatever has none is 404: a path the document does not cite, a
// side the file is not on, another kind of file, a Git LFS pointer, a file
// over locallink.MaxMediaBytes, a clone that cannot answer and the built-in
// sample. Failures are 500 and 503 as for GET /api/patch. Nothing is kept
// between requests.
func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	path := query.Get("path")
	_, review, ok := s.fileTarget(path)
	commit := review.Head
	switch query.Get("side") {
	case "", locallink.MediaAfter:
	case locallink.MediaBefore:
		if commit = review.MergeBase; commit == "" {
			commit = review.Base
		}
	default:
		ok = false
	}
	if !ok || commit == "" || s.opts.Media == nil || s.opts.Sample {
		http.NotFound(w, r)
		return
	}
	var result locallink.MediaResult
	err := s.withSlot(func(ctx context.Context) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(r.Context(), cancel)()
		var err error
		result, err = s.opts.Media(ctx, review, commit, path)
		return err
	})
	if !s.answerFailure(w, r, err, "a file") {
		return
	}
	locallink.ServeMedia(w, r, result)
}
