// Command unitcontexteval writes tile reviews of real pull requests with and
// without the review unit context (assemble.UnitContext), so the two can be
// read side by side on the desktop app's review page. It is developer
// tooling, not part of the baum binary; see README.md.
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
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/agent/orchestrate"
	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/appdb"
	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/config"
	"github.com/baum-ai/baum/internal/discovery"
	"github.com/baum-ai/baum/internal/generate"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/internal/integrations/linear"
	"github.com/baum-ai/baum/internal/pricing"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/reviewindex"
	"github.com/baum-ai/baum/internal/store"
)

// machine names the dataset's one machine.
const machine = "local"

type settings struct {
	cases, clone, db, out, linear, model string
	numbers                              []int
	maxCost                              float64
	withOnly, staged                     bool
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "unitcontexteval:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	var s settings
	fs := flag.NewFlagSet("unitcontexteval", flag.ContinueOnError)
	fs.StringVar(&s.cases, "cases", "", "the session scoper's labelled set (JSON): each pull request's unit is the expected unit holding it")
	fs.StringVar(&s.clone, "clone", "", "a clone of the set's repository whose review store holds the pull requests' reviews")
	fs.StringVar(&s.db, "db", "", "the app's database, opened read-only (default: this computer's)")
	fs.StringVar(&s.out, "out", "", "an empty directory for the dataset")
	fs.StringVar(&s.linear, "linear", "", "Linear issues by key (JSON), read in place of a Linear connection; empty reads none")
	fs.StringVar(&s.model, "model", "", "the Claude Code model; empty is its own")
	fs.Float64Var(&s.maxCost, "max-cost-usd", 10, "stop starting reviews once the priced cost reaches this")
	fs.BoolVar(&s.withOnly, "with-only", false, "write only the review with the unit context, as version 1 (to try a prompt change that only that review reads)")
	fs.BoolVar(&s.staged, "staged", false, "write staged reviews (baum.review/1, the default with tile reviews off) instead of tile reviews")
	numbers := fs.String("prs", "", "pull request numbers, comma-separated")
	if err := fs.Parse(args); err != nil {
		return err
	}
	for _, n := range strings.Split(*numbers, ",") {
		number, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil {
			return fmt.Errorf("-prs: %w", err)
		}
		s.numbers = append(s.numbers, number)
	}
	if s.cases == "" || s.clone == "" || s.out == "" || len(s.numbers) == 0 {
		return errors.New("needs -cases, -clone, -out and -prs")
	}
	return evaluate(ctx, s)
}

// labelledSet is the part of the session scoper's labelled set this reads.
type labelledSet struct {
	Repository string `json:"repository"`
	Cases      []struct {
		Expected []struct {
			Title        string            `json:"title"`
			Kind         reviewgroups.Kind `json:"kind"`
			Intent       string            `json:"intent"`
			PullRequests []int             `json:"pull_requests"`
		} `json:"expected"`
	} `json:"cases"`
}

// unitOf is the expected unit of two or more pull requests holding number.
func (l labelledSet) unitOf(number int) (reviewgroups.Unit, bool) {
	for _, c := range l.Cases {
		for _, u := range c.Expected {
			if len(u.PullRequests) < reviewgroups.MinMembers || !slices.Contains(u.PullRequests, number) {
				continue
			}
			unit := reviewgroups.Unit{ID: strconv.Itoa(number), Repository: l.Repository, Kind: u.Kind, Title: u.Title, Intent: u.Intent}
			for _, n := range u.PullRequests {
				unit.Members = append(unit.Members, reviewgroups.Member{Ref: reviewgroups.PullRequestRef(n)})
			}
			return unit, true
		}
	}
	return reviewgroups.Unit{}, false
}

