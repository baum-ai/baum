package jobs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/commitattribution"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/fix"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/githubauth"
	"github.com/baum-ai/baum/internal/pricing"
	"github.com/baum-ai/baum/sessions/vendors"
)

// mergeableRetry is how long prepareFix waits before reading a pull request
// again whose mergeability GitHub has not computed yet.
var mergeableRetry = 1500 * time.Millisecond

// prepareFix prepares a fix of item from fresh GitHub evidence: the pull
// request's branches and head, whether its branch is in the repository
// itself (a fork is never pushed to), whether the signed-in account may push
// to the repository, and what is broken: merge conflicts (GitHub's
// mergeability), failing checks of the head and, on the account's own pull
// request, unresolved review threads and changes-requested review summaries (fixThreads). The harness and model are
// the fix agent's when the preferences choose one (resolveFix), otherwise the
// review's. What stops a fix is its BlockedReason.
func (l *Local) prepareFix(ctx context.Context, item Item) (Prepared, string, error) {
	c, e := l.clone(ctx, item.Clone)
	if e != nil {
		return Prepared{}, "", e
	}
	repository, e := github.ParseRepository(c.Repository)
	if e != nil {
		return Prepared{}, "", e
	}
	reader, e := l.Client.REST(ctx, repository)
	if e != nil {
		return Prepared{}, "", e
	}
	pr, e := fix.ReadPullRequest(ctx, reader, repository, item.PR)
	if e == nil && pr.Mergeable == nil {
		// GitHub computes mergeability on the first read after a change.
		select {
		case <-ctx.Done():
			return Prepared{}, "", ctx.Err()
		case <-time.After(mergeableRetry):
		}
		pr, e = fix.ReadPullRequest(ctx, reader, repository, item.PR)
	}
	if e != nil {
		return Prepared{}, "", e
	}
	cfg, _, e := l.resolveFix(ctx)
	if e != nil {
		return Prepared{}, "", e
	}
	backends := l.Backends
	if backends.Claude == nil {
		backends = generate.DefaultBackendsFor(cfg)
	}
	selected, e := generate.SelectDesktop(ctx, cfg.Backend, cfg.Model, backends, io.Discard)
	if e != nil {
		return Prepared{}, "", e
	}
	if e := cfg.Budgets.Validate(); e != nil {
		return Prepared{}, "", e
	}
	list := pricing.Active()
	p := Prepared{Item: item, Repository: c.Repository, HeadSHA: pr.HeadSHA, Backend: selected.Backend.Name(), Model: selected.Model,
		MaxTokens: cfg.Budgets.MaxTokens, MaxCalls: cfg.Budgets.MaxCalls, PriceVersion: list.Version(), Draft: pr.Draft,
		Fix: FixInputs{HeadRef: pr.HeadRef, BaseRef: pr.BaseRef}}
	switch {
	case pr.Fork():
		p.BlockedReason = fix.ReasonFork
	case !fix.Supported(p.Backend):
		p.BlockedReason = fix.ReasonUnsupportedBackend
	default:
		push, err := fix.CanPush(ctx, reader, repository)
		if err != nil {
			return Prepared{}, "", errors.New("repository permission evidence unavailable")
		}
		if !push {
			p.BlockedReason = fix.ReasonNoPushAccess
			break
		}
		if item.FixChat != nil {
			// A fix from a conversation makes that conversation's change and
			// nothing else: conflicts, checks and review threads are
			// separate fixes.
			chat, turn, reason, err := fixChat(ctx, c, item.PR, *item.FixChat)
			if err != nil {
				return Prepared{}, "", err
			}
			if reason != "" {
				p.BlockedReason = reason
				break
			}
			// The estimate pins the last turn: the confirmed fix uses the
			// conversation up to it, whatever is asked after.
			p.FixChat = &FixChatRef{Conversation: chat.Conversation, Turn: turn}
			p.Fix.Chat, p.Fix.ChatTurn, p.Fix.ChatDigest = chat.Conversation, turn, fix.ChatDigest(chat)
			break
		}
		checks, err := fix.FailingChecks(ctx, reader, repository, pr.HeadSHA)
		if err != nil {
			return Prepared{}, "", err
		}
		p.Fix.Conflicts, p.Fix.Checks = pr.Conflicts(), len(checks) > 0
		var threads fix.Selection
		if item.Only == FixOnlyChecks {
			// A fix of the checks alone leaves the conflicts and the
			// review threads to another fix.
			p.Fix.Conflicts = false
		} else if threads, err = l.fixThreads(ctx, reader, repository, item.PR); err != nil {
			return Prepared{}, "", err
		}
		p.Fix.Threads = fix.Digest(threads.Threads, threads.Reviews...)
		p.FixThreadsCapped, p.FixThreadsUntrusted = threads.Capped, threads.Untrusted
		if len(threads.Threads) > 0 {
			// The excerpts are stored with the job: secrets in them are
			// masked as in the agent's summary.
			redactor, err := bundle.NewRedactor()
			if err != nil {
				return Prepared{}, "", err
			}
			for _, t := range threads.Threads {
				author := ""
				if len(t.Comments) > 0 {
					author = t.Comments[0].Author
				}
				excerpt, _, err := redactor.RedactString(ctx, fix.Excerpt(t))
				if err != nil {
					return Prepared{}, "", err
				}
				p.FixThreads = append(p.FixThreads, FixThread{Ref: t.Ref, Path: t.Path, Line: t.Line, Outdated: t.Outdated, Author: author, Excerpt: excerpt})
			}
		}
		if !p.Fix.Conflicts && !p.Fix.Checks && p.Fix.Threads == "" {
			p.BlockedReason = fix.ReasonNothingToFix
		}
	}
	fingerprint, _ := json.Marshal(struct {
		Kind     string
		Budgets  config.Budgets
		Version  string
		Identity string
	}{KindFix, cfg.Budgets, selected.Version, reader.CacheIdentity()})
	digest := sha256.Sum256(fingerprint)
	p.ConfigDigest = hex.EncodeToString(digest[:])
	p.account = accountOf(reader)
	return p, list.Version(), nil
}

