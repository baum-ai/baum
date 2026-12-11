package agentmatrix

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/baum-ai/agentsessions/collector"
	"github.com/baum-ai/agentsessions/transcriptcheck"
	"github.com/baum-ai/agentsessions/vendors"
)

// The cheapest models of each provider, as decision capture picks them
// (decisionlog.DefaultDecisionModel); AGENT_MATRIX_CLAUDE_MODEL and
// AGENT_MATRIX_CODEX_MODEL override them. Claude Code's haiku alias follows
// the newest Haiku.
const (
	liveClaudeModel = "haiku"
	liveCodexModel  = "gpt-6-luna"
)

// The audiences a federated run asks GitHub Actions to put in its identity
// token: Anthropic's documented audience, and the one OpenAI's guide uses for
// a workload identity provider. AGENT_MATRIX_ANTHROPIC_AUDIENCE and
// AGENT_MATRIX_OPENAI_AUDIENCE replace them, to match the provider's setting.
const (
	anthropicAudience = "https://api.anthropic.com"
	openaiAudience    = "https://api.openai.com/v1"
)

// checkTranscript runs one real session of the release, the scripted prompt
// of transcriptcheck on the cheapest model, and reads the transcript it
// leaves with baum's own readers: it fails when the transcript does not map,
// has a record of a type the reader does not know, or lacks a field the
// desktop app shows. It is the only check that calls a model, so it runs
// only in a live run (run.sh --live, which sets BAUM_MATRIX_LIVE), and is
// skipped without the agent's credential.
func (m *matrix) checkTranscript() {
	if os.Getenv("BAUM_MATRIX_LIVE") == "" {
		m.t.Skip("calls a model: run.sh --live runs it")
	}
	h := m.newHome()
	// newHome points Claude Code at an address that refuses connections, so
	// that no other check reaches a model; this one has to.
	env := h.env[:0:0]
	for _, kv := range h.env {
		if !strings.HasPrefix(kv, "ANTHROPIC_BASE_URL=") {
			env = append(env, kv)
		}
	}
	h.env = env
	work := filepath.Join(h.dir, "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		m.t.Fatal(err)
	}

	var source vendors.Slug
	var store, secret string
	var find func(string, time.Time) ([]collector.Session, error)
	// failed records a command that failed, without the credential an agent
	// may quote in its error.
	failed := func(what string, err error, out string) {
		if secret != "" {
			out = strings.ReplaceAll(out, secret, "<credential>")
		}
		m.record("transcript", "fail", "%s: %v: %s", what, err, oneLine(out))
	}
	switch m.agent {
	case "claude-code":
		source, store, find = vendors.ClaudeCode, filepath.Join(h.dir, ".claude"), transcriptcheck.ClaudeSessions
		key, token := os.Getenv("ANTHROPIC_API_KEY"), os.Getenv("CLAUDE_CODE_OAUTH_TOKEN")
		switch {
		case os.Getenv("ANTHROPIC_FEDERATION_RULE_ID") != "":
			// Claude Code uses federation only when the organization is set too.
			if os.Getenv("ANTHROPIC_ORGANIZATION_ID") == "" {
				m.record("transcript", "fail", "ANTHROPIC_FEDERATION_RULE_ID is set without ANTHROPIC_ORGANIZATION_ID")
				return
			}
			env, jwt, err := federation(h.dir, []string{"ANTHROPIC_FEDERATION_RULE_ID", "ANTHROPIC_ORGANIZATION_ID",
				"ANTHROPIC_SERVICE_ACCOUNT_ID", "ANTHROPIC_WORKSPACE_ID"}, "ANTHROPIC_IDENTITY_TOKEN_FILE",
				cmp.Or(os.Getenv("AGENT_MATRIX_ANTHROPIC_AUDIENCE"), anthropicAudience))
			if err != nil {
				m.record("transcript", "fail", "workload identity federation: %v", err)
				return
			}
			secret, h.env = jwt, append(h.env, env...)
			m.t.Log("authenticating with workload identity federation")
		case key != "":
			secret, h.env = key, append(h.env, "ANTHROPIC_API_KEY="+key)
		case token != "":
			secret, h.env = token, append(h.env, "CLAUDE_CODE_OAUTH_TOKEN="+token)
		default:
			m.record("transcript", "skip", "set ANTHROPIC_FEDERATION_RULE_ID, ANTHROPIC_API_KEY or CLAUDE_CODE_OAUTH_TOKEN to run a session")
			return
		}
		model := cmp.Or(os.Getenv("AGENT_MATRIX_CLAUDE_MODEL"), liveClaudeModel)
		out, _, err := h.run(work, 5*time.Minute, "", m.bin, "-p", transcriptcheck.Prompt,
			"--model", model, "--allowedTools", "Bash(echo:*)", "--max-turns", "4")
		if err != nil {
			failed("the scripted session did not finish", err, out)
			return
		}
	default:
		source, store, find = vendors.Codex, filepath.Join(h.dir, ".codex"), transcriptcheck.CodexSessions
		key := cmp.Or(os.Getenv("OPENAI_API_KEY"), os.Getenv("CODEX_API_KEY"))
		switch {
		case os.Getenv("OPENAI_FEDERATION_RULE_ID") != "":
			// Codex reads federation from its environment and refuses
			// `codex login` while it does, so there is no login step.
			env, jwt, err := federation(h.dir, []string{"OPENAI_FEDERATION_RULE_ID"}, "OPENAI_IDENTITY_TOKEN_FILE",
				cmp.Or(os.Getenv("AGENT_MATRIX_OPENAI_AUDIENCE"), openaiAudience))
			if err != nil {
				m.record("transcript", "fail", "workload identity federation: %v", err)
				return
			}
			secret, h.env = jwt, append(h.env, env...)
			m.t.Log("authenticating with workload identity federation")
		case os.Getenv("OPENAI_IDENTITY_PROVIDER_ID") != "":
			// The API's own federation: the check exchanges the identity
			// token for a short-lived access token and Codex uses it in
			// place of an API key.
			token, err := openaiAccessToken(cmp.Or(os.Getenv("AGENT_MATRIX_OPENAI_AUDIENCE"), openaiAudience))
			if err != nil {
				m.record("transcript", "fail", "workload identity federation: %v", err)
				return
			}
			secret = token
			m.t.Log("authenticating with an access token from workload identity federation")
			if out, _, err := h.run(work, time.Minute, secret, m.bin, "login", "--with-api-key"); err != nil {
				failed("codex login --with-api-key", err, out)
				return
			}
		case key != "":
			secret = key
			if out, _, err := h.run(work, time.Minute, secret, m.bin, "login", "--with-api-key"); err != nil {
				failed("codex login --with-api-key", err, out)
				return
			}
		default:
			m.record("transcript", "skip", "set OPENAI_FEDERATION_RULE_ID, OPENAI_IDENTITY_PROVIDER_ID or OPENAI_API_KEY to run a session")
			return
		}
		model := cmp.Or(os.Getenv("AGENT_MATRIX_CODEX_MODEL"), liveCodexModel)
		// The run is a fixed echo in a throwaway home, so it needs no write
		// access: Codex writes its own session files outside the sandbox. The
		// sandbox needs user namespaces that containers and Ubuntu 24.04 often
		// refuse (the scheduled workflow allows them), so the echo may fail,
		// which the check accepts.
		out, _, err := h.run(work, 5*time.Minute, "", m.bin, "exec", "--skip-git-repo-check",
			"--sandbox", "read-only", "--model", model, transcriptcheck.Prompt)
		if err != nil {
			failed("the scripted session did not finish", err, out)
			return
		}
	}

	list, err := find(store, time.Time{})
	if err != nil {
		m.record("transcript", "fail", "listing the session: %v", err)
		return
	}
	if len(list) != 1 {
		m.record("transcript", "fail", "the scripted session left %d transcripts, want 1", len(list))
		return
	}
	result := transcriptcheck.Check(source, list, transcriptcheck.Options{Scripted: true, ToolMayBeRefused: m.agent != "claude-code"})
	var report bytes.Buffer
	_ = transcriptcheck.Write(&report, []transcriptcheck.Result{result})
	m.t.Log("\n" + report.String())
	var version string
	for v := range result.Versions {
		version = v
	}
	if result.Failed() {
		problems := make([]string, len(result.Problems))
		for i, p := range result.Problems {
			problems[i] = p.Text
		}
		m.record("transcript", "fail", "transcript written by %s: %s", version, strings.Join(problems, "; "))
		return
	}
	m.record("transcript", "pass", "transcript written by %s read and mapped with every required field; %d top-level fields skipped",
		version, len(result.UnreadFields))
}