func evaluate(ctx context.Context, s settings) error {
	raw, err := os.ReadFile(s.cases)
	if err != nil {
		return err
	}
	var set labelledSet
	if err := json.Unmarshal(raw, &set); err != nil {
		return err
	}
	repository, err := github.ParseRepository(set.Repository)
	if err != nil {
		return err
	}
	if s.db == "" {
		if s.db, err = appdb.Path(); err != nil {
			return err
		}
	}
	issues := fixtureIssues{}
	if s.linear != "" {
		raw, err := os.ReadFile(s.linear)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &issues); err != nil {
			return fmt.Errorf("%s: %w", s.linear, err)
		}
	}
	clone, err := gitlocal.Open(ctx, s.clone, gitlocal.Options{})
	if err != nil {
		return err
	}
	defer func() { _ = clone.Close() }()
	saved, err := store.Open(clone.CommonDir(), "", false)
	if err != nil {
		return err
	}
	db, err := appdb.Open(s.db, true)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := os.MkdirAll(filepath.Join(s.out, "work"), 0o700); err != nil {
		return err
	}
	written, err := store.Open("", filepath.Join(s.out, "work", "store"), true)
	if err != nil {
		return err
	}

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
	pulls := &localPulls{db: db, clone: clone, saved: saved, repository: set.Repository}

	var spent float64
	var reviewed []int
	for _, number := range s.numbers {
		unit, ok := set.unitOf(number)
		if !ok {
			return fmt.Errorf("#%d is in no unit of two or more pull requests in the set", number)
		}
		var previous store.Version
		kinds := []bool{false, true}
		if s.withOnly {
			kinds = []bool{true}
		}
		for i, withUnit := range kinds {
			if s.maxCost > 0 && spent >= s.maxCost {
				fmt.Fprintf(os.Stderr, "#%d: not run, the run spent $%.2f of $%.2f\n", number, spent, s.maxCost)
				break
			}
			o := generate.Options{
				PriceList: prices, Request: assemble.Request{Repository: repository, Number: number, Limits: assemble.LimitsFrom(caps)},
				Assembler: &assemble.Assembler{GitHub: pulls, Git: clone, Sessions: assemble.LocalSessions{Dir: clone.Dir(), Warn: io.Discard, Repo: clone}, Warn: os.Stderr},
				Backend:   selected.Backend, BackendVersion: selected.Version, Model: selected.Model,
				Budgets: agent.Budgets{WallClock: time.Duration(cfg.Budgets.ReviewTimeout), MaxCalls: cfg.Budgets.MaxCalls, MaxTokens: cfg.Budgets.MaxTokens,
					MaxProviderAttempts: 3, MaxRepairAttempts: 2},
				PassTimeout: time.Duration(cfg.Budgets.PassTimeout),
			}
			label := "without"
			var overviewInput string
			if s.staged {
				o.Staged = true
			} else {
				o.V2 = &generate.V2{Clone: s.clone, PreviousVersion: i, Record: func(c orchestrate.Call) {
					if c.Level == orchestrate.LevelOverview {
						overviewInput = c.Input
					}
				}}
			}
			if withUnit {
				label = "with"
				unitContext := &assemble.UnitContext{Units: unitsOf{number: unit}, Index: pulls.index, Read: pulls.read, Linear: linear.NewSource(issues), Warn: os.Stderr}
				o.Unit = func(ctx context.Context, b *bundle.Bundle) string {
					text := unitContext.Text(ctx, set.Repository, b)
					if s.staged {
						// A staged review's outline reads the context as it is.
						overviewInput = text
					}
					return text
				}
			}
			result, err := generate.Run(ctx, o)
			cost := prices.BackendOutcomeCost(selected.Backend.Name(), result.Outcome.Model, result.Outcome)
			if cost != nil {
				spent += *cost
			}
			if err != nil {
				return fmt.Errorf("#%d %s the unit context: %w", number, label, err)
			}
			v := store.Version{Metadata: result.Metadata, Document: result.Document, Attachments: result.Attachments}
			v.Metadata.Version = i + 1
			if s.staged {
				// A staged review is written as version 1, with no previous
				// version to revise; it is stored as the next one.
				if v.Document, err = numbered(v.Document, i+1); err != nil {
					return fmt.Errorf("#%d %s: %w", number, label, err)
				}
			}
			if err := written.Put(ctx, store.Key{Repository: set.Repository, Number: number}, previous, v); err != nil {
				return fmt.Errorf("#%d %s: %w", number, label, err)
			}
			previous = v
			inputs := filepath.Join(s.out, "work", fmt.Sprintf("%d-%s.overview-input.txt", number, label))
			if err := os.WriteFile(inputs, []byte(overviewInput), 0o600); err != nil {
				return err
			}
			priced := "unpriced"
			if cost != nil {
				priced = fmt.Sprintf("$%.2f", *cost)
			}
			fmt.Printf("#%d v%d %s the unit context: %s, %d calls, %.0fs\n", number, i+1, label, priced, result.Outcome.Calls, result.Elapsed.Seconds())
		}
		if previous.Metadata.Version > 0 {
			reviewed = append(reviewed, number)
		}
	}
	fmt.Printf("spent $%.2f\n", spent)
	return writeDataset(ctx, s.out, set.Repository, reviewed, written, db, versionCount(s.withOnly))
}

