package assemble_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/baum-ai/baum/internal/assemble"
	"github.com/baum-ai/baum/internal/assemble/assembletest"
	"github.com/baum-ai/baum/internal/github"
	"github.com/baum-ai/baum/internal/reviewgroups"
	"github.com/baum-ai/baum/internal/store"
)

// oneGitHub serves the fixture pull request and no other.
type oneGitHub struct{ assembletest.GitHub }

func (g *oneGitHub) Fetch(ctx context.Context, repo github.Repository, number int, opts github.FetchOptions) (github.Evidence, error) {
	if number != assembletest.Number {
		return github.Evidence{}, github.ErrNotFound
	}
	return g.GitHub.Fetch(ctx, repo, number, opts)
}

type savedReviews map[int]store.Version

func (s savedReviews) Latest(_ context.Context, k store.Key) (store.Version, error) {
	if v, ok := s[k.Number]; ok && k.Repository == "acme/demo" {
		return v, nil
	}
	return store.Version{}, store.ErrNotFound
}

func TestPullRequestSourceReadsEachPullRequestMember(t *testing.T) {
	repo := assembletest.NewRepo(t, assembletest.Options{})
	sessions := &assembletest.Sessions{Found: assembletest.SessionTree()}
	source := assemble.PullRequestSource{
		Assembler:  &assemble.Assembler{GitHub: &oneGitHub{assembletest.GitHub{Evidence: repo.Evidence()}}, Git: open(t, repo.Dir), Sessions: sessions},
		Repository: assembletest.Repository,
		Reviews: savedReviews{assembletest.Number: {Metadata: store.Metadata{Version: 3},
			Document: []byte(`{"summary":{"title":"Notes sync","text":"Keeps the notes in sync."},"sections":[{"title":"Sync job","kind":"change","summary":{"text":"Copies notes nightly."}}]}`)}},
	}
	unit := reviewgroups.Unit{Repository: "acme/demo", Members: []reviewgroups.Member{
		{Ref: reviewgroups.PullRequestRef(assembletest.Number)}, {Ref: reviewgroups.PullRequestRef(8)}, {Ref: reviewgroups.SessionRef("s1")},
	}}
	got, err := source.Gather(context.Background(), unit)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Members) != 0 || len(got.Evidence) != 2 {
		t.Fatalf("gathered %d members and %d evidence", len(got.Members), len(got.Evidence))
	}
	pr := got.Evidence[0]
	if pr.Member != reviewgroups.PullRequestRef(assembletest.Number) || pr.Title != "Keep the notes in sync" || len(pr.Missing) != 0 {
		t.Fatalf("evidence = %+v", pr)
	}
	for _, want := range []string{"Branch `feature` into `main`", "## Description", "Keep the notes in sync.", "- build: success (required)",
		"grace (review changes_requested): Please drop the token.", "## Saved review", "Copies notes nightly.", "## Diff", "- src/list.go (modified, code)"} {
		if !strings.Contains(pr.Text, want) {
			t.Errorf("evidence lacks %q:\n%s", want, pr.Text)
		}
	}
	// The text is the redacted bundle's.
	if strings.Contains(pr.Text, assembletest.PlantedSecret) || len(pr.Text) > reviewgroups.MaxEvidenceText {
		t.Errorf("evidence holds the planted secret or is %d bytes", len(pr.Text))
	}
	// Sessions are the session source's.
	if sessions.Commits != nil {
		t.Error("the pull request source linked sessions")
	}
	missing := got.Evidence[1]
	want := []string{assemble.PartDiff, assemble.PartDescription, assemble.PartChecks, assemble.PartComments, assemble.PartSavedReview}
	if missing.Member != reviewgroups.PullRequestRef(8) || !slices.Equal(missing.Missing, want) || missing.Text != "" {
		t.Fatalf("unreadable pull request = %+v", missing)
	}
}

func TestPullRequestSourceReportsUnreadableParts(t *testing.T) {
	repo := assembletest.NewRepo(t, assembletest.Options{})
	source := assemble.PullRequestSource{
		Assembler:  &assemble.Assembler{GitHub: &assembletest.GitHub{Evidence: repo.EvidenceMissing()}, Git: open(t, repo.Dir)},
		Repository: assembletest.Repository,
	}
	got, err := source.Gather(context.Background(), reviewgroups.Unit{Repository: "acme/demo",
		Members: []reviewgroups.Member{{Ref: reviewgroups.PullRequestRef(assembletest.Number)}}})
	if err != nil {
		t.Fatal(err)
	}
	evidence := got.Evidence[0]
	if want := []string{assemble.PartChecks, assemble.PartComments, assemble.PartSavedReview}; !slices.Equal(evidence.Missing, want) {
		t.Fatalf("missing = %v", evidence.Missing)
	}
	if strings.Contains(evidence.Text, "## Checks") || !strings.Contains(evidence.Text, "## Diff") {
		t.Fatalf("text:\n%s", evidence.Text)
	}
}

func TestPullRequestSourceStopsWhenCancelled(t *testing.T) {
	repo := assembletest.NewRepo(t, assembletest.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	source := assemble.PullRequestSource{
		Assembler:  &assemble.Assembler{GitHub: &assembletest.GitHub{Evidence: repo.Evidence()}, Git: open(t, repo.Dir)},
		Repository: assembletest.Repository,
	}
	if _, err := source.Gather(ctx, reviewgroups.Unit{Members: []reviewgroups.Member{{Ref: reviewgroups.PullRequestRef(assembletest.Number)}}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
