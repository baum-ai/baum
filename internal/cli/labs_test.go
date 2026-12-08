package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestLabsCLI(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	run := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		e := Run(append([]string{"internal", "labs"}, args...), nil, &out, &errOut)
		return out.String(), e
	}
	show := func() string {
		t.Helper()
		out, e := run("show")
		if e != nil {
			t.Fatal(e)
		}
		return strings.TrimSpace(out)
	}
	if got := show(); got != `{"tile_reviews":false,"sync":false}` {
		t.Fatalf("defaults %s", got)
	}
	out, e := run("set", "sync", "on")
	if e != nil || !strings.Contains(out, "Restart") {
		t.Fatalf("set on: %q %v", out, e)
	}
	if got := show(); got != `{"tile_reviews":false,"sync":true}` {
		t.Fatalf("after on %s", got)
	}
	if _, e = run("set", "sync", "off"); e != nil {
		t.Fatal(e)
	}
	if got := show(); got != `{"tile_reviews":false,"sync":false}` {
		t.Fatalf("after off %s", got)
	}
	for _, bad := range [][]string{{"set", "sync", "maybe"}, {"set", "tile_reviews", "on"}, {"set", "sync"}} {
		if _, e = run(bad...); e == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