// writeDataset lays the reviews out as the real-reviews fixture reads a
// dataset (oss/app/README.md, "Real reviews"): the store, an index of the
// pull requests and an app database holding only their rows. The mirror of
// the repository is the caller's to add.
func writeDataset(ctx context.Context, out, repository string, numbers []int, written *store.Store, db *sql.DB, versions int) error {
	slug := strings.ReplaceAll(repository, "/", "-")
	for _, dir := range []string{filepath.Join(out, "reviews", machine), filepath.Join(out, "index"), filepath.Join(out, "state", machine)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	var lines []string
	for _, n := range numbers {
		line, _ := json.Marshal(map[string]any{"repository": repository, "number": n, "split": "", "review_versions": map[string]int{machine: versions}})
		lines = append(lines, string(line))
	}
	if err := os.WriteFile(filepath.Join(out, "index", "pulls.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "index", "cases.jsonl"), nil, 0o600); err != nil {
		return err
	}
	// The written store is copied whole, with VACUUM INTO, so no WAL is left
	// behind.
	target := filepath.Join(out, "reviews", machine, slug+".versions.sqlite")
	_ = os.Remove(target)
	source, err := sql.Open("sqlite", filepath.Join(out, "work", "store", "versions.sqlite"))
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	if _, err := source.ExecContext(ctx, `VACUUM INTO ?`, target); err != nil {
		return fmt.Errorf("copying the store: %w", err)
	}
	state, err := sql.Open("sqlite", filepath.Join(out, "state", machine, "app.sqlite"))
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	if _, err := state.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS pull_request(repository TEXT, number INTEGER, title TEXT, state TEXT, draft INTEGER, author TEXT, bot INTEGER, head_ref TEXT, base_ref TEXT, updated_at INTEGER)`); err != nil {
		return err
	}
	for _, n := range numbers {
		var title, prState, author, head, base string
		var draft, bot int
		var updated int64
		if err := db.QueryRowContext(ctx, `SELECT title, state, draft, author, bot, head_ref, base_ref, updated_at FROM pull_request WHERE repository=? AND number=?`, repository, n).
			Scan(&title, &prState, &draft, &author, &bot, &head, &base, &updated); err != nil {
			return fmt.Errorf("#%d in the app's database: %w", n, err)
		}
		if _, err := state.ExecContext(ctx, `INSERT INTO pull_request VALUES(?,?,?,?,?,?,?,?,?,?)`, repository, n, title, prState, draft, author, bot, head, base, updated); err != nil {
			return err
		}
	}
	return nil
}

// unitsOf is each pull request's one unit.
type unitsOf map[int]reviewgroups.Unit

func (u unitsOf) UnitsOfPullRequest(_ context.Context, _ string, number int) ([]reviewgroups.Unit, error) {
	if unit, ok := u[number]; ok {
		return []reviewgroups.Unit{unit}, nil
	}
	return nil, nil
}

// fixtureIssues reads Linear issues from a file, by upper-case key.
type fixtureIssues map[string]linear.Issue

func (f fixtureIssues) ReadIssues(_ context.Context, keys []string) map[string]linear.Issue {
	out := map[string]linear.Issue{}
	for _, key := range keys {
		if issue, ok := f[strings.ToUpper(key)]; ok {
			out[strings.ToUpper(key)] = issue
		}
	}
	return out
}

// localPulls is assemble.GitHub and the review index over local data: a pull
// request's header from the app's database, at the head and base its latest
// saved review read, its commits from the clone, and its latest saved review
// from the clone's store. Checks, conversation and threads are left out.
type localPulls struct {
	db         *sql.DB
	clone      *gitlocal.Repo
	saved      *store.Store
	repository string
}

func (p *localPulls) header(ctx context.Context, number int) (bundle.PullRequest, error) {
	pr := bundle.PullRequest{Number: number, RequestedReviewers: []string{}}
	var merged bool
	err := p.db.QueryRowContext(ctx, `SELECT title, body, state, draft, author, bot, head_ref, base_ref, merged_at IS NOT NULL
		FROM pull_request WHERE repository=? AND number=?`, p.repository, number).
		Scan(&pr.Title, &pr.Body, &pr.State, &pr.Draft, &pr.AuthorLogin, &pr.AuthorBot, &pr.HeadRef, &pr.BaseRef, &merged)
	if err != nil {
		return pr, fmt.Errorf("#%d in the app's database: %w", number, err)
	}
	if merged {
		pr.State = "merged"
	}
	return pr, nil
}

func (p *localPulls) Fetch(ctx context.Context, repo github.Repository, number int, _ github.FetchOptions) (github.Evidence, error) {
	latest, err := p.saved.Latest(ctx, store.Key{Repository: p.repository, Number: number})
	if err != nil {
		return github.Evidence{}, fmt.Errorf("#%d has no saved review to take its head from: %w", number, err)
	}
	pr, err := p.header(ctx, number)
	if err != nil {
		return github.Evidence{}, err
	}
	pr.HeadSHA, pr.BaseSHA = latest.Metadata.Head, latest.Metadata.Base
	commits, err := p.clone.Commits(ctx, pr.BaseSHA, pr.HeadSHA)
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

// index lists every pull request of the app's database for the repository,
// with the latest saved review the clone holds.
func (p *localPulls) index(ctx context.Context) (reviewindex.Snapshot, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT number FROM pull_request WHERE repository=?`, p.repository)
	if err != nil {
		return reviewindex.Snapshot{}, err
	}
	var numbers []int
	for rows.Next() {
		var n int
		if err := rows.Scan(&n); err != nil {
			_ = rows.Close()
			return reviewindex.Snapshot{}, err
		}
		numbers = append(numbers, n)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return reviewindex.Snapshot{}, err
	}
	var out reviewindex.Snapshot
	for _, n := range numbers {
		pr, err := p.header(ctx, n)
		if err != nil {
			return out, err
		}
		e := reviewindex.Entry{CloneID: machine, PullRequest: discovery.PullRequest{Repository: p.repository, Number: n, Title: pr.Title,
			State: strings.ToUpper(pr.State), Draft: pr.Draft, HeadRef: pr.HeadRef}}
		if latest, err := p.saved.Latest(ctx, store.Key{Repository: p.repository, Number: n}); err == nil {
			e.Latest = &latest.Metadata
		}
		out.Entries = append(out.Entries, e)
	}
	return out, nil
}

func (p *localPulls) read(ctx context.Context, _ string, number int) (store.Version, error) {
	return p.saved.Latest(ctx, store.Key{Repository: p.repository, Number: number})
}

// versionCount is how many versions each pull request gets.
func versionCount(withOnly bool) int {
	if withOnly {
		return 1
	}
	return 2
}

// numbered is a baum.review/1 document with its review.version set to n.
func numbered(document []byte, n int) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(document, &doc); err != nil {
		return nil, err
	}
	var identity map[string]json.RawMessage
	if err := json.Unmarshal(doc["review"], &identity); err != nil {
		return nil, err
	}
	identity["version"] = json.RawMessage(strconv.Itoa(n))
	raw, err := json.Marshal(identity)
	if err != nil {
		return nil, err
	}
	doc["review"] = raw
	return json.Marshal(doc)
}
