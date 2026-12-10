package replay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDaemonReadsForwardsGetsWithTheCredential(t *testing.T) {
	var got *http.Request
	daemonServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte(`{"sessions":[]}`))
	}))
	defer daemonServer.Close()
	reads := daemonReads{origin: daemonServer.URL, token: "secret", client: daemonServer.Client()}

	w := httptest.NewRecorder()
	reads.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sessions?clone=c1&pr=7", nil))

	if got == nil {
		t.Fatal("the daemon was not asked")
	}
	if got.URL.RequestURI() != "/api/sessions?clone=c1&pr=7" {
		t.Errorf("forwarded %s", got.URL.RequestURI())
	}
	if got.Header.Get("Authorization") != "Bearer secret" {
		t.Errorf("Authorization = %q", got.Header.Get("Authorization"))
	}
	if w.Code != http.StatusTeapot || w.Body.String() != `{"sessions":[]}` || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("answered %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
}

func TestDaemonReadsRefusesEveryOtherMethod(t *testing.T) {
	asked := false
	daemonServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	defer daemonServer.Close()
	reads := daemonReads{origin: daemonServer.URL, token: "secret", client: daemonServer.Client()}

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		w := httptest.NewRecorder()
		reads.ServeHTTP(w, httptest.NewRequest(method, "/api/settings", strings.NewReader("{}")))
		if w.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s answered %d", method, w.Code)
		}
	}
	if asked {
		t.Error("a write reached the daemon")
	}
}
