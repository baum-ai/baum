package plugins

import "testing"

func TestVersionReadsEachShippedManifest(t *testing.T) {
	for _, agent := range []string{"claude-code", "codex", "opencode", "antigravity"} {
		if Version(agent) == "" {
			t.Errorf("no shipped version for %s", agent)
		}
	}
	if got := Version("other"); got != "" {
		t.Errorf("Version(other) = %q", got)
	}
}

func TestOpenCodeVersionReadsOnlyBaumsHeader(t *testing.T) {
	for file, want := range map[string]string{
		"// baum-opencode-plugin 1.4.2\nexport default {}\n": "1.4.2",
		"// someone else's plugin 1.4.2\n":                   "",
		"export default {}\n// baum-opencode-plugin 1.4.2\n": "",
		"": "",
	} {
		if got := OpenCodeVersion([]byte(file)); got != want {
			t.Errorf("OpenCodeVersion(%q) = %q, want %q", file, got, want)
		}
	}
}
