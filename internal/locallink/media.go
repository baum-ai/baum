package locallink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/gitlocal"
)

// MaxMediaBytes is the largest image or video ReadMedia returns. GitHub
// refuses a larger file in a repository.
const MaxMediaBytes = 100 << 20

// CodeNotMedia is a file that is not an image or a video a browser shows.
const CodeNotMedia = "not_media"

// The sides of a change GET /api/media?side= names.
const (
	MediaBefore = "before"
	MediaAfter  = "after"
)

// MediaResult is the outcome of ReadMedia.
type MediaResult struct {
	// ContentType is the file's type as its bytes say, "" when Code says why
	// there is no file to show.
	ContentType string
	Content     []byte
	// OID is the blob's id, which names these bytes for good.
	OID  string
	Code string
}

// ReadMedia reads an image or a video at req.Head as ReadFile reads a text
// file: from the clone matched to req.Repository, never fetching, and with
// what this machine cannot answer as a Code. The type comes from the bytes,
// so a file is served as what it is and never as a page; only an SVG, which
// is text, also needs its name.
func ReadMedia(ctx context.Context, req FileRequest) (MediaResult, error) {
	blob, code, err := readBlob(ctx, req, gitlocal.Options{MaxBlobBytes: MaxMediaBytes})
	if err != nil || code != "" {
		return MediaResult{Code: code}, err
	}
	contentType := mediaType(req.Path, blob.Content)
	if contentType == "" {
		return MediaResult{Code: CodeNotMedia}, nil
	}
	return MediaResult{ContentType: contentType, Content: blob.Content, OID: blob.OID}, nil
}

// mediaType is the type of an image or a video, "" for anything else.
func mediaType(name string, content []byte) string {
	if strings.EqualFold(path.Ext(name), ".svg") {
		if utf8.Valid(content) && bytes.Contains(content, []byte("<svg")) {
			return "image/svg+xml"
		}
		return ""
	}
	// An MP4, a QuickTime movie, which the browser plays as an MP4 when it
	// has the codec, and an AVIF share a container, told apart by its brand.
	if len(content) >= 12 && string(content[4:8]) == "ftyp" {
		switch string(content[8:12]) {
		case "avif", "avis":
			return "image/avif"
		case "heic", "heix", "hevc", "hevx", "mif1", "msf1":
			return ""
		}
		return "video/mp4"
	}
	switch sniffed := http.DetectContentType(content); sniffed {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/x-icon", "video/webm":
		return sniffed
	}
	return ""
}

// ServeMedia answers a request with what ReadMedia found: the bytes, with
// the range requests video playback makes, or 404 when there are none to
// show. A picture opened on its own runs no script and loads nothing.
func ServeMedia(w http.ResponseWriter, r *http.Request, result MediaResult) {
	if result.ContentType == "" {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", result.ContentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; img-src data:; style-src 'unsafe-inline'; sandbox")
	h.Set("Cache-Control", "no-store")
	h.Set("ETag", `"`+result.OID+`"`)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(result.Content))
}

// readBlob reads one file at req.Head once the clone is matched to
// req.Repository, or the code that says why it cannot be read here.
func readBlob(ctx context.Context, req FileRequest, opts gitlocal.Options) (gitlocal.Blob, string, error) {
	none := func(code string) (gitlocal.Blob, string, error) { return gitlocal.Blob{}, code, nil }
	if req.Head == "" {
		return none(CodeNoHead)
	}
	repo, code, err := openWith(ctx, req.Dir, req.Repository, opts)
	if err != nil || code != "" {
		return gitlocal.Blob{}, code, err
	}
	defer func() { _ = repo.Close() }()
	head, err := repo.ResolveCommit(ctx, req.Head)
	switch {
	case err == nil:
	case errors.Is(err, gitlocal.ErrObjectNotFound):
		return none(CodeCommitsMissing)
	case errors.Is(err, gitlocal.ErrAmbiguous):
		return none(CodeAmbiguousCommit)
	case errors.Is(err, gitlocal.ErrInvalidInput):
		return none(CodeNoHead)
	default:
		return gitlocal.Blob{}, "", fmt.Errorf("resolving commit %s: %w", req.Head, err)
	}
	blob, err := repo.ReadBlob(ctx, head, req.Path)
	switch {
	case err == nil:
		return blob, "", nil
	case errors.Is(err, gitlocal.ErrObjectNotFound), errors.Is(err, gitlocal.ErrInvalidInput):
		return none(CodeNotAFile)
	case errors.Is(err, bundle.ErrOutputTooLarge):
		return none(CodeTooLarge)
	case errors.Is(err, gitlocal.ErrPartialClone):
		return none(CodePartialClone)
	}
	return gitlocal.Blob{}, "", fmt.Errorf("reading %s: %w", req.Path, err)
}
