package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/orchestrate"
	"github.com/baum-ai/baum/agent/prompt"
	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/decisionlog"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/pricing"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
)

// reviewSettings are the flags of the review subcommand.
type reviewSettings struct {
	cases, clone, db, out, promptFile, model string
	units                                    []string
	maxCost                                  float64
	allowStale                               bool
}

// runReview writes the unit reviews of the labelled set's multi-PR units, as
// the composer writes them (generate.Run with a Group), beside their members'
// saved reviews, as pull request review attempts `prompt-eval view` opens.
// Every input is local: the members' reviews come from the clone's review
// store, their code from the clone at the heads those reviews read, their
// titles and descriptions from the app's database, and the unit's evidence
// from its sessions. Nothing is read from GitHub, and checks and
// conversation are left out.
func runReview(ctx context.Context, args []string) error {
	var s reviewSettings
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.StringVar(&s.cases, "cases", "", "the labelled set (JSON)")
	fs.StringVar(&s.clone, "clone", "", "a clone of the set's repository whose review store holds the members' reviews")
	fs.StringVar(&s.db, "db", "", "the app's database, opened read-only (default: this computer's)")
	fs.StringVar(&s.out, "out", "", "an empty directory for the run")
	fs.StringVar(&s.promptFile, "prompt", "", "a candidate unit text (review-group) instead of the built-in one")
	fs.StringVar(&s.model, "model", "", "the Claude Code model; empty is its own")
	fs.BoolVar(&s.allowStale, "allow-stale", false, "review a unit whose members' saved reviews are of an older head")
	fs.Float64Var(&s.maxCost, "max-cost-usd", 15, "stop starting units once the priced cost reaches this")
	units := fs.String("units", "", "case IDs, comma-separated; each case's units with two or more pull requests, or one beside commits, are reviewed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if s.cases == "" || s.clone == "" || s.out == "" || *units == "" {
		return errors.New("review needs -cases, -clone, -out and -units")
	}
	s.units = strings.Split(*units, ",")
	return review(ctx, s)
}

