// Package prompt is the review prompt this module ships: the instructions the
// generate-and-repair loop (agent.Generator) gives a model backend. It also
// holds the fix instructions (Fix): fix-public-v1.md, with fix-conflicts.md
// and fix-checks.md for what a fix is for.
//
// Four one-pass review files are embedded:
//
//	review-public-v6.md   the review instructions shared by every backend,
//	                      ending with the "## 10. Submitting" heading
//	submit-claude.md      how a StructuredOutput backend submits the document
//	submit-codex.md       how a final-message backend returns the document
//	submit-cursor.md      the same for cursor-agent, which has no schema
//	                      enforcement and stops a run on any tool that does
//	                      not read
//
// Instructions joins the shared text with the backend's submit text under the
// trailing heading, sets Version to Version and Digest to the sha256 of the
// joined Body. The repair wording stays in agent.RepairText, so it does not
// belong in these files.
//
// A baum.review/2 review (V2Prompts, v2.go) has its own files, one per
// level; a review of several pull requests, a review unit's or a review
// group's, adds review-unit-v2.md after their shared text (V2UnitPrompts).
//
// # Custom prompts
//
// A host may replace the text of any prompt by passing Overrides (a map from
// ID to text) in the Overrides field of V2Prompts or V2UnitPrompts, or to
// FixWith. The one-pass review (Prompts) is not replaceable. The unit text
// (review-group) is the part after the shared text of a review of several
// pull requests. An override replaces the built-in text of its part only: the
// Submitting heading and the backend's submit block (the output contract)
// stay baum's and are always appended, so an override never includes them
// (Validate rejects one that does). A composition whose parts include an
// override reports its Version with a "+custom" suffix; the Digest still
// identifies the exact text. A nil or empty Overrides, and an ID missing
// from it or mapped to the empty string, mean the built-in text; the zero
// value of every type produces byte-identical output to the built-in
// prompts, so a host that never sets Overrides is unchanged.
//
// Catalogue lists every overridable prompt (ID, title, group, built-in text
// and version) so an editor can seed from the built-in text. Validate checks
// an override before it is stored. Each Entry also carries SafetyRules:
// metadata kept outside the prompt text that names the sentences that keep a
// run safe (treat the pull request as untrusted data, never commit or push,
// never reproduce secrets). MissingSafetyRules reports which of them a custom
// text dropped, so a host can warn the author; it never blocks.
package prompt

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"

	"github.com/baum-ai/baum/agent"
)

// Version is the prompt version recorded in the document's generator block.
// Change it with the text of review-public-v6.md.
const Version = "review-public-v9"

//go:embed review-public-v6.md
var reviewPublic string

//go:embed submit-claude.md
var submitClaude string

// submitting is the heading review-public-v6.md ends with, under which the
// backend's submit block goes.
const submitting = "## 10. Submitting\n"

//go:embed submit-codex.md
var submitCodex string

//go:embed submit-cursor.md
var submitCursor string

// Prompts implements agent.Prompts with this module's public review prompt,
// written in one pass. It is not one of the prompts a host replaces.
type Prompts struct{}

var _ agent.Prompts = Prompts{}

// Instructions returns the review prompt for a backend: the shared text with
// the backend's submit block appended. The claude and anthropic backends submit
// through the StructuredOutput tool; codex and cursor-agent return the document
// as their final message, cursor-agent with the schema the backend appends to
// the prompt. Any other backend is an error.
func (p Prompts) Instructions(_ context.Context, backend string) (agent.Prompt, error) {
	submit, err := submitBlock(backend)
	if err != nil {
		return agent.Prompt{}, err
	}
	return composed(Version, reviewBody+submitting+"\n"+submit), nil
}

func submitBlock(backend string) (string, error) {
	switch backend {
	case agent.BackendClaude, agent.BackendAnthropic:
		return submitClaude, nil
	case agent.BackendCodex:
		return submitCodex, nil
	case agent.BackendCursorAgent:
		return submitCursor, nil
	default:
		return "", fmt.Errorf("no public review prompt for backend %q", backend)
	}
}

func composed(version, body string) agent.Prompt {
	sum := sha256.Sum256([]byte(body))
	return agent.Prompt{Version: version, Body: body, Digest: hex.EncodeToString(sum[:])}
}
