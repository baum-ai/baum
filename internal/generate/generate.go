// Package generate is the pipeline behind "the generation pipeline": it assembles the
// generation bundle for a pull request, unpacks the checkout into a private
// run directory, runs the shared generate-and-repair loop (agent.Generator)
// with a model backend, and finishes the document the way the hosted worker
// does: output redaction, secret rejection, derived fields, the generator
// block and a strict check of the stored form.
//
// Its sources and the backend are interfaces, so a test runs the whole
// pipeline against a fake clone, a fake GitHub and a stub backend. Run never
// writes the document anywhere: it returns it, and nothing is returned for a
// run that was rejected, so a caller cannot publish a partial result.
//
// Every failure is an *Error naming a Category, which the command line maps to
// an exit code.
package generate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/orchestrate"
	"github.com/baum-ai/baum/agent/prompt"
	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/pricing"
	"github.com/baum-ai/baum/internal/store"
	"github.com/baum-ai/baum/review"
	"github.com/baum-ai/baum/sessions"
)

// Category classifies why a run failed.
type Category string

const (
	// CategoryInput is a failure of what the run needs: the pull request, its
	// commits in the clone, GitHub, or a bundle or checkout over its caps.
	CategoryInput Category = "input"
	// CategoryBackend is a backend that is missing, too old, cannot sandbox,
	// failed or whose provider was unavailable.
	CategoryBackend Category = "backend"
	// CategoryBudget is a spent call, token or wall-clock budget.
	CategoryBudget Category = "budget"
	// CategoryValidation is a document the validator rejected after the
	// repairs, or one that held a secret. Nothing is written for it.
	CategoryValidation Category = "validation"
	// CategoryInterrupted is a run stopped by SIGINT or SIGTERM.
	CategoryInterrupted Category = "interrupted"
	// CategoryInternal is a failure of baum's own steps, such as masking the
	// output. The hosted worker treats it as a plain failure, not a rejected
	// document, so it exits with the generic code.
	CategoryInternal Category = "internal"
)

// Error is a failure of one category. Its text never holds a secret the model
// or the backend wrote: it is redacted before it is built.
type Error struct {
	Category Category
	Err      error
	// headChanged keeps ErrHeadChanged visible through the redaction that
	// rebuilds Err from its text.
	headChanged bool
}

func (e *Error) Error() string { return e.Err.Error() }

// ErrHeadChanged: a pull request's head moved after the run was prepared, so
// its evidence would not be what was confirmed.
var ErrHeadChanged = errors.New("pull request head changed")

// ErrPromptsChanged: a retry of a version's details would write them with
// other prompts than the version's, so the review must be generated again.
var ErrPromptsChanged = errors.New("the review prompts changed since this review was written; regenerate the review to use them")

func (e *Error) Unwrap() error        { return e.Err }
func (e *Error) Is(target error) bool { return e.headChanged && target == ErrHeadChanged }

// CategoryOf returns the category of err, or "" when it is not an *Error.
func CategoryOf(err error) Category {
	var e *Error
	if errors.As(err, &e) {
		return e.Category
	}
	return ""
}

// Assembler builds the bundle and the archives of one pull request;
// *assemble.Assembler implements it.
type Assembler interface {
	Assemble(ctx context.Context, req assemble.Request) (assemble.Result, error)
}

