package uiserver

import (
	"context"
	"testing"
)

func TestMaskAgentEnvHidesSecretsAndShowsSettings(t *testing.T) {
	for _, c := range []struct {
		name, value string
		masked      string
	}{
		{"ANTHROPIC_API_KEY", "sk-ant-api03-abcdefghijklmnop", "ends in mnop"},
		{"OPENAI_API_KEY", "short", "set"},
		{"GITHUB_TOKEN", "abc", "set"},
		{"CLAUDE_CODE_OAUTH_TOKEN", "abc", "set"},
		{"AWS_SECRET_ACCESS_KEY", "abc", "set"},
		{"DB_PASSWORD", "abc", "set"},
		{"GOOGLE_APPLICATION_CREDENTIALS", "abc", "set"},
		{"PROXY_AUTH", "abc", "set"},
		{"RELAY_SECRET", "ääääääääääääääääwxyz", "ends in wxyz"},
		{"GITHUB_TOKEN_RO", "abc", "set"},
		{"OPENAI_API_KEY_2", "abc", "set"},
		{"SECRET_KEY_BASE", "abc", "set"},
		{"CLIENT_SECRET_PROD", "abc", "set"},
		{"DBPASSWORD", "abc", "set"},
		{"OPENAI_APIKEY", "abc", "set"},
		{"DB_PASS", "abc", "set"},
		{"GH_PAT", "abc", "set"},
		{"GH_PAT_RO", "abc", "set"},
		{"SESSION_COOKIE", "abc", "set"},
		// A secret the value shows, whatever the name.
		{"GH_VALUE", "ghp_" + "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3z5A", "ends in 3z5A"},
		{"GH_FINE", "github_pat_" + "pNLXUQBEWt9iBIWhqsMcTQ_iT0f4QyUrymftnlmT2umhmf7J6BgIuQ3ynO4SNP6dVUK0CcwZUvP8pmGW9F", "ends in GW9F"},
		// A path is where a secret is: shown.
		{"PRIVATE_KEY_PATH", "/home/alice/.ssh/id_ed25519", ""},
		{"GOOGLE_CREDENTIALS_FILE", "/etc/gcp.json", ""},
		{"TOKEN_DIR", "/var/tokens", ""},
		{"PASSPORT_REGION", "eu", ""},
		{"PATH_PREFIX", "/x", ""},
		{"MAX_THINKING_TOKENS", "31999", ""},
		{"CLAUDE_CODE_MAX_OUTPUT_TOKENS", "64000", ""},
		{"SSH_AUTH_SOCK", "/run/user/1000/ssh-agent.sock", ""},
		{"GOPRIVATE", "github.com/acme/*", ""},
		{"KEYBOARD_LAYOUT", "us", ""},
		{"PATH", "/usr/local/bin:/usr/bin", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			shown, masked := maskAgentEnv(context.Background(), map[string]string{c.name: c.value}, nil)
			if masked[c.name] != c.masked {
				t.Fatalf("masked = %q, want %q", masked[c.name], c.masked)
			}
			want := c.value
			if c.masked != "" {
				want = ""
			}
			if shown[c.name] != want {
				t.Fatalf("shown = %q, want %q", shown[c.name], want)
			}
		})
	}
}
