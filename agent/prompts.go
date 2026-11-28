package agent

import (
	"context"
	"fmt"
)

// Prompt is one immutable set of review instructions for one backend.
type Prompt struct {
	// Version and Digest identify the instructions in the document's generator
	// block; Digest is the sha256 of Body. The JSON tags are the hosted run
	// header's wire format.
	Version string `json:"version"`
	Body    string `json:"body"`
	Digest  string `json:"digest"`
	// Repair and RepairEnding replace RepairText(backend) when they are not
	// empty: the text that opens and closes a validation repair prompt. A host
	// whose instructions name tools differently sets both. RepairEnding takes
	// two %d verbs, the attempt number and the attempt limit. They
	// are not part of the wire format.
	Repair       string `json:"-"`
	RepairEnding string `json:"-"`
}

// Prompts supplies the review instructions to the loop.
type Prompts interface {
	// Instructions returns the review instructions for a backend. The loop
	// ignores Version and Digest: the host records the version in the
	// document's generator.prompt_version and keeps the digest.
	Instructions(ctx context.Context, backend string) (Prompt, error)
}

// StagedPrompts supplies the instructions of a staged review
// (Generator.StagedReview).
type StagedPrompts interface {
	// StagedInstructions returns the staged review instructions for a
	// backend. The loop ignores Version and Digest, as it does a Prompt's.
	StagedInstructions(ctx context.Context, backend string) (StagedPrompt, error)
}

// StagedPrompt is one immutable set of staged review instructions for one
// backend. Every stage's prompt starts with the same prefix, Shared followed
// by the input bundle and the source excerpts; the stage's own instructions
// (Outline, Details or Context, each ending with the backend's submit text)
// and what it is given follow. Within a stage, its repairs reuse the cached
// prefix. Across stages a provider probably caches nothing, since each
// stage's schema (a StructuredOutput tool or --json-schema) comes before the
// prompt in what it caches; the evaluation measures it. Digest identifies
// all the texts together.
type StagedPrompt struct {
	Version, Digest string
	Shared          string
	Outline         string
	// OutlineUnits is Outline with how to use the review units the pull
	// request is in (StagedRun.UnitContext), sent in place of Outline only
	// when there are any; empty sends Outline.
	OutlineUnits string
	Details      string
	Context      string
}

// ReviewV2Prompts supplies the instructions of a baum.review/2 generation
// (agent/orchestrate): the map, the section and context agents, the tile
// agents and the overview.
type ReviewV2Prompts interface {
	// ReviewV2Instructions returns the texts for a backend. Version and
	// Digest are recorded with the version, as a staged prompt's are.
	ReviewV2Instructions(ctx context.Context, backend string) (ReviewV2Prompt, error)
}

// ReviewV2Prompt is one immutable set of baum.review/2 instructions for one
// backend. Shared starts every call's prompt: what the levels are, the
// ground rules and the copy rules. Each level's text follows it, ending with
// the backend's submit block; the call's input comes after. Tile is the
// shared tile prompt of the native types, Natives the part each native type
// adds to it, by type. Digest identifies every text together.
type ReviewV2Prompt struct {
	Version, Digest string
	Shared          string
	Map             string
	Section         string
	Context         string
	Tile            string
	Natives         map[string]string
	Overview        string
}

// StaticPrompts is a fixed Prompts for tests and simple hosts: the prompt for
// a backend by name, with the prompt under the empty name serving every other
// backend.
type StaticPrompts map[string]Prompt

// Instructions returns the prompt named for the backend, else the one under
// the empty name, else an error.
func (s StaticPrompts) Instructions(_ context.Context, backend string) (Prompt, error) {
	if prompt, ok := s[backend]; ok {
		return prompt, nil
	}
	if prompt, ok := s[""]; ok {
		return prompt, nil
	}
	return Prompt{}, fmt.Errorf("no prompt for backend %q", backend)
}
