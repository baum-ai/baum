// Package sessions finds the coding-agent sessions recorded for a repository
// on this machine and maps each into the normalised session.Graph.
//
// Native agent sessions (Claude Code, Codex, Cursor, OpenCode, Antigravity) are
// delegated to github.com/baum-ai/agentsessions; this package layers Entire git
// checkpoints, hardened gitlocal worktree discovery, agentdirs configuration
// roots, and workstats telemetry on top.
package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/baum-ai/agentsessions"
	"github.com/baum-ai/agentsessions/collector"
	"github.com/baum-ai/agentsessions/collector/model"
	"github.com/baum-ai/agentsessions/session"
	"github.com/baum-ai/agentsessions/vendors"

	"github.com/baum-ai/baum/internal/gitlocal"
	"github.com/baum-ai/baum/sessions/collector/entire"
)

// Re-exported types, constants, errors, and helpers from agentsessions so
// callers of github.com/baum-ai/baum/sessions keep a stable surface.
type (
	Options    = agentsessions.Options
	Session    = agentsessions.Session
	Failure    = agentsessions.Failure
	Reuse      = agentsessions.Reuse
	Inspection = agentsessions.Inspection
)

const (
	DefaultMapCacheBytes     = agentsessions.DefaultMapCacheBytes
	HeldMapCacheBytes        = agentsessions.HeldMapCacheBytes
	DefaultTailCacheBytes    = agentsessions.DefaultTailCacheBytes
	DefaultDecodeBudgetBytes = agentsessions.DefaultDecodeBudgetBytes
	BackgroundParallel       = agentsessions.BackgroundParallel
)

// GenerationRunMarker starts the prompt of every agent run baum itself starts
// to generate a review. Registered with agentsessions in init().
const GenerationRunMarker = "<!-- baum:generation-run -->"

// AppMessageLead is how a message the baum desktop app sends to a Claude Code
// or OpenCode session opens. Registered with prompttext in init().
const AppMessageLead = "Your user sent this from the baum desktop app, in place of typing it in this terminal:"

// ErrUnbalanced reports a tree whose mapper could not account for every
// record it read.
var ErrUnbalanced = agentsessions.ErrUnbalanced

// Entire is the source slug of sessions read from Entire checkpoints. It is a
// recorder rather than an agent, so vendors does not list it; Session.Vendor
// names the agent that ran.
const Entire vendors.Slug = "entire"

// Sources lists every source Load reads, in the order it reads them.
var Sources = []vendors.Slug{vendors.ClaudeCode, vendors.Codex, vendors.Cursor, vendors.OpenCode, vendors.Antigravity, Entire}

// ParseSource accepts a source slug as typed on the command line.
func ParseSource(name string) (vendors.Slug, error) {
	slug := vendors.Slug(name)
	if slices.Contains(Sources, slug) {
		return slug, nil
	}
	return "", fmt.Errorf("unknown vendor %q; use one of claude_code, codex, cursor, opencode, antigravity, entire", name)
}

func wantsSource(o Options, source vendors.Slug) bool {
	return len(o.Sources) == 0 || slices.Contains(o.Sources, source)
}

func wantsSessionID(o Options, id string) bool {
	return len(o.SessionIDs) == 0 || slices.Contains(o.SessionIDs, id)
}

// Root returns the top-level session of a graph, or nil.
func Root(graph *session.Graph) *session.Session { return agentsessions.Root(graph) }

// HasTranscript reports whether a graph records anything the agent did.
func HasTranscript(graph *session.Graph) bool { return agentsessions.HasTranscript(graph) }

// Fuller reports whether a is a better reading of a session than b.
func Fuller(a, b Session) bool { return agentsessions.Fuller(a, b) }

// IsGenerationRun reports whether graph is a generation run created by baum.
func IsGenerationRun(graph *session.Graph) bool { return agentsessions.IsGenerationRun(graph) }

