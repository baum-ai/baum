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
// A staged review (agent.Generator.StagedReview, StagedPrompts) has five
// more, derived from review-public-v6.md:
//
//	review-shared-public-v1.md   what every stage shares: the stages and what
//	                             each writes, the ground rules, the inputs,
//	                             checking a change, anchors, writing and
//	                             calibration; with the bundle and the source
//	                             excerpts, the prefix of every stage's prompt
//	review-outline-public-v1.md  the overview and the sections' outline
//	review-details-public-v1.md  the sections' details
//	review-context-public-v1.md  the summary's codebase context
//	review-outline-units-public-v1.md
//	                             how the outline uses the review units the
//	                             pull request is in, added before its
//	                             Submitting heading only when there are any
//
// Each stage file but the last ends with a "## Submitting" heading, under which the
// backend's stage submit block goes (submit-stage-claude.md,
// submit-stage-codex.md, submit-stage-cursor.md, with {part} replaced by what
// the stage returns), and names its schema file (agent.TaskSchemaFile).
//
// A review of several pull requests, a review unit's or a review group's, is
// staged too (UnitPrompts): review-unit-public-v1.md, what changes when the
// review covers several pull requests, follows the shared text.
//
// # Custom prompts
//
// A host may replace the text of any prompt by passing Overrides (a map from
// ID to text) in the Overrides field of StagedPrompts, UnitPrompts or
// V2Prompts, or to FixWith. The one-pass review (Prompts) is not
// replaceable: a review of pull requests is staged. The unit text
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
	"strings"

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
// written in one pass. A review of one pull request is staged
// (StagedPrompts), so it is not one of the prompts a host replaces.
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

// StagedVersion is the prompt version of a staged review. Change it with the
// text of any review-*-public-v1.md file of the staged review.
const StagedVersion = "review-staged-public-v7"

//go:embed review-shared-public-v1.md
var stagedShared string

//go:embed review-outline-public-v1.md
var stagedOutline string

// stagedOutlineUnits is the outline's section on the review units the pull
// request is in, added before its Submitting heading only when there are
// any (agent.StagedPrompt.OutlineUnits). It is built in, like the submit
// block, so a custom outline keeps it.
//
//go:embed review-outline-units-public-v1.md
var stagedOutlineUnits string

//go:embed review-details-public-v1.md
var stagedDetails string

//go:embed review-context-public-v1.md
var stagedContext string

//go:embed submit-stage-claude.md
var submitStageClaude string

//go:embed submit-stage-codex.md
var submitStageCodex string

//go:embed submit-stage-cursor.md
var submitStageCursor string

// What each stage returns, in its submit block.
const (
	outlinePart = "the outline"
	detailsPart = "the section details"
	contextPart = "the context"
)

// StagedPrompts implements agent.StagedPrompts with this module's public
// staged review prompts.
type StagedPrompts struct {
	// Overrides replaces built-in texts; StagedPrompts uses the
	// review-staged-* entries. Callers must Validate the text first;
	// composition does not.
	Overrides Overrides
}

var _ agent.StagedPrompts = StagedPrompts{}

// StagedInstructions returns the staged review prompts for a backend: the
// shared text, and each stage's text with the backend's stage submit block
// appended, naming what the stage returns, as Prompts appends the submit
// block for a review written in one pass, and the outline again with its
// section on review units (OutlineUnits). Digest is the sha256 of the texts,
// each followed by a NUL byte. Any other backend is an error.
func (p StagedPrompts) StagedInstructions(_ context.Context, backend string) (agent.StagedPrompt, error) {
	var submit string
	switch backend {
	case agent.BackendClaude, agent.BackendAnthropic:
		submit = submitStageClaude
	case agent.BackendCodex:
		submit = submitStageCodex
	case agent.BackendCursorAgent:
		submit = submitStageCursor
	default:
		return agent.StagedPrompt{}, fmt.Errorf("no public staged review prompt for backend %q", backend)
	}
	block := func(part string) string { return "\n" + strings.ReplaceAll(submit, "{part}", part) }
	shared, c0 := p.Overrides.text(IDReviewStagedShared, stagedShared)
	outline, c1 := p.Overrides.text(IDReviewStagedOutline, stagedOutlineBody)
	details, c2 := p.Overrides.text(IDReviewStagedDetails, stagedDetailsBody)
	contextText, c3 := p.Overrides.text(IDReviewStagedContext, stagedContextBody)
	staged := agent.StagedPrompt{
		Version: withCustom(StagedVersion, c0 || c1 || c2 || c3), Shared: shared,
		Outline: outline + stagedSubmitting + block(outlinePart), OutlineUnits: outline + stagedOutlineUnits + "\n" + stagedSubmitting + block(outlinePart), Details: details + stagedSubmitting + block(detailsPart), Context: contextText + stagedSubmitting + block(contextPart),
	}
	staged.Digest = stagedDigest(staged)
	return staged, nil
}

// StagedTexts are the texts a staged prompt's digest covers, in order: an
// empty OutlineUnits (a review of several pull requests) is not one, so such
// a digest is as before it existed.
func StagedTexts(staged agent.StagedPrompt) []string {
	texts := []string{staged.Shared, staged.Outline}
	if staged.OutlineUnits != "" {
		texts = append(texts, staged.OutlineUnits)
	}
	return append(texts, staged.Details, staged.Context)
}

// stagedDigest is the sha256 of a staged prompt's texts (StagedTexts), each
// followed by a NUL byte.
func stagedDigest(staged agent.StagedPrompt) string {
	digest := sha256.New()
	for _, text := range StagedTexts(staged) {
		digest.Write([]byte(text))
		digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// UnitVersion is the prompt version of a staged review of several pull
// requests: a review unit's or a review group's. Change it with the text of
// review-unit-public-v1.md or of any file of the staged review.
const UnitVersion = "unit-review-public-v1"

//go:embed review-unit-public-v1.md
var unitPublic string

// UnitPrompts implements agent.StagedPrompts for a review of several pull
// requests: the staged review prompts (StagedPrompts) with the unit text
// (review-unit-public-v1.md, prompt review-group) appended to the shared
// text, which every stage starts with.
type UnitPrompts struct {
	// Overrides replaces built-in texts: the review-staged-* entries as for
	// StagedPrompts, and review-group, the unit text. Callers must Validate
	// the text first; composition does not.
	Overrides Overrides
}

var _ agent.StagedPrompts = UnitPrompts{}

// StagedInstructions returns the staged prompts with the unit text after the
// shared text, versioned UnitVersion. Digest covers the texts as for
// StagedPrompts.
func (u UnitPrompts) StagedInstructions(ctx context.Context, backend string) (agent.StagedPrompt, error) {
	staged, err := StagedPrompts(u).StagedInstructions(ctx, backend)
	if err != nil {
		return staged, err
	}
	unit, custom := u.Overrides.text(IDReviewGroup, unitPublic)
	if custom {
		unit = "\n" + unit
	}
	staged.Shared += unit
	// A review of several pull requests reads no unit context.
	staged.OutlineUnits = ""
	staged.Version = withCustom(UnitVersion, custom || strings.HasSuffix(staged.Version, CustomSuffix))
	staged.Digest = stagedDigest(staged)
	return staged, nil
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
