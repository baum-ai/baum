package viewserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/baum-ai/baum/internal/locallink"
)

// maxIntelQueryBytes bounds the body of POST /api/intel/query.
const maxIntelQueryBytes = 8 << 10

// The reasons code intelligence is unavailable for every request.
const (
	intelSampleReason = "The sample review has no code intelligence"
	intelUnsetReason  = "Code intelligence is not available here"
)

// IntelQuery is the body of POST /api/intel/query: the kind of question, and
// the position in a file at the document's head it is about. Line is 1-based;
// Character counts UTF-16 code units from the start of the line.
type IntelQuery struct {
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Character int    `json:"character"`
}

// intelKinds are the kinds a query may ask.
var intelKinds = []string{"definition", "typeDefinition", "implementation", "references", "hover"}

// Errors an IntelQueryFunc returns for a request that is wrong.
var (
	// ErrIntelBadInput is a query the code intelligence cannot read: 400.
	ErrIntelBadInput = errors.New("bad code intelligence query")
	// ErrIntelNoFile is a path the head does not have as a text file, or an
	// external path no answer named: 404.
	ErrIntelNoFile = errors.New("no such file")
)

// IntelStatusFunc reports the code intelligence of the document's head for
// the languages of paths, its changed files, and starts preparing it. Its
// answer is served as JSON.
type IntelStatusFunc func(ctx context.Context, review Review, paths []string) (any, error)

// IntelQueryFunc answers a query about the document's head. Its answer is
// served as JSON.
type IntelQueryFunc func(ctx context.Context, review Review, query IntelQuery) (any, error)

// IntelExternalFunc reads a file outside the repository that an answer named
// (ErrIntelNoFile for any other path).
type IntelExternalFunc func(ctx context.Context, path string) (locallink.FileResult, error)

// handleIntelStatus serves GET /api/intel/status: the state of code
// intelligence for each language among the document's changed files (the
// paths of its hunks), as Options.IntelStatus answers it, which also warms
// them up. Without it, and for the sample, the answer is
//
//	{"head":"...","languages":[],"unavailable":"<reason>"}
func (s *Server) handleIntelStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	review := s.review
	paths := make([]string, 0, len(s.paths))
	for p := range s.paths {
		paths = append(paths, p)
	}
	s.mu.RUnlock()
	slices.Sort(paths)
	if reason := s.intelUnavailable(s.opts.IntelStatus == nil); reason != "" {
		s.writeIntel(w, r, struct {
			Head        string   `json:"head"`
			Languages   []string `json:"languages"`
			Unavailable string   `json:"unavailable"`
		}{review.Head, []string{}, reason}, nil)
		return
	}
	answer, err := s.opts.IntelStatus(r.Context(), review, paths)
	s.writeIntel(w, r, answer, err)
}

// handleIntelQuery serves POST /api/intel/query with an IntelQuery body:
// {"locations":[...],"truncated":false} for the location kinds,
// {"hover":{...}|null} for hover, or {"unavailable":"<reason>"} when the file's
// language has no server here or the head cannot be checked out. A body that
// is not a query is 400; a path the head does not have as a text file 404.
func (s *Server) handleIntelQuery(w http.ResponseWriter, r *http.Request) {
	var query IntelQuery
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxIntelQueryBytes))
	if err := decoder.Decode(&query); err != nil || !slices.Contains(intelKinds, query.Kind) ||
		!intelPath(query.Path) || query.Line < 1 || query.Character < 0 {
		http.Error(w, "kind, path, a line from 1 and a character from 0 required", http.StatusBadRequest)
		return
	}
	if reason := s.intelUnavailable(s.opts.IntelQuery == nil); reason != "" {
		s.writeIntel(w, r, struct {
			Unavailable string `json:"unavailable"`
		}{reason}, nil)
		return
	}
	answer, err := s.opts.IntelQuery(r.Context(), s.currentReview(), query)
	s.writeIntel(w, r, answer, err)
}

// handleIntelFile serves GET /api/intel/file?path=<repository path>: any file
// at the document's head, not only one the document cites, in the shape and
// with the bounds of GET /api/file, read with Options.File. Requests for a
// file share a read while it runs; no answer is kept after it.
func (s *Server) handleIntelFile(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if !intelPath(p) {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	cache, review := s.intelReads, s.review
	s.mu.RUnlock()
	job, err := s.shared(r.Context(), cache, p, func() (*patchJob, bool, error) {
		// Unlike /api/file's cited paths, any file may be read here, so no
		// answer is kept: a page reading many files must not fill memory.
		job, _, err := s.computeFile(review, p)
		return job, false, err
	})
	if !s.answerFailure(w, r, err, "a file") {
		return
	}
	writeAnswer(w, r, job.body)
}

// handleIntelExternal serves GET /api/intel/external?path=<absolute path>: a
// file outside the repository that a code intelligence answer named, in the
// shape of GET /api/file, read with Options.IntelExternal. Any other path,
// and every path for the sample or without it, is 404.
func (s *Server) handleIntelExternal(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if p == "" || len(p) > maxPatchPathBytes || s.intelUnavailable(s.opts.IntelExternal == nil) != "" {
		http.NotFound(w, r)
		return
	}
	var result locallink.FileResult
	err := s.withSlot(func(ctx context.Context) error {
		var err error
		result, err = s.opts.IntelExternal(ctx, p)
		return err
	})
	if errors.Is(err, ErrIntelNoFile) {
		http.NotFound(w, r)
		return
	}
	if !s.answerFailure(w, r, err, "an external file") {
		return
	}
	body, err := encodeFile(p, result)
	if !s.answerFailure(w, r, err, "an external file") {
		return
	}
	writeAnswer(w, r, body)
}

func (s *Server) intelUnavailable(unset bool) string {
	switch {
	case s.opts.Sample:
		return intelSampleReason
	case unset:
		return intelUnsetReason
	}
	return ""
}

func (s *Server) writeIntel(w http.ResponseWriter, r *http.Request, answer any, err error) {
	switch {
	case errors.Is(err, ErrIntelBadInput):
		http.Error(w, "bad query", http.StatusBadRequest)
		return
	case errors.Is(err, ErrIntelNoFile):
		http.NotFound(w, r)
		return
	}
	if !s.answerFailure(w, r, err, "code intelligence") {
		return
	}
	body, err := json.Marshal(answer)
	if !s.answerFailure(w, r, err, "code intelligence") {
		return
	}
	writeAnswer(w, r, append(body, '\n'))
}

// intelPath accepts a clean, relative, slash-separated repository path.
func intelPath(p string) bool {
	if p == "" || len(p) > maxPatchPathBytes || strings.ContainsAny(p, "\x00\\") || path.IsAbs(p) || path.Clean(p) != p {
		return false
	}
	return p != "." && p != ".." && !strings.HasPrefix(p, "../")
}