// Map turns one discovered session into its graph using the shared cache.
func Map(s collector.Session) (*session.Graph, []string, error) { return agentsessions.Map(s) }

// Inspect reads and maps s without caching and with full shape survey.
func Inspect(s collector.Session) (Inspection, error) { return agentsessions.Inspect(s) }

// WithBackground marks ctx as a background pass with bounded decode parallelism.
func WithBackground(ctx context.Context) context.Context { return agentsessions.WithBackground(ctx) }

// HoldMappings temporarily raises the mapping cache limit during a multi-PR pass.
func HoldMappings() (release func()) { return agentsessions.HoldMappings() }

// SetMapCacheLimit changes the estimated memory of mapped graphs kept in cache.
func SetMapCacheLimit(limit int64) { agentsessions.SetMapCacheLimit(limit) }

// SetTailCacheLimit changes the estimated memory of decoded lines kept in cache.
func SetTailCacheLimit(limit int64) { agentsessions.SetTailCacheLimit(limit) }

// Report is what Load dropped along the way.
type Report struct {
	// Skipped are files discovery could not read.
	Skipped []model.SkippedFile
	// Failures are sessions that were found but did not map.
	Failures []Failure
	// EntireCommit is the checkpoint branch commit read, empty when the clone
	// has none (checkpoints held only in refs/entire/checkpoints/* leave it
	// empty).
	EntireCommit string
}

// Load returns every session recorded for the git repository containing dir,
// mapped and ordered by modification time.
func Load(ctx context.Context, dir string, opts Options) ([]Session, Report, error) {
	d, err := Discover(ctx, dir, opts)
	if err != nil {
		return nil, Report{}, err
	}
	return d.Load(ctx)
}

// Discovery is what Load finds before it reads any session: the clone's
// worktrees, the native session files recorded in them, and the Entire
// checkpoint store's branch commit and refs.
type Discovery struct {
	dir       string
	opts      Options
	worktrees []string
	native    *agentsessions.Discovery
	// entire describes the checkpoint store, whether or not Entire is read;
	// empty when the clone has none.
	entire string
	// stores is the checkpoint stores entire describes, held is whether
	// there are any, and storesErr why they could not be listed. Load and
	// Checkpoints read these rather than listing the refs again.
	stores    entire.Store
	held      bool
	storesErr error
	// repo, when set, is the clone whose private repository checkpoints are
	// read in (ShareRepo).
	repo *gitlocal.Repo
}

// Discover finds what Load would read for the repository containing dir.
func Discover(ctx context.Context, dir string, opts Options) (*Discovery, error) {
	d := &Discovery{dir: dir, opts: opts}
	nativeOpts := opts
	if opts.Worktrees != nil {
		d.worktrees = slices.Clone(opts.Worktrees)
	} else {
		// Always pass a non-nil slice to agentsessions.Discover so it uses
		// gitlocal.Worktrees (hardened read environment) rather than spawning
		// its own git command.
		var worktrees []string
		if listed, err := gitlocal.Worktrees(ctx, dir); err == nil {
			for _, worktree := range listed {
				worktrees = append(worktrees, worktree.Path)
			}
		}
		if worktrees == nil {
			worktrees = []string{}
		}
		d.worktrees = worktrees
		nativeOpts.Worktrees = worktrees
	}
	native, err := agentsessions.Discover(ctx, dir, nativeOpts)
	if err != nil {
		return nil, err
	}
	d.native = native
	// The store is described even when Entire is not read: commit checkpoint
	// fallback reads the checkpoints commits name whatever the sources.
	if root, err := collector.RepoRoot(dir); err == nil {
		d.stores, d.held, d.storesErr = entire.Resolve(ctx, root)
		d.entire = entireState(d.stores, d.held, d.storesErr)
	}
	return d, nil
}

// ShareRepo has Load and Checkpoints read Entire checkpoints in repo's private
// repository instead of opening one of their own. repo must be a clone of the
// same repository, and stay open until they are done.
func (d *Discovery) ShareRepo(repo *gitlocal.Repo) { d.repo = repo }