// fixThreads reads the unresolved review threads a fix of the pull request
// addresses (fix.SelectThreads), but only on a pull request the signed-in
// account opened: replying "Addressed in" on reviewers' threads and resolving
// them is its author's to do. On another pull request there are none. Their
// authors' push access is read with reader, once per author.
func (l *Local) fixThreads(ctx context.Context, reader fix.Reader, repository github.Repository, number int) (fix.Selection, error) {
	list, err := l.Client.UnresolvedThreads(ctx, repository, number)
	if err != nil {
		return fix.Selection{}, err
	}
	if !list.ViewerDidAuthor {
		return fix.Selection{}, nil
	}
	prefs, err := l.Registry.Preferences(ctx)
	if err != nil {
		return fix.Selection{}, err
	}
	only, logins := prefs.FixBotPolicy()
	selection, err := fix.SelectThreads(ctx, list, fix.CollaboratorPushAccess(reader, repository), fix.BotPolicy{Only: only, Logins: logins})
	if err != nil {
		if ctx.Err() != nil {
			return fix.Selection{}, ctx.Err()
		}
		return fix.Selection{}, errors.New("review comment authors' permission evidence unavailable")
	}
	return selection, nil
}

// executeFix rechecks a confirmed fix against GitHub, reads the failing
// checks' output and logs and the review threads, and runs the fix
// (fix.Run). Progress carries the phase, the agent's usage once it has run,
// the pushed commit and what became of each review thread.
func (l *Local) executeFix(ctx context.Context, p Prepared, progress func(Progress)) (*float64, error) {
	c, e := l.clone(ctx, p.Clone)
	if e != nil {
		return nil, e
	}
	cfg, network, e := l.resolveFix(ctx)
	if e != nil {
		return nil, e
	}
	repository, e := github.ParseRepository(c.Repository)
	if e != nil {
		return nil, e
	}
	var manager *githubauth.Manager
	if token, _ := cfg.ExplicitGitHubTokenSource(repository.Host); repository.Host == config.GitHubHost && token == "" {
		manager = config.GitHubAuth
		var cancel context.CancelFunc
		ctx, cancel = manager.IdentityContext(ctx)
		defer cancel()
	}
	var connection connectionStatus
	if manager != nil {
		connection = manager
	}
	workflows := workflowAccess(ctx, connection)
	if e := l.confirmed(ctx, p); e != nil {
		return nil, e
	}
	backends := l.Backends
	if backends.Claude == nil {
		backends = generate.DefaultBackendsFor(cfg)
	}
	selected, e := generate.SelectDesktop(ctx, cfg.Backend, cfg.Model, backends, io.Discard)
	if e != nil {
		return nil, e
	}
	fixer, ok := selected.Backend.(agent.Fixer)
	if !ok || !fix.Supported(selected.Backend.Name()) {
		return nil, &fix.Error{Reason: fix.ReasonUnsupportedBackend, Err: errors.New(selected.Backend.Name() + " cannot fix pull requests; choose Claude Code or Codex as the agent for fixes in Settings")}
	}
	progress(Progress{Phase: "preparing", Backend: selected.Backend.Name(), Model: selected.Model})
	reader, e := l.Client.REST(ctx, repository)
	if e != nil {
		return nil, e
	}
	pr, e := fix.ReadPullRequest(ctx, reader, repository, p.PR)
	if e != nil {
		return nil, e
	}
	var evidence []fix.Check
	if p.Fix.Checks {
		progress(Progress{Phase: "reading checks"})
		checks, err := fix.FailingChecks(ctx, reader, repository, p.HeadSHA)
		if err != nil {
			return nil, err
		}
		evidence = fix.Logs(ctx, reader, repository, checks)
	}
	var threads []fix.Thread
	var reviews []fix.Review
	if p.Fix.Threads != "" {
		progress(Progress{Phase: "reading review comments"})
		selection, err := l.fixThreads(ctx, reader, repository, p.PR)
		if err != nil {
			return nil, err
		}
		// The agent gets exactly the threads and reviews the fix was started for.
		threads, reviews = selection.Threads, selection.Reviews
		if fix.Digest(threads, reviews...) != p.Fix.Threads {
			return nil, &fix.Error{Reason: fix.ReasonThreadsChanged, Err: errors.New("the review comments changed since the fix was started; start it again")}
		}
	}
	var conversation *fix.ChatContext
	if p.Fix.ChatDigest != "" && p.FixChat != nil {
		progress(Progress{Phase: "reading the conversation"})
		chat, _, reason, err := fixChat(ctx, c, p.PR, *p.FixChat)
		if err != nil {
			return nil, err
		}
		// The agent gets exactly the conversation that was confirmed.
		if reason != "" || fix.ChatDigest(chat) != p.Fix.ChatDigest {
			return nil, &fix.Error{Reason: fix.ReasonChatChanged, Err: errors.New("the conversation changed since the fix was confirmed; confirm it again")}
		}
		conversation = &chat
	}
	var transcript func(agent.TranscriptEntry)
	hasTranscript := false
	if target, ok := transcriptTargetOf(ctx); ok {
		if writer, err := openTranscript(target.Dir, target.JobID); err == nil {
			defer writer.Close()
			transcript, hasTranscript = func(entry agent.TranscriptEntry) { writer.Add(ctx, entry) }, true
		}
	}
	// A remote using an earlier name pushes to whatever GitHub forwards it to
	// now: one no longer forwarded to the repository stops naming it, and one
	// GitHub does not confirm, which a repository the token cannot see may
	// have taken, is not pushed through.
	unconfirmed, e := l.Registry.RecheckAliases(ctx, c.Repository, l.Client.CurrentName)
	if e != nil {
		return nil, e
	}
	if len(unconfirmed) > 0 {
		return nil, &fix.Error{Reason: fix.ReasonNoRemote, Err: fmt.Errorf("GitHub did not confirm that %s still leads to %s; point the clone's remote at %s", strings.Join(unconfirmed, ", "), c.Repository, c.Repository)}
	}
	// A failed read must not silently run the built-in prompt in place of the
	// one the user chose.
	overrides, _, e := l.Registry.ResolvePrompts(ctx, c.Repository)
	if e != nil {
		return nil, fmt.Errorf("resolving the prompts: %w", e)
	}
	list := pricing.Active()
	fixID := id()
	out, err := fix.Run(ctx, fix.Options{ID: fixID, Clone: c.Path, Repository: repository, Number: p.PR, Title: pr.Title,
		HeadRef: p.Fix.HeadRef, HeadSHA: p.HeadSHA, BaseRef: p.Fix.BaseRef, Conflicts: p.Fix.Conflicts, Checks: p.Fix.Checks, Evidence: evidence,
		Threads: threads, Reviews: reviews, Chat: conversation, Replies: l.Client, Agent: fixer, Backend: selected.Backend.Name(), Model: selected.Model, MaxCalls: cfg.Budgets.MaxCalls, MaxTokens: cfg.Budgets.MaxTokens,
		WallClock: time.Duration(cfg.Budgets.RunTimeout), Directory: l.FixDirectory, Env: cfg.AgentEnviron(), Network: network, AllowWorkflows: workflows, Transcript: transcript, Prompts: overrides, Logger: jobLogger(ctx, l.Log, p),
		Progress: func(phase string) { progress(Progress{Phase: phase, HasTranscript: hasTranscript}) }})
	report := Progress{Phase: "finishing", HasTranscript: hasTranscript}
	var cost *float64
	if out.Agent != nil {
		accounting := &agent.Accounting{}
		accounting.Add(*out.Agent, err != nil)
		report.Calls, report.Tokens = out.Agent.Calls, out.Agent.Tokens
		cost, report.CostReason = list.BackendAccountingCost(selected.Backend.Name(), accounting)
		report.Accounting = accounting
	}
	// The summary and the provider's model names are the model's words:
	// secrets are masked before they are stored or shown.
	if redactor, rerr := bundle.NewRedactor(); rerr == nil {
		report.Summary, _, rerr = redactor.RedactString(ctx, out.Summary)
		if report.Accounting != nil {
			for i := range report.Accounting.Attempts {
				if rerr == nil {
					report.Accounting.Attempts[i].Model, _, rerr = redactor.RedactString(ctx, report.Accounting.Attempts[i].Model)
				}
			}
		}
		if rerr != nil {
			report.Summary = ""
			report.Accounting.ClearStrings()
		}
	} else {
		report.Accounting.ClearStrings()
	}
	report.Threads = out.Threads
	if out.Commit != "" {
		l.recordFixCommit(repository, out, selected.Backend.Name(), fixID)
		report.Commit = out.Commit
		report.CommitURL = "https://" + repository.Host + "/" + url.PathEscape(repository.Owner) + "/" + url.PathEscape(repository.Name) + "/commit/" + out.Commit
	}
	progress(report)
	return cost, err
}

