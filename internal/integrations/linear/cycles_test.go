package linear

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestCyclesReadsATeamsCycles(t *testing.T) {
	p := New(t.Context(), "public")
	if _, err := p.Cycles(t.Context(), "ENG", time.Now(), time.Now()); !errors.Is(err, ErrNotConnected) {
		t.Fatal(err)
	}
	credential, _ := json.Marshal(credential{Access: "a", Refresh: "r", Workspace: "w", Expires: time.Now().Add(time.Hour)})
	// A store found empty is not read again until the provider connects:
	// a new store stands for a fresh provider.
	p.store, p.absent = &memoryStore{value: credential}, false
	var asked string
	p.client = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		asked = string(body)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"cycles":{"nodes":[
{"id":"c2","number":8,"name":"","description":"","startsAt":"2026-11-16T00:00:00Z","endsAt":"2026-11-30T00:00:00Z","team":{"key":"ENG"}},
{"id":"c1","number":7,"name":"Sprint 7","description":"Ship it.","startsAt":"2026-11-02T00:00:00Z","endsAt":"2026-11-16T00:00:00Z","team":{"key":"ENG"}},
{"id":"bad","number":9,"startsAt":"2026-11-30T00:00:00Z","endsAt":"2026-11-30T00:00:00Z","team":{"key":"ENG"}}]}}}`))}, nil
	})}
	cycles, err := p.Cycles(t.Context(), "ENG", time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC))
	if err != nil || len(cycles) != 2 || cycles[0].ID != "c1" || cycles[0].Name != "Sprint 7" || cycles[1].Number != 8 || cycles[0].Team != "ENG" {
		t.Fatalf("%v %+v", err, cycles)
	}
	if !strings.Contains(asked, `"eq":"ENG"`) || !strings.Contains(asked, `"gt":"2026-10-30T00:00:00Z"`) || !strings.Contains(asked, `"lt":"2026-11-29T00:00:00Z"`) {
		t.Fatal(asked)
	}
	// A refused token asks for reconnecting.
	p.client = &http.Client{Transport: transport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 401, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	if _, err := p.Cycles(t.Context(), "ENG", time.Now(), time.Now()); !errors.Is(err, ErrNotConnected) || !p.reconnect {
		t.Fatal(err)
	}
}