// Checkpoints opens the checkpoints of the clone as Discover found them, for
// several lookups. It returns nil and no error when the clone has neither
// checkpoint refs nor a checkpoint branch. The caller closes it.
func (d *Discovery) Checkpoints(ctx context.Context) (*Checkpoints, error) {
	root, err := collector.RepoRoot(d.dir)
	if err != nil {
		return nil, err
	}
	store, ok, err := d.checkpointStore(ctx, root)
	if err != nil || !ok {
		return nil, err
	}
	return &Checkpoints{store: store}, nil
}

// checkpointStore opens the checkpoint stores Discover found in the clone at
// root; ok is false when it has none. The caller closes a store it got.
func (d *Discovery) checkpointStore(ctx context.Context, root string) (*checkpointStore, bool, error) {
	if d.storesErr != nil || !d.held {
		return nil, false, d.storesErr
	}
	store, err := newCheckpointStore(ctx, root, d.stores, d.repo)
	return store, err == nil, err
}

// entireState describes the clone's Entire checkpoint stores: the branch
// commit and every checkpoint ref, or why they could not be listed, so a
// different listing gives a different description.
func entireState(store entire.Store, ok bool, err error) string {
	switch {
	case err != nil:
		return "error: " + err.Error()
	case !ok:
		return ""
	}
	ids := make([]string, 0, len(store.Refs))
	for id := range store.Refs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var b strings.Builder
	b.WriteString(store.Branch)
	for _, id := range ids {
		fmt.Fprintf(&b, "\x00%s=%s", id, store.Refs[id])
	}
	return b.String()
}

// Worktrees are the clone's working trees git listed, empty when it could
// not list them.
func (d *Discovery) Worktrees() []string { return slices.Clone(d.worktrees) }

// Fingerprint describes everything Load would read: the native session
// discovery fingerprint combined with the Entire store's branch commit and refs.
func (d *Discovery) Fingerprint() (string, bool) {
	nativeFP, ok := d.native.Fingerprint()
	if !ok {
		return "", false
	}
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s\x00%q\x00", nativeFP, d.entire)
	return hex.EncodeToString(h.Sum(nil)), true
}

// Load maps the discovered sessions and reads the Entire checkpoints, as
// Load does.
func (d *Discovery) Load(ctx context.Context) ([]Session, Report, error) {
	return d.LoadReusing(ctx, nil)
}

// LoadReusing is Load, except that a session whose Key reuse accepts is not
// mapped and an Entire checkpoint is not read when what Load needs from it is
// already known.
func (d *Discovery) LoadReusing(ctx context.Context, reuse Reuse) ([]Session, Report, error) {
	opts := d.opts
	sessions, nativeReport, err := d.native.LoadReusing(ctx, reuse)
	report := Report{
		Skipped:  nativeReport.Skipped,
		Failures: nativeReport.Failures,
	}
	if err != nil {
		return nil, report, err
	}
	native := map[string]bool{}
	for _, s := range sessions {
		native[s.ID] = true
	}

	if wantsSource(opts, Entire) {
		root, err := collector.RepoRoot(d.dir)
		if err != nil {
			return nil, report, err
		}
		// A clone git cannot read still has its home-directory sessions, so a
		// checkpoint branch that cannot be listed is reported, not fatal.
		fromEntire, commit, failures, err := loadEntire(ctx, root, d, opts, native, reuse)
		if err != nil {
			failures = append(failures, Failure{Source: Entire, Path: root, Err: err})
		}
		report.EntireCommit = commit
		report.Failures = append(report.Failures, failures...)
		for _, s := range fromEntire {
			if wantsSessionID(opts, s.ID) {
				sessions = append(sessions, s)
			}
		}
	}

	slices.SortStableFunc(sessions, func(a, b Session) int {
		if c := a.ModifiedAt.Compare(b.ModifiedAt); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.Source), string(b.Source)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return sessions, report, nil
}
