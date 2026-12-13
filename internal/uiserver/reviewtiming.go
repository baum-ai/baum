package uiserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
)

// Only accept numeric offsets and a fixed outcome. Resource URLs contain the
// private app namespace, clone and pull request and must stay in the browser.
type fetchTiming struct {
	Pending uint32 `json:"pending"`
	Fetch   uint32 `json:"fetch"`
	Send    uint32 `json:"send"`
	First   uint32 `json:"first"`
	End     uint32 `json:"end"`
}

type reviewAttempt struct {
	Number   uint32       `json:"number"`
	Document *fetchTiming `json:"document"`
	Tiles    *fetchTiming `json:"tiles"`
	Ready    *uint32      `json:"ready"`
	Canceled *uint32      `json:"canceled"`
	Reason   string       `json:"reason"`
}

func (r reviewAttempt) valid() bool {
	switch r.Reason {
	case "", "index", "retry", "left", "replaced":
		return true
	}
	return false
}

func (r reviewAttempt) fields() []any {
	fields := []any{"number", r.Number}
	add := func(name string, f *fetchTiming) {
		if f != nil {
			fields = append(fields, name+"_fetch_ms", f.Fetch, name+"_send_ms", f.Send,
				name+"_first_ms", f.First, name+"_end_ms", f.End, name+"_pending", f.Pending)
		}
	}
	add("document", r.Document)
	add("tiles", r.Tiles)
	if r.Ready != nil {
		fields = append(fields, "ready_ms", *r.Ready)
	}

	if r.Canceled != nil {
		fields = append(fields, "canceled_ms", *r.Canceled, "reason", r.Reason)
	}
	return fields
}

func (a LocalAPI) reviewTiming(w http.ResponseWriter, r *http.Request) {
	var report struct {
		Load     uint32 `json:"load"`
		Outcome  string `json:"outcome"`
		Elapsed  uint32 `json:"elapsed"`
		Attempts uint32 `json:"attempts"`
		Aborts   uint32 `json:"aborts"`
		reviewAttempt
		Previous    []reviewAttempt `json:"previous"`
		Pending     uint32          `json:"pending"`
		PeakPending uint32          `json:"peakPending"`
		MaxDelay    uint32          `json:"maxDelay"`
		DelayedAt   uint32          `json:"delayedAt"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	d.DisallowUnknownFields()
	if d.Decode(&report) != nil || d.Decode(new(any)) != io.EOF || report.Elapsed < 2000 || len(report.Previous) > 15 || !report.valid() {
		http.Error(w, "invalid review timing", http.StatusBadRequest)
		return
	}
	switch report.Outcome {
	case "pending", "committed", "failed", "left":
	default:
		http.Error(w, "invalid outcome", http.StatusBadRequest)
		return
	}
	fields := []any{"load", report.Load, "outcome", report.Outcome, "elapsed_ms", report.Elapsed,
		"attempts", report.Attempts, "aborts", report.Aborts}
	fields = append(fields, "pending", report.Pending, "peak_pending", report.PeakPending, "max_delay_ms", report.MaxDelay, "delayed_at_ms", report.DelayedAt)
	fields = append(fields, report.fields()...)
	for _, previous := range report.Previous {
		if !previous.valid() {
			http.Error(w, "invalid review timing", http.StatusBadRequest)
			return
		}
		fields = append(fields, slog.Group("attempt_"+strconv.FormatUint(uint64(previous.Number), 10), previous.fields()...))
	}
	a.logger().Warn("slow review load", fields...)
	w.WriteHeader(http.StatusNoContent)
}