func review(ctx context.Context, s reviewSettings) error {
	set, err := loadSet(s.cases)
	if err != nil {
		return err
	}
	var overrides prompt.Overrides
	if s.promptFile != "" {
		text, err := os.ReadFile(s.promptFile)
		if err != nil {
			return err
		}
		if err := prompt.Validate(prompt.IDReviewGroup, string(text)); err != nil {
			return fmt.Errorf("%s: %w", s.promptFile, err)
		}
		overrides = prompt.Overrides{prompt.IDReviewGroup: string(text)}
	}
	if s.db == "" {
		if s.db, err = appdb.Path(); err != nil {
			return err
		}
	}
	for _, dir := range []string{"captures", "attempts"} {
		if err := os.MkdirAll(filepath.Join(s.out, dir), 0o700); err != nil {
			return err
		}
	}
	repository, err := github.ParseRepository(set.Repository)
	if err != nil {
		return err
	}
	clone, err := gitlocal.Open(ctx, s.clone, gitlocal.Options{})
	if err != nil {
		return err
	}
	defer func() { _ = clone.Close() }()
	versions, err := store.Open(clone.CommonDir(), "", false)
	if err != nil {
		return err
	}
	decisions, err := decisionlog.Open(s.db, decisionlog.OpenOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = decisions.Close() }()
	db, err := appdb.Open(s.db, true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	cfg := config.Default()
	cfg.Backend, cfg.Model = config.BackendClaude, s.model
	caps, err := cfg.EffectiveCaps()
	if err != nil {
		return err
	}
	selected, err := generate.SelectDesktop(ctx, cfg.Backend, cfg.Model, generate.DefaultBackendsFor(cfg), io.Discard)
	if err != nil {
		return err
	}
	prices := pricing.Active()
	sessions := &decisionlog.SessionSource{Store: decisions}

	var spent float64
	var results []unitResult
	for _, id := range s.units {
		i := slices.IndexFunc(set.Cases, func(c labelledCase) bool { return c.ID == strings.TrimSpace(id) })
		if i < 0 {
			return fmt.Errorf("no case %q in the set", id)
		}
		c := set.Cases[i]
		for n, u := range c.Expected {
			if len(u.PullRequests) < reviewgroups.MinMembers {
				continue
			}
			if s.maxCost > 0 && spent >= s.maxCost {
				fmt.Fprintf(os.Stderr, "%s: not run, the run spent $%.2f of $%.2f\n", c.ID, spent, s.maxCost)
				continue
			}
			name := c.ID
			if n > 0 {
				name += "-" + strconv.Itoa(n+1)
			}
			r := reviewUnit(ctx, unitRun{name: name, repository: repository, unit: u, clone: clone, versions: versions, db: db,
				sessions: sessions, caps: caps, cfg: cfg, selected: selected, prices: prices, overrides: overrides, out: s.out, allowStale: s.allowStale})
			if r.CostUSD != nil {
				spent += *r.CostUSD
			}
			fmt.Println(r.line())
			results = append(results, r)
		}
	}
	data, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	fmt.Printf("spent $%.2f; open an attempt with tools/prompt-eval/prompt-eval view %s/attempts/<file>\n", spent, s.out)
	return os.WriteFile(filepath.Join(s.out, "summary.json"), append(data, '\n'), 0o600)
}

type unitRun struct {
	name       string
	repository github.Repository
	unit       expectedUnit
	clone      *gitlocal.Repo
	versions   *store.Store
	db         *sql.DB
	sessions   reviewgroups.Source
	caps       map[string]int
	cfg        config.Config
	selected   generate.Selected
	prices     *pricing.List
	overrides  prompt.Overrides
	out        string
	allowStale bool
}

// unitResult is one unit's line of summary.json: the unit review's size
// beside each member review's, in sections and words of prose.
type unitResult struct {
	Case          string     `json:"case"`
	Title         string     `json:"title"`
	Failure       string     `json:"failure,omitempty"`
	PromptVersion string     `json:"prompt_version,omitempty"`
	Model         string     `json:"model,omitempty"`
	Seconds       float64    `json:"seconds"`
	Calls         int        `json:"calls"`
	CostUSD       *float64   `json:"cost_usd"`
	Unit          reviewSize `json:"unit"`
	// Reused are the unit's sections taken by reference from a member's
	// review; Written counts the sections the model wrote.
	Reused  []string `json:"reused_sections"`
	Written int      `json:"written_sections"`
	// Pruned are reused sections that lost items a later rule rejects.
	Pruned  []string       `json:"pruned_sections,omitempty"`
	Members []memberResult `json:"members"`
}

type memberResult struct {
	Number int `json:"number"`
	reviewSize
	Schema string `json:"schema"`
	// Model and PromptVersion wrote the member's review: a review by an
	// older prompt is not the length the current one writes.
	Model         string `json:"model"`
	PromptVersion string `json:"prompt_version"`
	// Stale is a saved review of an older head than the pull request's
	// current one, whose description may describe code it did not read.
	Stale bool `json:"stale,omitempty"`
}

type reviewSize struct {
	Sections      int `json:"sections"`
	OverviewWords int `json:"overview_words"`
	Words         int `json:"words"`
}

func (r unitResult) line() string {
	var members []string
	for _, m := range r.Members {
		members = append(members, fmt.Sprintf("#%d %d sections %d words (%s)", m.Number, m.Sections, m.Words, m.PromptVersion))
	}
	if r.Failure != "" {
		return fmt.Sprintf("%s: failed: %s", r.Case, r.Failure)
	}
	cost := "unpriced"
	if r.CostUSD != nil {
		cost = fmt.Sprintf("$%.2f", *r.CostUSD)
	}
	return fmt.Sprintf("%s: unit %d sections (%d reused, %d pruned) %d words (overview %d); %s; %s, %d calls, %.0fs",
		r.Case, r.Unit.Sections, len(r.Reused), len(r.Pruned), r.Unit.Words, r.Unit.OverviewWords, strings.Join(members, ", "), cost, r.Calls, r.Seconds)
}

func reviewUnit(ctx context.Context, u unitRun) (r unitResult) {
	r = unitResult{Case: u.name, Title: u.unit.Title}
	if err := u.run(ctx, &r); err != nil {
		r.Failure = err.Error()
	}
	return r
}

func (u unitRun) run(ctx context.Context, r *unitResult) error {
	repository := u.repository.String()
	local := &localGitHub{repository: u.repository, db: u.db, clone: u.clone, pulls: map[int]store.Metadata{}}
	unit := reviewgroups.Unit{Repository: repository, Kind: u.unit.Kind, Title: u.unit.Title, Intent: u.unit.Intent}
	group := &generate.Group{Name: u.unit.Title, About: unit.About()}
	var reviews []reviewgroups.MemberReview
	var stale []string
	for _, number := range u.unit.PullRequests {
		latest, err := u.versions.Latest(ctx, store.Key{Repository: repository, Number: number})
		if err != nil {
			return fmt.Errorf("#%d has no saved review: %w", number, err)
		}
		local.pulls[number] = latest.Metadata
		var head string
		var merged bool
		err = u.db.QueryRowContext(ctx, `SELECT head_sha, merged_at IS NOT NULL FROM pull_request WHERE repository=? AND number=?`, repository, number).Scan(&head, &merged)
		// A merged member is done work, read as context, as the app's
		// review marks it.
		done := ""
		if err == nil && merged {
			done = reviewgroups.StateMerged
		}
		group.Members = append(group.Members, generate.GroupMember{Number: number, Head: latest.Metadata.Head, ReviewVersion: latest.Metadata.Version, Done: done,
			SavedIndex: reviewgroups.SavedIndex(latest.Document)})
		reviews = append(reviews, reviewgroups.MemberReview{Number: number, Head: latest.Metadata.Head, Version: latest.Metadata.Version, Document: latest.Document, Status: done})
		unit.Members = append(unit.Members, reviewgroups.Member{Ref: reviewgroups.PullRequestRef(number)})
		size := sizeOf(latest.Document)
		member := memberResult{Number: number, reviewSize: size, Schema: latest.Metadata.Schema, Model: latest.Metadata.Model, PromptVersion: latest.Metadata.PromptVersion}
		if err == nil && head != latest.Metadata.Head {
			member.Stale = true
			stale = append(stale, "#"+strconv.Itoa(number))
		}
		r.Members = append(r.Members, member)
	}
	if len(stale) > 0 && !u.allowStale {
		return fmt.Errorf("not run: the saved reviews of %s are of an older head than the pull request's; review them again, or pass -allow-stale", strings.Join(stale, ", "))
	}
	for _, id := range u.unit.Sessions {
		unit.Members = append(unit.Members, reviewgroups.Member{Ref: reviewgroups.SessionRef(id)})
	}
	unit.Members = append(unit.Members, commitMembers(u.unit.Commits)...)
	group.Commits = len(u.unit.Commits)
	var err error
	if group.MemberReviews, err = reviewgroups.MembersFile(reviews); err != nil {
		return err
	}
	if group.MemberSections, err = reviewgroups.MemberSections(reviews); err != nil {
		return err
	}
	gathered, err := u.sessions.Gather(ctx, unit)
	if err != nil {
		return err
	}
	group.Evidence = reviewgroups.EvidenceText(gathered.Evidence)
	if len(u.unit.Commits) > 0 {
		if share := (reviewgroups.MaxUnitEvidence - len(group.Evidence)) / len(u.unit.Commits); share > 0 {
			commits, err := assemble.CommitSource{Git: u.clone, Limit: share}.Gather(ctx, unit)
			if err != nil {
				return err
			}
			group.Evidence += reviewgroups.EvidenceText(commits.Evidence)
		}
	}

	assembler := &recordingAssembler{Assembler: &assemble.Assembler{GitHub: local, Git: u.clone,
		Sessions: assemble.LocalSessions{Dir: u.clone.Dir(), Warn: io.Discard, Repo: u.clone}, Warn: io.Discard}, bundles: map[int][]byte{}}
	bundlePath := filepath.Join(u.out, "captures", u.name+".bundle.json")
	limit := time.Duration(u.cfg.Budgets.ReviewTimeout)
	limit += time.Duration(min(len(group.Members)-1, 4)) * limit / 2
	result, err := generate.Run(ctx, generate.Options{
		Group: group, V2: &generate.V2{Prompts: prompt.V2UnitPrompts{Overrides: u.overrides}}, PriceList: u.prices,
		Assembler: assembler, Request: assemble.Request{Repository: u.repository, Limits: assemble.LimitsFrom(u.caps)},
		Backend: u.selected.Backend, BackendVersion: u.selected.Version, Model: u.selected.Model,
		Budgets:     agent.Budgets{WallClock: limit, MaxCalls: u.cfg.Budgets.MaxCalls, MaxTokens: u.cfg.Budgets.MaxTokens, MaxProviderAttempts: 3, MaxRepairAttempts: 2},
		PassTimeout: max(time.Duration(u.cfg.Budgets.PassTimeout), limit), BundleOut: bundlePath,
	})
	r.Seconds, r.Calls, r.Model = result.Elapsed.Seconds(), result.Outcome.Calls, result.Outcome.Model
	r.CostUSD = u.prices.BackendOutcomeCost(u.selected.Backend.Name(), result.Outcome.Model, result.Outcome)
	if err != nil {
		return err
	}
	r.PromptVersion = result.Metadata.PromptVersion
	r.Unit = sizeOf(result.Document)
	var reused []string
	if result.V2 != nil {
		for id, call := range result.V2.Generation.Sections {
			if call.Status == orchestrate.StatusReused {
				reused = append(reused, id)
			}
		}
		slices.Sort(reused)
	}
	r.Reused, r.Written = reused, r.Unit.Sections-len(reused)
	merged, err := os.ReadFile(bundlePath)
	if err != nil {
		return err
	}
	_ = os.Remove(bundlePath)
	label := result.Metadata.PromptVersion + "-" + result.Metadata.PromptDigest[:8]
	if err := writeAttempt(u.out, u.name, u.name+"__unit__"+label, merged, result.Metadata.PromptVersion, result.Metadata.PromptDigest, r.Model, result.Document, r.CostUSD); err != nil {
		return err
	}
	for i, number := range u.unit.PullRequests {
		capture := fmt.Sprintf("%s-pr%d", u.name, number)
		saved := local.pulls[number]
		if err := writeAttempt(u.out, capture, capture+"__member", assembler.bundles[number], saved.PromptVersion, "", saved.Model, reviews[i].Document, nil); err != nil {
			return err
		}
	}
	return nil
}

// writeAttempt writes a pull request review attempt and its capture, as
// tools/prompt-eval reads them.
func writeAttempt(out, capture, attempt string, bundleJSON []byte, version, digest, model string, document []byte, cost *float64) error {
	var pr struct {
		PullRequest struct {
			Number       int    `json:"number"`
			HeadSHA      string `json:"head_sha"`
			BaseSHA      string `json:"base_sha"`
			MergeBaseSHA string `json:"merge_base_sha"`
		} `json:"pull_request"`
		Repository string `json:"repository"`
	}
	if err := json.Unmarshal(bundleJSON, &pr); err != nil {
		return fmt.Errorf("%s: the bundle: %w", capture, err)
	}
	c := map[string]any{
		"id": capture,
		"input": map[string]any{"revision": map[string]any{
			"repository_id": "", "repository_full_name": pr.Repository, "number": pr.PullRequest.Number,
			"head_sha": pr.PullRequest.HeadSHA, "base_sha": pr.PullRequest.BaseSHA, "merge_base_sha": pr.PullRequest.MergeBaseSHA,
		}},
		"bundle": json.RawMessage(bundleJSON),
	}
	a := map[string]any{
		"capture": "captures/" + capture + ".json", "prompt": map[string]string{"version": version, "digest": digest},
		"model": map[string]string{"name": model}, "repeat": 1, "outcome": "completed", "estimated_cost_usd": cost,
		"document": json.RawMessage(document),
	}
	for path, v := range map[string]any{filepath.Join(out, "captures", capture+".json"): c, filepath.Join(out, "attempts", attempt+".json"): a} {
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		// Captures hold the repository's code and session evidence.
		if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// sizeOf measures what a person reads of a review: its sections, and the
// words of its prose (strings with a space, so IDs and paths are left out)
// in the overview text and in all of it.
func sizeOf(document []byte) reviewSize {
	var doc struct {
		Summary  any   `json:"summary"`
		Overview any   `json:"overview"`
		Context  any   `json:"context"`
		Sections []any `json:"sections"`
		Tiles    any   `json:"tiles"`
	}
	if json.Unmarshal(document, &doc) != nil {
		return reviewSize{}
	}
	// The overview is a baum.review/1 summary's text, or a tile review's
	// overview.
	overview := words(doc.Overview)
	if summary, ok := doc.Summary.(map[string]any); ok {
		overview += words(summary["text"])
	}
	return reviewSize{Sections: len(doc.Sections), OverviewWords: overview, Words: words(doc.Summary) + words(doc.Overview) + words(doc.Context) + words(doc.Sections) + words(doc.Tiles)}
}

func words(v any) int {
	switch v := v.(type) {
	case string:
		if strings.Contains(v, " ") {
			return len(strings.Fields(v))
		}
	case []any:
		n := 0
		for _, item := range v {
			n += words(item)
		}
		return n
	case map[string]any:
		n := 0
		for key, item := range v {
			// What the host fills in is not the model's prose.
			if !slices.Contains([]string{"derived", "index", "stats", "review", "risk_score"}, key) {
				n += words(item)
			}
		}
		return n
	}
	return 0
}

// commitMembers are commit members of the SHAs.
func commitMembers(shas []string) []reviewgroups.Member {
	var out []reviewgroups.Member
	for _, sha := range shas {
		out = append(out, reviewgroups.Member{Ref: reviewgroups.Ref{Type: reviewgroups.MemberCommit, ID: sha}})
	}
	return out
}

// recordingAssembler keeps each member's bundle for its attempt's capture.
type recordingAssembler struct {
	*assemble.Assembler
	mu      sync.Mutex
	bundles map[int][]byte
}

func (a *recordingAssembler) Assemble(ctx context.Context, req assemble.Request) (assemble.Result, error) {
	result, err := a.Assembler.Assemble(ctx, req)
	if err == nil {
		a.mu.Lock()
		a.bundles[req.Number] = result.JSON
		a.mu.Unlock()
	}
	return result, err
}

// localGitHub is assemble.GitHub over local data: a member's header from the
// app's database, at the head and base its saved review read, and its
// commits from the clone. Checks, conversation and threads are left out.
type localGitHub struct {
	repository github.Repository
	db         *sql.DB
	clone      *gitlocal.Repo
	pulls      map[int]store.Metadata
}

func (g *localGitHub) Fetch(ctx context.Context, repo github.Repository, number int, _ github.FetchOptions) (github.Evidence, error) {
	saved, ok := g.pulls[number]
	if !ok {
		return github.Evidence{}, fmt.Errorf("#%d is not a member: %w", number, github.ErrNotFound)
	}
	pr := bundle.PullRequest{Number: number, HeadSHA: saved.Head, BaseSHA: saved.Base, RequestedReviewers: []string{}}
	var merged bool
	err := g.db.QueryRowContext(ctx, `SELECT title, body, state, draft, author, bot, head_ref, base_ref, merged_at IS NOT NULL
		FROM pull_request WHERE repository=? AND number=?`, repo.String(), number).
		Scan(&pr.Title, &pr.Body, &pr.State, &pr.Draft, &pr.AuthorLogin, &pr.AuthorBot, &pr.HeadRef, &pr.BaseRef, &merged)
	if err != nil {
		return github.Evidence{}, fmt.Errorf("#%d in the app's database: %w", number, err)
	}
	if merged {
		pr.State = "merged"
	}
	commits, err := g.clone.Commits(ctx, saved.Base, saved.Head)
	if err != nil {
		return github.Evidence{}, err
	}
	for _, c := range commits {
		commit := bundle.Commit{SHA: c.OID, Subject: c.Subject, Parents: c.Parents}
		if at, err := time.Parse(time.RFC3339, c.CommittedAt); err == nil {
			commit.CommittedAt = &at
		}
		pr.Commits = append(pr.Commits, commit)
	}
	left := errors.New("not read by the evaluation")
	return github.Evidence{
		Host: repo.Host, Repository: repo.Owner + "/" + repo.Name, PullRequest: pr,
		Sources: bundle.Sources{github.SourcePullRequest: true, github.SourceCommits: true, github.SourceChecks: false, github.SourceComments: false,
			github.SourceReviews: false, github.SourceReviewThreads: false},
		Unavailable: map[string]error{github.SourceChecks: left, github.SourceComments: left, github.SourceReviews: left, github.SourceReviewThreads: left},
	}, nil
}
