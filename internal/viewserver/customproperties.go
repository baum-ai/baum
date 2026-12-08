package viewserver

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/baum-ai/baum/internal/locallink"
)

// CustomPropertiesFunc reads the CSS custom property definitions of the
// style files at the document's head (review.Head) from this machine, for
// GET /api/css-variables. It should stop when ctx ends.
type CustomPropertiesFunc func(ctx context.Context, review Review) (locallink.CustomPropertiesResult, error)

// handleCustomProperties serves GET /api/css-variables: the CSS custom
// properties the repository's style files define at the document's head,
// each name's first definition, as
//
//	{"variables":{"--brand":"#0a7f5a",...}|null,"truncated":false}
//
// The viewer resolves them to colours for the swatches beside `var(--name)`
// in code. A clone that cannot answer, a host without the reader and the
// built-in sample are 200 with "variables": null; the swatches then use the
// definitions the page itself shows. Failures are 500 and 503 as for
// GET /api/patch.
func (s *Server) handleCustomProperties(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	cache, review := s.customProperties, s.review
	s.mu.RUnlock()
	job, err := s.shared(r.Context(), cache, "", func() (*patchJob, bool, error) {
		return s.computeCustomProperties(review)
	})
	if !s.answerFailure(w, r, err, "the CSS variables") {
		return
	}
	writeAnswer(w, r, job.body)
}

func (s *Server) computeCustomProperties(review Review) (*patchJob, bool, error) {
	if s.opts.CustomProperties == nil || s.opts.Sample {
		body, err := encodeCustomProperties(locallink.CustomPropertiesResult{})
		return &patchJob{body: body}, false, err
	}
	var result locallink.CustomPropertiesResult
	err := s.withSlot(func(ctx context.Context) error {
		var err error
		result, err = s.opts.CustomProperties(ctx, review)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	body, err := encodeCustomProperties(result)
	return &patchJob{body: body}, result.Stable(), err
}

func encodeCustomProperties(result locallink.CustomPropertiesResult) ([]byte, error) {
	answer := struct {
		Variables map[string]string `json:"variables"`
		Truncated bool              `json:"truncated"`
	}{Truncated: result.Truncated}
	if result.Available {
		answer.Variables = result.Properties
		if answer.Variables == nil {
			answer.Variables = map[string]string{}
		}
	}
	body, err := json.Marshal(answer)
	if err != nil {
		return nil, err
	}
	return append(body, '\n'), nil
}
