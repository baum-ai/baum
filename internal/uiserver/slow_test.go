package uiserver

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestSlowRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var logs bytes.Buffer
		mux := http.NewServeMux()
		slots := make(chan struct{}, 1)
		mux.HandleFunc("GET /api/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
			if acquire(r.Context(), slots) {
				defer func() { <-slots }()
				time.Sleep(time.Second)
				w.WriteHeader(http.StatusNoContent)
			}
		})
		handler := logSlowRequests(mux, slog.New(slog.NewTextHandler(&logs, nil)))
		request := func(ctx context.Context) {
			r := httptest.NewRequestWithContext(ctx, "GET", "/api/sessions/private-id?token=private-token", nil)
			r.Header.Set("Authorization", "Bearer private-header")
			handler.ServeHTTP(httptest.NewRecorder(), r)
		}
		request(t.Context())
		if logs.Len() != 0 {
			t.Fatalf("fast request logged: %s", &logs)
		}

		slots <- struct{}{}
		go request(t.Context())
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if strings.Count(logs.String(), "\n") != 1 || !strings.Contains(logs.String(), "waiting_for_slot=true") {
			t.Fatalf("expected one warning while blocked: %s", &logs)
		}
		<-slots
		time.Sleep(2 * time.Second)
		synctest.Wait()
		lines := strings.Split(strings.TrimSpace(logs.String()), "\n")
		if len(lines) != 2 || strings.Contains(logs.String(), "private") {
			t.Fatalf("unexpected logs: %s", &logs)
		}
		for _, line := range lines {
			if !strings.Contains(line, `request=2 route="GET /api/sessions/{id}"`) {
				t.Fatalf("missing request or route: %s", line)
			}
		}
		if !strings.Contains(lines[1], "duration=4s waiting_for_slot=false slot_wait=3s canceled=false") {
			t.Fatalf("incorrect completion timing: %s", lines[1])
		}

		logs.Reset()
		slots <- struct{}{}
		ctx, cancel := context.WithCancel(t.Context())
		go request(ctx)
		time.Sleep(3 * time.Second)
		cancel()
		synctest.Wait()
		if !strings.Contains(logs.String(), "slot_wait=3s canceled=true") {
			t.Fatalf("missing canceled wait: %s", &logs)
		}
	})
}