// Options are the inputs of one run.
type Options struct {
	PriceList *pricing.List
	Assembler Assembler
	// Request names the pull request and the limits. Run sets its Checkout and
	// Attachments writers.
	Request assemble.Request
	Backend agent.Backend
	// BackendVersion is the installed backend's version, for the progress line.
	BackendVersion string
	Model          string
	Budgets        agent.Budgets
	// PassTimeout bounds each backend call; zero leaves it to the wall clock.
	PassTimeout time.Duration
	// PromptSource is recorded in the stored metadata as store.Metadata's
	// PromptSource; the host that chose the prompts sets it.
	PromptSource string
	// Prompts defaults to this module's public prompt.
	Prompts agent.Prompts
	// Staged writes a single pull request's review in stages
	// (agent.Generator.StagedReview) instead of in one pass: the outline,
	// then the sections' details and the context. A section whose details
	// fail is published without them and a context that fails is left out;
	// only a failed outline (or no section with details) fails the run. A
	// review of several pull requests (Group) is always staged.
	Staged bool
	// StagedPrompts defaults to this module's public staged prompt, or for
	// a Group its unit prompt.
	StagedPrompts agent.StagedPrompts
	// OnDraft, for a staged run, receives the review so far each time a
	// stage result lands, masked and completed as the published document is
	// (CompleteStaged) but with the sections still being written pending.
	// It is never a version. Calls come one at a time, from a goroutine of
	// the run, and the last one returns before Run does.
	OnDraft func(Draft)
	// Tiles, for a V2 run, supplies its dedicated tile types (see Tiles).
	// Other runs ignore it.
	Tiles *Tiles
	// Continue, for a staged run, is the saved version to complete instead
	// of writing a new one: the latest version, some of whose sections
	// failed. Only the details of those sections are written again
	// (agent.StagedRun.Outline), against the version's head, base and merge
	// base, and the result is the same version with its metadata, model,
	// prompt version and generation time. Request.Previous must be the
	// version before it, which it was reconciled with.
	Continue *store.Version
	// NoReuse, for a staged run, writes every section's details instead of
	// reusing the previous version's (agent.StagedRun.NoReuse). Only tools
	// that measure the prompts set it.
	NoReuse   bool
	Validator *review.DocumentValidator
	Redactor  *bundle.Redactor
	// Progress receives one line per step; nil discards them. The document is
	// never written to it.
	Progress io.Writer
	// OnRepairs receives the validation repairs made so far after each
	// validation, over every stage of a staged run, without model text.
	OnRepairs func(repairs int)
	// KeepRunDir keeps the run directory and reports its path on Progress.
	KeepRunDir bool
	// Stored, for Publish, runs once the version is stored, with its metadata.
	// The version is already published: an error is a warning on Progress.
	Stored func(ctx context.Context, key store.Key, m store.Metadata) error
	// BundleOut, when not empty, receives the exact bundle the model was given.
	BundleOut string
	// DiagnosticsOut, when not empty, receives the run's redacted outcome as
	// JSON: usage, repairs, findings and at most agent.MaxDiagnostics events.
	// It is written for failed runs too.
	DiagnosticsOut string
	// Now defaults to time.Now.
	Now func() time.Time
	// Group, when set, generates the review of the pull requests it names,
	// a review group's or a review unit's, instead of the one Request names.
	Group *Group
	// V2, for a new review of a single pull request (no Group, no
	// Continue), writes it as a baum.review/2 document in the levels of
	// agent/orchestrate instead of the staged review (see V2). Tiles, when
	// set too, supplies the dedicated tile types (its library and saved
	// types) and their fill texts. Groups, stacks and continued versions
	// keep baum.review/1.
	V2 *V2
	// Unit, when set, reads the review unit context of the assembled pull
	// request (assemble.UnitContext.Text), masked before a model reads it.
	// A V2 run reads it beside the map and the sections, for the overview
	// (V2's orchestrate.Run.Unit); a new staged review of one pull request
	// reads it before its outline, at most for StagedUnitWait
	// (agent.StagedRun.UnitContext). Groups and continued versions read
	// none.
	Unit func(ctx context.Context, b *bundle.Bundle) string
}

// StagedUnitWait bounds how long a staged review waits for its unit context
// before the outline, the review's first stage. The read itself ends at
// StagedUnitRead with what it has, leaving time to mask it; a context still
// not read is left out.
const (
	StagedUnitWait = 10 * time.Second
	StagedUnitRead = StagedUnitWait - 2*time.Second
)

// Result is a finished run.
type Result struct {
	Attachments []store.Attachment
	// Document is the finished, strictly valid document. Nil on any failure.
	Document []byte
	Metadata store.Metadata
	// Author is the login of the pull request's author from the bundle,
	// stored with the version (store.Version.Author).
	Author  string
	Outcome agent.Outcome
	// RunDir is the run directory when KeepRunDir kept it.
	RunDir string
	// Elapsed is the wall time of the run.
	Elapsed time.Duration
	// FailedSections, for a staged run, are the sections the document holds
	// without their details, and ContextFailed says it has no context.
	FailedSections []string
	ContextFailed  bool
	// OutlineRepairs and OutlineRejections, for a staged run, count the
	// outline stage's validation repairs and the replies its harness
	// rejected against the schema, which tile reviews widen.
	OutlineRepairs, OutlineRejections int
	// ReusedSections, for a staged run, are the sections whose details were
	// taken from a previous version or a member's review, not written.
	ReusedSections []string
	// PrunedSections are the reused sections that lost items a rule written
	// since rejects.
	PrunedSections []string
	// V2, for a baum.review/2 run (Options.V2), is what its levels did; its
	// Outcome is Outcome before masking.
	V2 *orchestrate.Outcome
}

