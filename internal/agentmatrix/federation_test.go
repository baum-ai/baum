package agentmatrix

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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
	// Windows reports a synthesized mode, not the file's ACL.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("token file mode = %v, want 0600", mode)
		}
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

func TestOpenAIAccessTokenExchangesTheIdentityToken(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/github" {
			_, _ = w.Write([]byte(`{"value":"github.jwt.sig"}`))
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got["service_account_id"] == "refused" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"no mapping matched"}`))
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"access-token","token_type":"Bearer","expires_in":300}`))
	}))
	defer srv.Close()
	old := openaiTokenURL
	openaiTokenURL = srv.URL + "/oauth/token"
	t.Cleanup(func() { openaiTokenURL = old })
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_URL", srv.URL+"/github?api-version=2.0")
	t.Setenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN", "request-token")
	t.Setenv("OPENAI_IDENTITY_PROVIDER_ID", "idp_example")
	t.Setenv("OPENAI_SERVICE_ACCOUNT_ID", "svc_example")

	token, err := openaiAccessToken("https://api.openai.com/v1")
	if err != nil || token != "access-token" {
		t.Fatalf("token = %q, err = %v", token, err)
	}
	want := map[string]string{
		"grant_type":           "urn:ietf:params:oauth:grant-type:token-exchange",
		"subject_token_type":   "urn:ietf:params:oauth:token-type:jwt",
		"subject_token":        "github.jwt.sig",
		"identity_provider_id": "idp_example",
		"service_account_id":   "svc_example",
	}
	if !maps.Equal(got, want) {
		t.Fatalf("exchange request = %v, want %v", got, want)
	}

	t.Setenv("OPENAI_SERVICE_ACCOUNT_ID", "refused")
	if _, err := openaiAccessToken("aud"); err == nil || !strings.Contains(err.Error(), "no mapping matched") {
		t.Fatalf("err = %v, want OpenAI's reason", err)
	}
	t.Setenv("OPENAI_SERVICE_ACCOUNT_ID", "")
	if _, err := openaiAccessToken("aud"); err == nil || !strings.Contains(err.Error(), "OPENAI_SERVICE_ACCOUNT_ID") {
		t.Fatalf("err = %v, want one naming OPENAI_SERVICE_ACCOUNT_ID", err)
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
