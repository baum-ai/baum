package linear

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/internal/credentialstore"
)

type memoryStore struct {
	value json.RawMessage
	fail  bool
}

func (s *memoryStore) Load(context.Context) (json.RawMessage, error) {
	if s.value == nil {
		return nil, credentialstore.ErrNotConnected
	}
	return s.value, nil
}
func (s *memoryStore) Save(_ context.Context, v json.RawMessage) error {
	if s.fail {
		return credentialstore.ErrStore
	}
	s.value = v
	return nil
}
func (s *memoryStore) Delete(context.Context) error { s.value = nil; return nil }

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestClientIDPrecedence(t *testing.T) {
	original := releaseClientID
	t.Cleanup(func() { releaseClientID = original })
	for _, tc := range []struct{ runtime, release, want string }{
		{"", "", defaultClientID},
		{"", "packaged", "packaged"},
		{"local", "packaged", "local"},
	} {
		releaseClientID = tc.release
		if got := New(t.Context(), tc.runtime).clientID; got != tc.want {
			t.Errorf("runtime %q, release %q: got %q, want %q", tc.runtime, tc.release, got, tc.want)
		}
	}
}

func TestConnectLookupRefreshDisconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := New(ctx, "public")
	p.store = &memoryStore{}
	auth, err := p.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(auth)
	params := u.Query()
	if params.Get("scope") != "read" || params.Get("code_challenge_method") != "S256" {
		t.Fatal("invalid authorization request")
	}
	reads := 0
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		var body string
		if r.URL.Path == "/oauth/token" {
			_ = r.ParseForm()
			if r.Form.Get("grant_type") == "authorization_code" {
				digest := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
				if base64.RawURLEncoding.EncodeToString(digest[:]) != params.Get("code_challenge") {
					t.Error("wrong verifier")
				}
			} else if r.Form.Get("refresh_token") != "refresh" {
				t.Error("wrong refresh token")
			}
			body = `{"access_token":"access","refresh_token":"refresh","expires_in":86400}`
		} else {
			var req struct{ Query string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			if r.Header.Get("Authorization") != "Bearer access" {
				t.Error("missing bearer")
			}
			if strings.Contains(req.Query, "viewer") {
				body = `{"data":{"viewer":{"name":"Sam","organization":{"urlKey":"acme","name":"Acme"}}}}`
			} else {
				reads++
				body = `{"data":{"issue":{"identifier":"A-1","title":"Example","url":"https://linear.app/acme/issue/a-1","state":{"name":"Done"}}}}`
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, s := range []string{"wrong", params.Get("state")} {
		resp, err := http.Get(callback + "?code=code&state=" + s)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if (resp.StatusCode == 200) != (s != "wrong") {
			t.Fatal(resp.StatusCode)
		}
	}
	if st := p.Status(ctx); st.State != "connected" || st.Account != "Sam · Acme" {
		t.Fatal(st)
	}
	p.credential.Expires = time.Now()
	store := p.store.(*memoryStore)
	store.fail = true
	if _, err := p.token(ctx); err == nil || p.rotated == nil {
		t.Fatal("lost rotation during keyring outage")
	}
	store.fail = false
	if _, err := p.token(ctx); err != nil || p.rotated != nil {
		t.Fatal("did not persist retained rotation", err)
	}

	description := "https://linear.app/other/issue/B-1 https://linear.app/acme/issue/a-1/example https://linear.app/acme/issue/A-1"
	for range 2 {
		if issues := p.Issues(ctx, description); len(issues) != 1 || issues[0].State != "Done" {
			t.Fatal(issues)
		}
	}
	if reads != 1 {
		t.Fatal("issue fetch count", reads)
	}
	// Disconnecting forgets what was read with the connection and tells the
	// daemon, so the Linear units go.
	forgot := 0
	p.Forget = func(context.Context) error { forgot++; return nil }
	disconnected := make(chan struct{})
	p.Disconnected = func() { close(disconnected) }
	if err := p.Disconnect(ctx); err != nil || len(p.Issues(ctx, description)) != 0 || forgot != 1 {
		t.Fatal("disconnect", err, forgot)
	}
	select {
	case <-disconnected:
	case <-time.After(5 * time.Second):
		t.Fatal("Disconnected was not called")
	}
}

// A refresh token another process rotated is read again from the store
// instead of asking the person to reconnect.
func TestTokenReadsACredentialAnotherProcessRotated(t *testing.T) {
	p := connected(t)
	store := p.store.(*memoryStore)
	p.credential.Expires = time.Now()
	// Another process refreshed: the store holds its rotated credential.
	store.value, _ = json.Marshal(credential{Access: "fresh", Refresh: "rotated", Expires: time.Now().Add(time.Hour), Account: "Sam", Workspace: "acme"})
	p.client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_grant"}`))}, nil
	})
	p.remember("WID-1", cachedIssue{found: true})
	if token, err := p.token(t.Context()); err != nil || token != "fresh" || len(p.cache) != 1 {
		t.Fatal(token, err)
	}
	// A credential of another workspace forgets the issues read.
	p.credential.Expires = time.Now()
	store.value, _ = json.Marshal(credential{Access: "other", Refresh: "elsewhere", Expires: time.Now().Add(time.Hour), Account: "Sam", Workspace: "other"})
	if token, err := p.token(t.Context()); err != nil || token != "other" || len(p.cache) != 0 {
		t.Fatal(token, err, len(p.cache))
	}
	// With nothing newer stored, the refusal stands.
	p.credential.Expires = time.Now()
	store.value, _ = json.Marshal(*p.credential)
	if _, err := p.token(t.Context()); err != errReconnect || p.credential.Refresh != "elsewhere" {
		t.Fatal(err)
	}
}

// A full cache drops its expired reads before it starts over.
func TestRememberDropsExpiredReadsFirst(t *testing.T) {
	p := New(t.Context(), "public")
	p.cache = map[string]cachedIssue{}
	for i := range maxCached {
		p.cache["OLD-"+strconv.Itoa(i)] = cachedIssue{at: time.Now().Add(-time.Hour)}
	}
	p.cache["NEW-1"] = cachedIssue{found: true, at: time.Now()}
	p.remember("NEW-2", cachedIssue{found: true})
	if len(p.cache) != 2 {
		t.Fatal(len(p.cache))
	}
}

// A credential store that cannot be read is not a missing connection.
func TestLookupIssuesWithALockedStoreIsUnavailable(t *testing.T) {
	p := New(t.Context(), "public")
	p.store = &lockedStore{}
	if _, err := p.LookupIssues(t.Context(), []string{"WID-1"}); !errors.Is(err, ErrUnavailable) || errors.Is(err, ErrNotConnected) {
		t.Fatal(err)
	}
	p.store = &memoryStore{}
	if _, err := p.LookupIssues(t.Context(), []string{"WID-1"}); !errors.Is(err, ErrNotConnected) {
		t.Fatal(err)
	}
}

type lockedStore struct{ memoryStore }

func (*lockedStore) Load(context.Context) (json.RawMessage, error) {
	return nil, credentialstore.ErrStore
}