// Draft is a staged run's review so far (Options.OnDraft).
type Draft struct {
	// Document is the review so far, masked and completed as the published
	// document is, with the sections still being written pending.
	Document []byte
	// Composition is the stored composition of the version a run continues
	// (Options.Continue), which presents its tiles; nil otherwise.
	Composition []byte
}

// Run executes the pipeline. The run directory is removed on every path
// unless Options.KeepRunDir is set.
func Run(ctx context.Context, o Options) (result Result, err error) {
	// Elapsed is wall-clock time, without the monotonic reading: that clock
	// stops while the computer sleeps, and a run across a sleep would record
	// less than it took (background reads the start back from it).
	started := time.Now().Round(0)
	defer func() { result.Elapsed = time.Since(started) }()
	// Written for every outcome, early failures included.
	defer func() {
		if o.DiagnosticsOut != "" {
			if writeErr := WriteDiagnostics(o.DiagnosticsOut, err, result.Outcome); writeErr != nil && o.Progress != nil {
				_, _ = fmt.Fprintf(o.Progress, "could not write the diagnostics: %v\n", writeErr)
			}
		}
	}()
	progress := func(format string, args ...any) {
		if o.Progress != nil {
			_, _ = fmt.Fprintf(o.Progress, format+"\n", args...)
		}
	}
	validator := o.Validator
	if validator == nil {
		if validator, err = review.NewDocumentValidator(); err != nil {
			return result, err
		}
	}
	redactor := o.Redactor
	if redactor == nil {
		if redactor, err = bundle.NewRedactor(); err != nil {
			return result, err
		}
	}
	o.Redactor = redactor
	prompts := o.Prompts
	if prompts == nil {
		prompts = prompt.Prompts{}
	}
	prompts = markedPrompts{prompts}
	staged := o.Staged || o.Group != nil
	stagedPrompts := o.StagedPrompts
	if stagedPrompts == nil {
		stagedPrompts = prompt.StagedPrompts{}
		if o.Group != nil {
			stagedPrompts = prompt.UnitPrompts{}
		}
	}
	stagedPrompts = markedStagedPrompts{stagedPrompts}
	if o.Continue != nil && !staged {
		return result, errors.New("only a staged run continues a saved version")
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	// fail builds the error of a category with its text redacted.
	fail := func(category Category, err error) error {
		text := err.Error()
		if masked, _, maskErr := redactor.RedactString(context.WithoutCancel(ctx), text); maskErr == nil {
			text = masked
		}
		return &Error{Category: category, Err: errors.New(text), headChanged: errors.Is(err, ErrHeadChanged)}
	}
	interrupted := func(err error) error {
		if ctx.Err() != nil {
			return &Error{Category: CategoryInterrupted, Err: errors.New("interrupted")}
		}
		return err
	}

	// The version and digest recorded are those of the prompt the run sends.
	var promptVersion, promptDigest string
	if staged {
		instructions, err := stagedPrompts.StagedInstructions(ctx, o.Backend.Name())
		if err != nil {
			return result, fail(CategoryBackend, err)
		}
		promptVersion, promptDigest = instructions.Version, instructions.Digest
		// The sections a continuation writes must come from the prompts the
		// version was written with: its metadata keeps theirs. A version
		// saved without a digest only continues under built-in prompts.
		if saved := o.Continue; saved != nil {
			changed := saved.Metadata.PromptDigest != promptDigest
			if saved.Metadata.PromptDigest == "" {
				changed = strings.HasSuffix(promptVersion, prompt.CustomSuffix)
			}
			if changed {
				return result, &Error{Category: CategoryInput, Err: ErrPromptsChanged}
			}
		}
	} else {
		instructions, err := prompts.Instructions(ctx, o.Backend.Name())
		if err != nil {
			return result, fail(CategoryBackend, err)
		}
		promptVersion, promptDigest = instructions.Version, instructions.Digest
	}

	archives, err := os.MkdirTemp("", "baum-generate-*")
	if err != nil {
		return result, err
	}
	defer RemoveTree(archives)
	runDir, err := os.MkdirTemp("", agent.RunDirPrefix+"*")
	if err != nil {
		return result, err
	}
	if o.KeepRunDir {
		result.RunDir = runDir
		defer progress("run directory kept: %s", runDir)
	} else {
		defer RemoveTree(runDir)
	}

	request := o.Request
	var assembled assemble.Result
	var captured []store.Attachment
	var decorate func([]byte) []byte
	var hunkMembers map[string][]int
	if o.Group != nil {
		progress("assembling the bundle for a group of %d pull request(s) of %s", len(o.Group.Members), request.Repository)
		if assembled, decorate, hunkMembers, err = assembleGroup(ctx, o, archives, runDir, fail, interrupted); err != nil {
			return result, err
		}
	} else if assembled, captured, err = assembleOne(ctx, o, archives, runDir, fail, interrupted); err != nil {
		return result, err
	}
	b := assembled.Bundle
	progress("bundle sha256:%s: %d hunk(s), %d session(s), %d masked span(s)", b.Digest, len(b.Diff), len(b.Sessions), b.MaskedSpanCount)
	if o.BundleOut != "" {
		if err := WriteFileAtomic(o.BundleOut, assembled.JSON); err != nil {
			return result, fmt.Errorf("writing the bundle: %w", err)
		}
	}
	limits := request.Limits
	// A path the checkout holds may stay in the returned document as it is.
	checkout := checkoutPaths(runDir, limits.Checkout.MaxTotalFiles)
	var continued agent.StagedRun
	if o.Continue != nil {
		if continued, err = continuing(*o.Continue, assembled); err != nil {
			return result, fail(CategoryInput, err)
		}
	}

	label := o.Backend.Name()
	if o.BackendVersion != "" {
		label += " " + o.BackendVersion
	}
	if o.Model != "" {
		label += ", model " + o.Model
	}
	progress("running %s", label)
	if o.Group == nil && o.Budgets.WallClock > 0 {
		// A large pull request takes longer to read and write about: its
		// limit grows with its size, as a group's does with its members.
		sized := SizedWallClock(o.Budgets.WallClock, b.ChangedLines())
		if sized != o.Budgets.WallClock {
			progress("%d changed line(s): time limit %s", b.ChangedLines(), sized.Round(time.Second))
		}
		// A call may take the whole run when the pass timeout allowed it
		// before (the app sets it to at least the limit); a shorter one
		// stays as it was set.
		if o.PassTimeout >= o.Budgets.WallClock {
			o.PassTimeout = max(o.PassTimeout, sized)
		}
		o.Budgets.WallClock = sized
	}
	runCtx, cancel := ctx, context.CancelFunc(func() {})
	if o.Budgets.WallClock > 0 {
		runCtx, cancel = context.WithTimeout(ctx, o.Budgets.WallClock)
	}
	defer cancel()
	if o.V2 != nil && o.Group == nil && o.Continue == nil {
		return v2Run(ctx, runCtx, o, assembled, captured, runDir, redactor, fail, progress, started, now)
	}
	backend := o.Backend
	if o.PassTimeout > 0 {
		backend = passBounded{Backend: backend, timeout: o.PassTimeout}
	}
	generator := agent.Generator{
		Backend: backend, Prompts: prompts, Validator: validator, Redactor: redactor,
		Logger: slog.New(&progressHandler{w: o.Progress, repairs: o.OnRepairs, stages: map[string]int{}}),
	}
	run := agent.Run{Bundle: &b, EncodedBundle: assembled.JSON, Directory: runDir, Budgets: o.Budgets}
	// A review of several pull requests fills its stack and its sections'
	// members in every draft and in the document (groupDecorator).
	if decorate == nil {
		decorate = func(document []byte) []byte { return document }
	}
	// What the loop returned is masked on every path, as the hosted worker
	// does, before any of it is shown, written or put in an error.
	redactCtx := context.WithoutCancel(ctx)
	var outcome agent.Outcome
	var document []byte
	var genErr, redactErr error
	closed := 0
	if staged {
		continued.Run, continued.Prompts, continued.NoReuse, continued.Unit = run, stagedPrompts, o.NoReuse, o.Group != nil
		if o.Unit != nil && o.Group == nil && o.Continue == nil {
			// The read ends before the wait does, so what it has read by
			// then is still masked and given.
			read := func(ctx context.Context, b *bundle.Bundle) string {
				ctx, stop := context.WithTimeout(ctx, StagedUnitRead)
				defer stop()
				return o.Unit(ctx, b)
			}
			wait, stop := context.WithTimeout(runCtx, StagedUnitWait)
			continued.UnitContext = unitContext(runCtx, read, &b, redactor)(wait)
			stop()
		}
		if o.Group != nil {
			continued.OpenHunks = openHunks(o.Group.Members, hunkMembers, b.Diff)
		}
		// A continued group review reuses its own version's details: the
		// sections that failed took none from the members' reviews.
		if o.Group != nil && len(o.Group.MemberSections) > 0 && o.Continue == nil {
			if continued.Reuse, err = withMemberSections(b.Previous, o.Group.MemberSections, b.Diff, hunkMembers); err != nil {
				return result, fail(CategoryInput, fmt.Errorf("member reviews: %w", err))
			}
		}
		draftModel := o.Model
		if o.Continue != nil {
			draftModel = o.Continue.Metadata.Model
		}
		if draftModel == "" {
			draftModel = o.Backend.Name()
		}
		var stopDrafts func()
		if o.OnDraft != nil {
			continued.Progress, stopDrafts = drafts(runCtx, o.OnDraft, func(p agent.StagedProgress) (Draft, bool) {
				var scratch agent.Outcome
				masked, closed, err := agent.RedactOutput(redactCtx, validator, redactor, decorate(p.Document), &b, checkout, &scratch)
				if err != nil || closed > 0 {
					return Draft{}, false
				}
				completed, findings := validator.CompleteStaged(masked, &b, runDir, draftModel, promptVersion, now())
				if findings != "" {
					return Draft{}, false
				}
				d := Draft{Document: completed}
				if o.Continue != nil && len(o.Continue.Composition) > 0 {
					d.Composition = o.Continue.Composition
				}
				return d, true
			})
		}
		var stages agent.StagedOutcome
		stages, document, genErr = generator.StagedReview(runCtx, continued)
		result.OutlineRepairs, result.OutlineRejections = stages.Outline.ValidationRepairs, stages.Outline.StructuredOutputRejections
		result.ReusedSections, result.PrunedSections = stages.Details.Reused, stages.Details.Pruned
		if stopDrafts != nil {
			stopDrafts()
		}
		document, closed, redactErr = agent.RedactStagedOutput(redactCtx, validator, redactor, decorate(document), &b, checkout, &stages)
		outcome = stages.Outcome
	} else {
		outcome, document, genErr = generator.Generate(runCtx, run)
		document, closed, redactErr = agent.RedactOutput(redactCtx, validator, redactor, document, &b, checkout, &outcome)
	}
	if redactErr == nil {
		document, _ = agent.RejectSecrets(&outcome, document, closed)
	}
	result.Outcome = outcome
	defer func() {
		if err == nil {
			progress("generated in %s: %s, %d repair(s)", time.Since(started).Round(time.Second), spent(outcome), outcome.ValidationRepairs)
		} else if outcome.Calls > 0 || outcome.Tokens > 0 {
			progress("spent before failing: %s, %d repair(s)", spent(outcome), outcome.ValidationRepairs)
		}
	}()

	if genErr != nil {
		category, cause := classify(ctx, runCtx, genErr)
		return result, fail(category, cause)
	}
	if redactErr != nil {
		return result, fail(CategoryInternal, fmt.Errorf("masking the output: %w", redactErr))
	}
	if outcome.Reason == agent.ReasonValidationRejected {
		return result, rejection(fail, outcome.Findings)
	}
	if err := ctx.Err(); err != nil {
		return result, interrupted(err)
	}
	model, version, generatedAt := outcome.Model, promptVersion, now()
	if o.Continue != nil {
		// The version stays the one saved: its model, prompt and time.
		saved := o.Continue.Metadata
		model, version = saved.Model, saved.PromptVersion
		if generatedAt, err = time.Parse(time.RFC3339Nano, saved.GeneratedAt); err != nil {
			return result, fail(CategoryInput, fmt.Errorf("version %d has no generation time: %w", saved.Version, err))
		}
	}
	var completed []byte
	var findings string
	if staged {
		// The stages settled: nothing will write a section still pending.
		completed, findings = validator.CompleteStaged(review.FailPendingDetails(document), &b, runDir, model, version, generatedAt)
	} else {
		completed, findings = validator.CompleteWithPrompt(document, &b, runDir, model, version, generatedAt)
	}
	if findings != "" {
		outcome.Reason, outcome.Findings = agent.ReasonValidationRejected, findings
		result.Outcome = outcome
		return result, rejection(fail, findings)
	}
	// CompleteWithPrompt already validates the full document, so this strict
	// check of the stored form is defence in depth, as the hosted worker's
	// storage path is: no document the model can write reaches it, because the
	// host normalises line ranges and unresolved anchors before it.
	if stored := validator.ValidateStored(completed, &b); len(stored) > 0 {
		outcome.Reason, outcome.Findings = agent.ReasonValidationRejected, strings.Join(stored, "\n")
		result.Outcome = outcome
		return result, rejection(fail, outcome.Findings)
	}
	var stored struct {
		Schema string `json:"schema"`
		Review struct {
			Version     int    `json:"version"`
			GeneratedAt string `json:"generated_at"`
			Generator   struct {
				Model          string  `json:"model"`
				SchemaRevision string  `json:"schema_revision"`
				PromptVersion  string  `json:"prompt_version"`
				ReviewMD       *string `json:"review_md"`
			} `json:"generator"`
		} `json:"review"`
	}
	if err := json.Unmarshal(completed, &stored); err != nil {
		return result, err
	}
	result.Metadata = store.Metadata{Accounting: outcome.Accounting, Version: stored.Review.Version, Head: assembled.Head, Base: assembled.Base, MergeBase: assembled.MergeBase, BundleDigest: b.Digest,
		Backend: o.Backend.Name(), BackendVersion: o.BackendVersion, Model: stored.Review.Generator.Model, Schema: stored.Schema,
		SchemaRevision: stored.Review.Generator.SchemaRevision, PromptVersion: stored.Review.Generator.PromptVersion, PromptDigest: promptDigest, PromptSource: o.PromptSource,
		Policy: stored.Review.Generator.ReviewMD, GeneratedAt: stored.Review.GeneratedAt, Elapsed: time.Since(started), Calls: outcome.Calls, Tokens: outcome.Tokens}
	result.Author = b.PullRequest.AuthorLogin
	if o.Continue != nil {
		// The version keeps the provenance of the run that wrote it.
		if stored.Review.Version != o.Continue.Metadata.Version || stored.Review.GeneratedAt != o.Continue.Metadata.GeneratedAt {
			return result, fail(CategoryInternal, fmt.Errorf("the continued document is not version %d", o.Continue.Metadata.Version))
		}
		result.Metadata = o.Continue.Metadata
	}
	if staged {
		result.FailedSections, result.ContextFailed = Gaps(completed)
		if len(result.FailedSections) > 0 {
			progress("%d section(s) without their details", len(result.FailedSections))
		}
		if result.ContextFailed {
			progress("the review has no codebase context")
		}
	}
	result.Attachments = captured
	result.Document = completed
	return result, nil
}

// assembleOne assembles the pull request o.Request names into archives and
// unpacks its checkout and description images into the run directory.
func assembleOne(ctx context.Context, o Options, archives, runDir string, fail func(Category, error) error, interrupted func(error) error) (assemble.Result, []store.Attachment, error) {
	request := o.Request
	if o.Progress != nil {
		_, _ = fmt.Fprintf(o.Progress, "assembling the bundle for %s#%d\n", request.Repository, request.Number)
	}
	checkoutPath, attachmentsPath := filepath.Join(archives, "checkout.tar.gz"), filepath.Join(archives, "attachments.tar")
	checkoutFile, err := os.OpenFile(checkoutPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return assemble.Result{}, nil, err
	}
	defer func() { _ = checkoutFile.Close() }()
	attachmentsFile, err := os.OpenFile(attachmentsPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return assemble.Result{}, nil, err
	}
	defer func() { _ = attachmentsFile.Close() }()
	request.Checkout, request.Attachments = checkoutFile, attachmentsFile
	assembled, err := o.Assembler.Assemble(ctx, request)
	if err != nil {
		err = interrupted(err)
		if CategoryOf(err) != "" {
			return assemble.Result{}, nil, err
		}
		if errors.Is(err, github.ErrNotFound) {
			err = fmt.Errorf("pull request %s#%d was not found: it does not exist, or your token cannot see it: %w", request.Repository, request.Number, err)
		}
		return assemble.Result{}, nil, fail(CategoryInput, err)
	}
	if err := errors.Join(checkoutFile.Close(), attachmentsFile.Close()); err != nil {
		return assemble.Result{}, nil, err
	}
	b := assembled.Bundle
	limits := request.Limits
	if err := bundle.UnpackCheckout(ctx, checkoutPath, runDir, limits.Checkout); err != nil {
		if err = interrupted(err); CategoryOf(err) != "" {
			return assemble.Result{}, nil, err
		}
		return assemble.Result{}, nil, fail(CategoryInput, fmt.Errorf("unpacking the checkout: %w", err))
	}
	if len(b.Attachments) > 0 {
		if err := bundle.UnpackAttachments(ctx, attachmentsPath, runDir, b.Attachments, limits.MaxImageBytes); err != nil {
			if err = interrupted(err); CategoryOf(err) != "" {
				return assemble.Result{}, nil, err
			}
			return assemble.Result{}, nil, fail(CategoryInput, fmt.Errorf("unpacking the description images: %w", err))
		}
	}
	captured, err := capturedAttachments(attachmentsPath, b.Attachments)
	if err != nil {
		return assemble.Result{}, nil, fail(CategoryInput, err)
	}
	return assembled, captured, nil
}

// rejection is the error of a rejected document: the reason and the first of
// its findings, so a terminal never fills with a long list.
func rejection(fail func(Category, error) error, findings string) error {
	const maxLines, maxBytes = 12, 4096
	lines := strings.Split(strings.TrimSpace(findings), "\n")
	more := 0
	if len(lines) > maxLines {
		more, lines = len(lines)-maxLines, lines[:maxLines]
	}
	text := strings.Join(lines, "\n  ")
	if len(text) > maxBytes {
		text = strings.ToValidUTF8(text[:maxBytes], "") + "..."
	}
	if more > 0 {
		text += fmt.Sprintf("\n  ... and %d more finding(s); use --diagnostics for all of them", more)
	}
	return fail(CategoryValidation, fmt.Errorf("%s:\n  %s", agent.ReasonValidationRejected, text))
}

// classify maps a failure of the loop to its category and the error to report:
// an interrupted run says so, and a spent wall clock names that budget, as the
// hosted worker does.
func classify(parent, run context.Context, err error) (Category, error) {
	text := err.Error()
	switch {
	case parent.Err() != nil:
		return CategoryInterrupted, errors.New("interrupted")
	case errors.Is(run.Err(), context.DeadlineExceeded):
		return CategoryBudget, errors.New(agent.GenerationBudgetExceededReason("wall_clock"))
	case strings.HasPrefix(text, agent.GenerationBudgetExceededReason("")):
		return CategoryBudget, err
	default:
		return CategoryBackend, err
	}
}

func spent(outcome agent.Outcome) string {
	if outcome.Usage.Unreported || (outcome.Tokens == 0 && outcome.Usage.IsZero()) {
		return fmt.Sprintf("%d call(s), usage not reported", outcome.Calls)
	}
	return fmt.Sprintf("%d call(s), %d token(s)", outcome.Calls, outcome.Tokens)
}

// markedPrompts starts every prompt with sessions.GenerationRunMarker, which is
// how session evidence recognises, and leaves out, the sessions of baum's own
// runs: a CLI backend records its run in the developer's own session stores.
// The loop starts every prompt it sends, repairs included, with the body.
type markedPrompts struct{ agent.Prompts }

func (p markedPrompts) Instructions(ctx context.Context, backend string) (agent.Prompt, error) {
	prompt, err := p.Prompts.Instructions(ctx, backend)
	if err != nil {
		return prompt, err
	}
	prompt.Body = sessions.GenerationRunMarker + "\n" + prompt.Body
	// Digest stays the sha256 of Body, which is what is sent.
	sum := sha256.Sum256([]byte(prompt.Body))
	prompt.Digest = hex.EncodeToString(sum[:])
	return prompt, nil
}

// passBounded applies the per-call timeout to a backend.
// BoundPasses bounds each call of backend by timeout as a review's
// pass_timeout does: a call that runs out fails with the budget
// "pass_timeout", which the loop does not retry. Zero leaves it unbounded.
func BoundPasses(backend agent.Backend, timeout time.Duration) agent.Backend {
	if timeout <= 0 {
		return backend
	}
	return passBounded{Backend: backend, timeout: timeout}
}

type passBounded struct {
	agent.Backend
	timeout time.Duration
}

func (p passBounded) Run(ctx context.Context, request agent.Request) (agent.Result, error) {
	pass, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	result, err := p.Backend.Run(pass, request)
	if err != nil && ctx.Err() == nil && errors.Is(pass.Err(), context.DeadlineExceeded) {
		// The pass's own deadline fired, not the run's or the user's: a spent
		// budget, which the loop does not retry.
		return result, errors.New(agent.GenerationBudgetExceededReason("pass_timeout"))
	}
	return result, err
}

// ConcurrentCalls forwards the bounded backend's agent.ConcurrentCaller.
func (p passBounded) ConcurrentCalls() bool { return ConcurrentCalls(p.Backend) }

// KeepsSessions forwards the bounded backend's agent.SessionKeeper.
func (p passBounded) KeepsSessions() bool { return agent.KeepsSessions(p.Backend) }

// ConcurrentCalls reports whether backend may run several calls over one run
// directory at once (agent.ConcurrentCaller). A host's wrapper of a backend
// forwards it, or a staged review runs its stages in turn.
func ConcurrentCalls(backend agent.Backend) bool {
	caller, ok := backend.(agent.ConcurrentCaller)
	return ok && caller.ConcurrentCalls()
}

// checkoutPaths lists the repository paths of the regular files of the
// unpacked head and merge-base trees.
func checkoutPaths(dir string, limit int) map[string]bool {
	paths := map[string]bool{}
	for _, root := range []string{"head", "merge-base"} {
		_ = filepath.WalkDir(filepath.Join(dir, root), func(path string, entry fs.DirEntry, err error) error {
			if err != nil || len(paths) > limit {
				return fs.SkipAll
			}
			if entry.Type().IsRegular() {
				if rel, err := filepath.Rel(filepath.Join(dir, root), path); err == nil {
					paths[filepath.ToSlash(rel)] = true
				}
			}
			return nil
		})
	}
	return paths
}

// RemoveTree removes a directory whose subdirectories may be read-only, as an
// unpacked checkout's are.
func RemoveTree(dir string) {
	_ = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	_ = os.RemoveAll(dir)
}

// WriteFileAtomic writes data to path through a temporary file beside it, so a
// failed run leaves no partial file. The file is readable by its owner only:
// it can hold session text.
func WriteFileAtomic(path string, data []byte) (err error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".baum-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}()
	if _, err = file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// progressHandler prints the loop's milestones as lines for a person. It
// prints counts and fixed words only: never a finding, a model's text or a
// path, so what it writes needs no masking. The stages of a staged run log
// from their own goroutines, so it is used by pointer and locks.
type progressHandler struct {
	w       io.Writer
	repairs func(int)
	mu      sync.Mutex
	// stages holds the repairs of each stage so far, "" for a run in one
	// pass.
	stages map[string]int
}

func (h *progressHandler) Enabled(context.Context, slog.Level) bool {
	return h.w != nil || h.repairs != nil
}

func (h *progressHandler) Handle(_ context.Context, record slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	w := h.w
	if w == nil {
		w = io.Discard
	}
	attrs := map[string]slog.Value{}
	record.Attrs(func(a slog.Attr) bool { attrs[a.Key] = a.Value; return true })
	switch record.Message {
	case "review document validated", "review stage validated":
		pass, valid := attrs["pass"].Int64(), attrs["valid"].Bool()
		// A valid pass follows its repairs; an invalid one asks for another.
		stage, repairs := "", int(pass)
		if v, ok := attrs["stage"]; ok {
			stage = v.String()
		}
		if valid {
			repairs--
		}
		h.stages[stage] = repairs
		if h.repairs != nil {
			total := 0
			for _, n := range h.stages {
				total += n
			}
			h.repairs(total)
		}
		label := fmt.Sprintf("pass %d", pass)
		what := "the document"
		if stage != "" {
			label, what = fmt.Sprintf("%s, pass %d", stage, pass), "the "+stage
		}
		if valid {
			_, _ = fmt.Fprintf(w, "%s: %s is valid\n", label, what)
		} else {
			_, _ = fmt.Fprintf(w, "%s: the validator found problems\n", label)
		}
	case "review agent failed":
		status := "error"
		if v, ok := attrs["status"]; ok && v.String() != "" {
			status = v.String()
		}
		_, _ = fmt.Fprintf(w, "attempt %d failed (%s)\n", attrs["provider_attempt"].Int64(), status)
	}
	return nil
}

func (h *progressHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *progressHandler) WithGroup(string) slog.Handler      { return h }

// diagnostics is the file --diagnostics writes: how the run ended and the
// redacted outcome. An early failure has an empty outcome.
type diagnostics struct {
	Result   string        `json:"result"`
	Category Category      `json:"category,omitempty"`
	Error    string        `json:"error,omitempty"`
	Outcome  agent.Outcome `json:"outcome"`
}

// WriteDiagnostics writes the run's end state to path: ok or failed, the
// category and the (already redacted) error text of a failure, and the
// outcome, whose size the loop bounds (at most agent.MaxDiagnostics events
// and a retained document of at most agent.MaxRetainedDocumentBytes).
func WriteDiagnostics(path string, runErr error, outcome agent.Outcome) error {
	d := diagnostics{Result: "ok", Outcome: outcome}
	if runErr != nil {
		d.Result, d.Category, d.Error = "failed", CategoryOf(runErr), runErr.Error()
	}
	encoded, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, append(encoded, '\n'))
}
