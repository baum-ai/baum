package generate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/prompt"
	"github.com/baum-ai/baum/sessions"
)

// drafts starts the goroutine that turns a staged run's drafts into what
// OnDraft receives, through prepare (masking and completion; false skips the
// draft), and returns the run's Progress and the function that waits for the
// last draft. A draft that lands while the previous one is being prepared
// replaces any still waiting, so the stages never wait on it. Once run, the
// run's context, is done, or a secret was masked in a closed value (which
// rejects the run), no draft is delivered.
func drafts(run context.Context, deliver func(Draft), prepare func(agent.StagedProgress) (Draft, bool)) (func(agent.StagedProgress), func()) {
	waiting := make(chan agent.StagedProgress, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for draft := range waiting {
			if run.Err() != nil {
				continue
			}
			show(run, draft, prepare, deliver)
		}
	}()
	var rejected bool
	progress := func(p agent.StagedProgress) {
		// Progress calls come one at a time, so only this call sends.
		if rejected = rejected || p.MaskedClosed; rejected {
			return
		}
		for {
			select {
			case waiting <- p:
				return
			default:
				select {
				case <-waiting:
				default:
				}
			}
		}
	}
	return progress, func() {
		close(waiting)
		<-done
	}
}

// show prepares and delivers one draft. A draft is only shown: a panic
// preparing or delivering it skips it rather than end the process.
func show(run context.Context, draft agent.StagedProgress, prepare func(agent.StagedProgress) (Draft, bool), deliver func(Draft)) {
	defer func() { _ = recover() }()
	if prepared, ok := prepare(draft); ok && run.Err() == nil {
		deliver(prepared)
	}
}

// Gaps names the sections of a completed staged document published
// without their details, and reports whether it has no context. A stale
// section, carried from an earlier version, is not one: nothing writes its
// details again.
func Gaps(document []byte) ([]string, bool) {
	var doc struct {
		Summary struct {
			Context json.RawMessage `json:"context"`
		} `json:"summary"`
		Sections []struct {
			ID      string `json:"id"`
			Details string `json:"details"`
			Derived struct {
				State string `json:"state"`
			} `json:"derived"`
		} `json:"sections"`
	}
	if json.Unmarshal(document, &doc) != nil {
		return nil, false
	}
	var failed []string
	for _, section := range doc.Sections {
		if section.Details == "failed" && section.Derived.State != "stale" {
			failed = append(failed, section.ID)
		}
	}
	return failed, len(doc.Summary.Context) == 0 || string(doc.Summary.Context) == "null"
}

// markedStagedPrompts is markedPrompts for a staged review: the shared text,
// which starts every stage's prompt, starts with the marker.
type markedStagedPrompts struct{ agent.StagedPrompts }

func (p markedStagedPrompts) StagedInstructions(ctx context.Context, backend string) (agent.StagedPrompt, error) {
	staged, err := p.StagedPrompts.StagedInstructions(ctx, backend)
	if err != nil {
		return staged, err
	}
	staged.Shared = sessions.GenerationRunMarker + "\n" + staged.Shared
	// Digest stays that of the texts sent, as prompt.StagedPrompts computes
	// it: each followed by a NUL byte.
	digest := sha256.New()
	for _, text := range prompt.StagedTexts(staged) {
		digest.Write([]byte(text))
		digest.Write([]byte{0})
	}
	staged.Digest = hex.EncodeToString(digest.Sum(nil))
	return staged, nil
}
