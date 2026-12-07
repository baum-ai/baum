package reviewv2

import "testing"

func TestRepositoryLink(t *testing.T) {
	for url, want := range map[string]bool{
		"https://github.com/acme/jobs":                             true,
		"https://github.com/acme/jobs/settings/secrets/actions":    true,
		"https://github.com/acme/jobs/actions/workflows/a.yml#run": true,
		"https://github.com/acme/jobs?tab=readme":                  true,
		"https://github.com/Acme/Jobs/settings":                    true,
		"https://github.com/acme/jobsx":                            false,
		"https://github.com/acme/jobs.evil.example/x":              false,
		"http://github.com/acme/jobs":                              false,
		"https://github.com/acme/jobs/<script>":                    false,
		"https://github.com.evil.example/acme/jobs":                false,
	} {
		if got := RepositoryLink(url, "acme/jobs"); got != want {
			t.Errorf("%s: %v, want %v", url, got, want)
		}
	}
	if RepositoryLink("https://github.com/", "") {
		t.Error("a link was kept without a repository")
	}
}
