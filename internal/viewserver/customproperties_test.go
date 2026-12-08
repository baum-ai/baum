package viewserver

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/baum-ai/baum/internal/locallink"
)

func TestCustomPropertiesAreReadAtTheHeadOnce(t *testing.T) {
	var calls atomic.Int32
	_, base := start(t, Options{Document: []byte(fileDocument(headA)), CustomProperties: func(_ context.Context, review Review) (locallink.CustomPropertiesResult, error) {
		calls.Add(1)
		if review.Head != headA {
			t.Errorf("read at %q, want the document's head", review.Head)
		}
		return locallink.CustomPropertiesResult{Available: true, Properties: map[string]string{"--brand": "#0a7f5a"}}, nil
	}})
	for range 2 {
		resp, body := get(t, base+"/api/css-variables")
		if resp.StatusCode != http.StatusOK || body != `{"variables":{"--brand":"#0a7f5a"},"truncated":false}`+"\n" {
			t.Fatalf("status %d, body %s", resp.StatusCode, body)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("calls = %d, want 1: an available answer is kept", n)
	}
}

func TestCustomPropertiesWithoutAReaderAreNull(t *testing.T) {
	_, base := start(t, Options{Document: []byte(fileDocument(headA))})
	resp, body := get(t, base+"/api/css-variables")
	if resp.StatusCode != http.StatusOK || body != `{"variables":null,"truncated":false}`+"\n" {
		t.Fatalf("status %d, body %s", resp.StatusCode, body)
	}
}
