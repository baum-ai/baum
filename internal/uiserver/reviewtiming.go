package uiserver

import (
	"encoding/json"
	"io"
	"net/http"
)

// Only accept numeric offsets and a fixed outcome. Resource URLs contain the
// private app namespace, clone and pull request and must stay in the browser.
type fetchTiming struct {
	Fetch uint32 `json:"fetch"`
	Send  uint32 `json:"send"`
	First uint32 `json:"first"`
	End   uint32 `json:"end"`
}

func (a LocalAPI) reviewTiming(w http.ResponseWriter, r *http.Request) {
	var report struct {
		Load     uint32       `json:"load"`
		Outcome  string       `json:"outcome"`
		Elapsed  uint32       `json:"elapsed"`
		Attempts uint32       `json:"attempts"`
		Aborts   uint32       `json:"aborts"`
		Document *fetchTiming `json:"document"`
		Tiles    *fetchTiming `json:"tiles"`
		Ready    *uint32      `json:"ready"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	d.DisallowUnknownFields()
	if d.Decode(&report) != nil || d.Decode(new(any)) != io.EOF || report.Elapsed < 2000 {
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
	add := func(name string, f *fetchTiming) {
		if f != nil {
			fields = append(fields, name+"_fetch_ms", f.Fetch, name+"_send_ms", f.Send,
				name+"_first_ms", f.First, name+"_end_ms", f.End)
		}
	}
	add("document", report.Document)
	add("tiles", report.Tiles)
	if report.Ready != nil {
		fields = append(fields, "ready_ms", *report.Ready)
	}
	a.logger().Warn("slow review load", fields...)
	w.WriteHeader(http.StatusNoContent)
}
