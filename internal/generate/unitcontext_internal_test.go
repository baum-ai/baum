package generate

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/baum-ai/baum/bundle"
)

// The unit context reaches the overview masked, and a context still being
// read gives none once the overview stops waiting.
func TestUnitContextIsMaskedAndNeverHoldsTheOverview(t *testing.T) {
	redactor, err := bundle.NewRedactor()
	if err != nil {
		t.Fatal(err)
	}
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	wait := unitContext(context.Background(), func(context.Context, *bundle.Bundle) string { return "Intent: rotate " + secret }, &bundle.Bundle{}, redactor)
	if got := wait(context.Background()); !strings.HasPrefix(got, "Intent: rotate") || strings.Contains(got, secret) {
		t.Fatalf("%q", got)
	}
	if got := wait(context.Background()); !strings.HasPrefix(got, "Intent: rotate") {
		t.Fatalf("a second read: %q", got)
	}

	release := make(chan struct{})
	defer close(release)
	slow := unitContext(context.Background(), func(context.Context, *bundle.Bundle) string { <-release; return "late" }, &bundle.Bundle{}, redactor)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if got := slow(ctx); got != "" {
		t.Fatalf("%q", got)
	}
}
