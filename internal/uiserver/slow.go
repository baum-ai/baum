package uiserver

import (
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

const slowRequestThreshold = 2 * time.Second

type requestTimingKey struct{}

type requestTiming struct {
	waiting atomic.Int64
	wait    atomic.Int64
}

// Log once while a request is stuck, then pair it with the final duration.
// The event stream is served outside this mux. Never log the request URL,
// path values, headers or body.
func logSlowRequests(mux *http.ServeMux, log *slog.Logger) http.Handler {
	var sequence atomic.Uint64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A nested mux can overwrite r.Pattern. Capture the local API route
		// before dispatch so the timer never reads the live request.
		_, route := mux.Handler(r)
		id := sequence.Add(1)
		timing := new(requestTiming)
		ctx := context.WithValue(r.Context(), requestTimingKey{}, timing)
		start := time.Now()
		report := func(message string, elapsed time.Duration) {
			log.Warn(message, "request", id, "route", route, "duration", elapsed,
				"waiting_for_slot", timing.waiting.Load() > 0,
				"slot_wait", time.Duration(timing.wait.Load()), "canceled", ctx.Err() != nil)
		}
		logged := make(chan struct{})
		timer := time.AfterFunc(slowRequestThreshold, func() {
			defer close(logged)
			report("slow API request", time.Since(start))
		})
		defer func() {
			elapsed := time.Since(start)
			if !timer.Stop() {
				<-logged
			} else if elapsed < slowRequestThreshold {
				return
			}
			report("slow API request finished", elapsed)
		}()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}