// fixVendors are the session stores of the backends that fix.
var fixVendors = map[string]vendors.Slug{agent.BackendClaude: vendors.ClaudeCode, agent.BackendCodex: vendors.Codex}

// recordFixCommit records the commit a fix pushed as made by its agent's
// session, as a Git hook records an agent's own commit, so the pull request
// links the session to it (locallink's commit_ref). baum made the commit, so
// no hook saw the agent among its ancestors. A run that reported no session,
// or a failed write, leaves the commit unlinked: it is logged, and the fix
// stands.
func (l *Local) recordFixCommit(repository github.Repository, out fix.Outcome, backend, fixID string) {
	vendor, ok := fixVendors[backend]
	if l.Attributions == nil || out.Agent == nil || out.Agent.SessionID == "" || !ok {
		return
	}
	err := l.Attributions.Record([]commitattribution.Observation{{
		Repository: repository.String(), CommitSHA: out.Commit, Agent: vendor.String(), SessionID: out.Agent.SessionID,
		Kind: commitattribution.Commit, EventID: "fix:" + fixID, At: time.Now(),
	}})
	if err != nil && l.Log != nil {
		l.Log.Warn("the fix's commit is not linked to its agent's session", "error", err)
	}
}

// connectionStatus is the saved GitHub connection's status
// (githubauth.Manager).
type connectionStatus interface {
	Status(context.Context) (githubauth.Status, error)
}

// workflowAccess reports whether a fix may push workflow and action changes
// whatever was in its prompt (fix.Options.AllowWorkflows): unless the saved
// GitHub connection the fix reads GitHub with is known to lack workflow
// access. Without a saved connection (an explicit token, whose scopes are
// unknown) they are allowed; a status it cannot read refuses them.
func workflowAccess(ctx context.Context, connection connectionStatus) bool {
	if connection == nil {
		return true
	}
	status, err := connection.Status(ctx)
	if err != nil {
		// The saved connection is there but unreadable: refuse rather than
		// take its access for unknown.
		return false
	}
	if status.State != "connected" {
		return true
	}
	return status.Workflow
}
