package uiserver

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestReviewTiming(t *testing.T) {
	var logs bytes.Buffer
	api := LocalAPI{Log: slog.New(slog.NewTextHandler(&logs, nil))}
	post := func(body string) int {
		w := httptest.NewRecorder()
		api.reviewTiming(w, httptest.NewRequest("POST", "/api/debug/review-load", strings.NewReader(body)))
		return w.Code
	}
	for _, bad := range []string{
		`{"outcome":"private","elapsed":2000}`,
		`{"outcome":"pending","elapsed":2000,"document":{"url":"private"}}`,
		`{"outcome":"pending","elapsed":2000} {}`,
		`{"outcome":"pending","elapsed":1999}`,
		strings.Repeat(" ", 1024) + `{"outcome":"pending","elapsed":2000}`,
	} {
		if post(bad) != http.StatusBadRequest || logs.Len() != 0 {
			t.Fatal("invalid timing accepted or logged")
		}
	}
	if post(`{"load":3,"outcome":"committed","elapsed":2100,"attempts":2,"aborts":1,"document":{"fetch":1000,"send":1200,"first":1300,"end":1400},"tiles":{"fetch":1500},"ready":1800}`) != http.StatusNoContent {
		t.Fatal("valid report rejected")
	}
	for _, want := range []string{"load=3 outcome=committed elapsed_ms=2100 attempts=2 aborts=1", "document_send_ms=1200", "tiles_fetch_ms=1500", "ready_ms=1800"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("missing %s in %s", want, &logs)
		}
	}
}