// federation returns the environment an agent needs to authenticate with
// workload identity federation: the variables in vars that are set, and
// tokenFileVar naming a file that holds an identity token. In a GitHub Actions
// job with the id-token: write permission, it asks GitHub for a token for
// audience and writes it into dir. GitHub's tokens expire about five minutes
// after they are issued, so the token is fetched just before the session
// rather than in an earlier workflow step, and each agent process gets a new
// one. Elsewhere tokenFileVar must already name a token file. It also returns
// the token, so that failures can hide it.
func federation(dir string, vars []string, tokenFileVar, audience string) (env []string, token string, err error) {
	for _, k := range vars {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	token, err = githubIdentityToken(audience)
	if err != nil {
		return nil, "", err
	}
	if token == "" {
		file := os.Getenv(tokenFileVar)
		if file == "" {
			return nil, "", fmt.Errorf("no identity token: run in a GitHub Actions job with the id-token: write permission, or set %s", tokenFileVar)
		}
		return append(env, tokenFileVar+"="+file), "", nil
	}
	file := filepath.Join(dir, ".identity-token")
	if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
		return nil, "", err
	}
	return append(env, tokenFileVar+"="+file), token, nil
}

// openaiTokenURL is where OpenAI exchanges an identity token for an API
// access token; tests replace it.
var openaiTokenURL = "https://auth.openai.com/oauth/token"

