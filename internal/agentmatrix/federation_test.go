package agentmatrix

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestFederationFetchesAGitHubIdentityToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer request-token" {
			http.Error(w, "unauthorised", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("api-version") != "2.0" || r.URL.Query().Get("audience") != "https://api.example.test/v1" {
			http.Error(w, "bad query "+r.URL.RawQuery, http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"value":"header.payload.signature"}`))
	}))
	defer srv.Close()
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", srv.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "request-token")
	t.Setenv("EXAMPLE_RULE_ID", "rule_1")
	t.Setenv("EXAMPLE_UNSET", "")
	dir := t.TempDir()

	env, token, err := federation(dir, []string{"EXAMPLE_RULE_ID", "EXAMPLE_UNSET"}, "EXAMPLE_TOKEN_FILE", "https://api.example.test/v1")
	if err != nil {
		t.Fatal(err)
	}
	if token != "header.payload.signature" {
		t.Fatalf("token = %q", token)
	}
	file := filepath.Join(dir, ".identity-token")
	want := []string{"EXAMPLE_RULE_ID=rule_1", "EXAMPLE_TOKEN_FILE=" + file}
	if !slices.Equal(env, want) {
		t.Fatalf("env = %q, want %q", env, want)
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != token {
		t.Fatalf("token file = %q, %v", data, err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode = %v", info.Mode().Perm())
	}
}

func TestFederationOutsideGitHubActions(t *testing.T) {
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", "")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "")
	t.Setenv("EXAMPLE_TOKEN_FILE", "")
	if _, _, err := federation(t.TempDir(), nil, "EXAMPLE_TOKEN_FILE", "aud"); err == nil || !strings.Contains(err.Error(), "EXAMPLE_TOKEN_FILE") {
		t.Fatalf("err = %v, want one naming EXAMPLE_TOKEN_FILE", err)
	}
	t.Setenv("EXAMPLE_TOKEN_FILE", "/run/identity/token")
	env, token, err := federation(t.TempDir(), nil, "EXAMPLE_TOKEN_FILE", "aud")
	if err != nil || token != "" || !slices.Equal(env, []string{"EXAMPLE_TOKEN_FILE=/run/identity/token"}) {
		t.Fatalf("env = %q, token = %q, err = %v", env, token, err)
	}
}

func TestFederationReportsAGitHubRefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", srv.URL+"/token?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "request-token")
	if _, _, err := federation(t.TempDir(), nil, "EXAMPLE_TOKEN_FILE", "aud"); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want the 403", err)
	}
}