// openaiAccessToken exchanges an identity token for a short-lived OpenAI API
// access token with the API's workload identity federation: the provider in
// OPENAI_IDENTITY_PROVIDER_ID and the service account in
// OPENAI_SERVICE_ACCOUNT_ID, whose mapping decides which tokens it accepts.
// The identity token comes from GitHub Actions, as in federation, or from
// the file OPENAI_IDENTITY_TOKEN_FILE names. The access token lives no longer
// than the identity token, so it is fetched just before the session.
func openaiAccessToken(audience string) (string, error) {
	if os.Getenv("OPENAI_SERVICE_ACCOUNT_ID") == "" {
		return "", errors.New("OPENAI_IDENTITY_PROVIDER_ID is set without OPENAI_SERVICE_ACCOUNT_ID")
	}
	subject, err := githubIdentityToken(audience)
	if err != nil {
		return "", err
	}
	if subject == "" {
		file := os.Getenv("OPENAI_IDENTITY_TOKEN_FILE")
		if file == "" {
			return "", errors.New("no identity token: run in a GitHub Actions job with the id-token: write permission, or set OPENAI_IDENTITY_TOKEN_FILE")
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		subject = strings.TrimSpace(string(data))
	}
	request, err := json.Marshal(map[string]string{
		"grant_type":           "urn:ietf:params:oauth:grant-type:token-exchange",
		"subject_token_type":   "urn:ietf:params:oauth:token-type:jwt",
		"subject_token":        subject,
		"identity_provider_id": os.Getenv("OPENAI_IDENTITY_PROVIDER_ID"),
		"service_account_id":   os.Getenv("OPENAI_SERVICE_ACCOUNT_ID"),
	})
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, openaiTokenURL, bytes.NewReader(request))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("exchanging the identity token with OpenAI: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// Only the OAuth error fields are reported: they never hold a token.
	var body struct {
		AccessToken      string `json:"access_token"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	decodeErr := json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpenAI refused the identity token: %s %s %s", resp.Status, body.Error, body.ErrorDescription)
	}
	if decodeErr != nil {
		return "", fmt.Errorf("reading OpenAI's access token: %w", decodeErr)
	}
	if body.AccessToken == "" {
		return "", errors.New("OpenAI returned an empty access token")
	}
	return body.AccessToken, nil
}

// githubIdentityToken asks the GitHub Actions job this runs in for an OIDC
// identity token for audience. It returns "" outside such a job, or in one
// without the id-token: write permission.
func githubIdentityToken(audience string) (string, error) {
	endpoint, bearer := os.Getenv("ACTIONS_ID_TOKEN_REQUEST_URL"), os.Getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN")
	if endpoint == "" || bearer == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// The request URL already carries a query.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"&audience="+url.QueryEscape(audience), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("requesting a GitHub identity token: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("requesting a GitHub identity token: %s", resp.Status)
	}
	var body struct {
		Value string `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("reading the GitHub identity token: %w", err)
	}
	if body.Value == "" {
		return "", errors.New("GitHub returned an empty identity token")
	}
	return body.Value, nil
}
