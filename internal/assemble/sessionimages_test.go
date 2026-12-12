package assemble

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/baum-ai/agentsessions/sessionimages"
	"github.com/baum-ai/agentsessions/vendors"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/assemble/assembletest"
	"github.com/baum-ai/baum/internal/locallink/linktest"
	"github.com/baum-ai/baum/sessions"
)

func TestMergeSessionImagesDeduplicatesAndPreservesOrigins(t *testing.T) {
	limits := DefaultLimits()
	// A native image's content identity is shared even when several sessions
	// supplied it, and when a PR description supplied the same bytes.
	first := SessionImage{Bytes: assembletest.PNG, Origin: bundle.ImageOrigin{Session: "one", Turn: 1, Input: "p1", Position: 1, Kind: "human_input"}}
	second := first
	second.Origin = bundle.ImageOrigin{Session: "two", Turn: 2, Input: "p2", Tool: "tool", Position: 1, Kind: "tool_result"}
	merged, data, notes := mergeImages(nil, nil, []SessionImage{first, second}, limits)
	if len(merged) != 1 || len(merged[0].Origins) != 2 || len(notes) != 0 || !bytes.Equal(data[merged[0].ID], first.Bytes) {
		t.Fatalf("merge: %+v, %v", merged, notes)
	}
	prImage := merged[0]
	prImage.ID, prImage.SourceURL, prImage.Origins = "att_0123456789abcdef0123456789abcdef", "https://github.com/user-attachments/assets/1", nil
	merged, _, _ = mergeImages([]bundle.DescriptionImage{prImage}, map[string][]byte{prImage.ID: first.Bytes}, []SessionImage{first, second}, limits)
	if len(merged) != 1 || merged[0].ID != prImage.ID || len(merged[0].Origins) != 2 || merged[0].SourceURL != prImage.SourceURL {
		t.Fatalf("description/session merge lost provenance: %+v", merged)
	}
	limits.MaxImages = 0
	if got, _, notes := mergeImages(nil, nil, []SessionImage{first}, limits); len(got) != 0 || len(notes) == 0 {
		t.Fatalf("image count cap: %+v %v", got, notes)
	}
	limits = DefaultLimits()
	limits.MaxImageBytes = 1
	if got, _, notes := mergeImages(nil, nil, []SessionImage{first}, limits); len(got) != 0 || len(notes) == 0 {
		t.Fatalf("image byte cap: %+v %v", got, notes)
	}
}

func TestPruneImagesOfTrimmedAndRestrictedSessions(t *testing.T) {
	b := bundle.Bundle{Sources: bundle.Sources{}, Sessions: []bundle.Session{{RootSessionID: "kept"}, {RootSessionID: "restricted", Restricted: true}}, Attachments: []bundle.Attachment{
		{ID: "native", Origins: []bundle.ImageOrigin{{Session: "trimmed"}, {Session: "restricted"}}},
		{ID: "shared", SourceURL: "https://github.com/user-attachments/assets/1", Origins: []bundle.ImageOrigin{{Session: "trimmed"}, {Session: "kept"}}},
	}}
	pruneImageOrigins(&b)
	if len(b.Attachments) != 1 || b.Attachments[0].ID != "shared" || len(b.Attachments[0].Origins) != 1 || b.Attachments[0].Origins[0].Session != "kept" {
		t.Fatalf("ineligible image provenance retained: %+v", b.Attachments)
	}
}

func TestLocalImagesUseOnlyLinkedNativeSession(t *testing.T) {
	f := linktest.New(t)
	found, _, err := sessions.Load(context.Background(), f.Repo, f.Store)
	if err != nil || len(found) != 1 {
		t.Fatalf("load: %v, %d", err, len(found))
	}
	path := found[0].Path
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "sessionId": linktest.SessionID, "uuid": "image-prompt", "cwd": f.Repo, "timestamp": "2026-07-01T10:29:00Z", "message": map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "Use this before screenshot"},
		map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString(assembletest.PNG)}},
	}}})
	_, err = file.Write(append(line, '\n'))
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	source := LocalSessions{Dir: f.Repo, Stores: f.Store}
	images, _, err := source.ImageEvidence(context.Background(), []bundle.Session{{RootSessionID: linktest.SessionID}}, 20, 1<<20)
	if err != nil || len(images) != 1 || images[0].Origin.Kind != "human_input" || images[0].Origin.Session != linktest.SessionID || !bytes.Equal(images[0].Bytes, assembletest.PNG) {
		t.Fatalf("native human image: %+v, %v", images, err)
	}
	for _, linked := range [][]bundle.Session{{{RootSessionID: linktest.SessionID, Restricted: true}}, {{RootSessionID: "unrelated"}}} {
		if got, _, err := source.ImageEvidence(context.Background(), linked, 20, 1<<20); err != nil || len(got) != 0 {
			t.Fatalf("ineligible images: %+v %v", got, err)
		}
	}
	source.Stores.Sources = []vendors.Slug{sessions.Entire}
	if got, _, err := source.ImageEvidence(context.Background(), []bundle.Session{{RootSessionID: linktest.SessionID}}, 20, 1<<20); err != nil || len(got) != 0 {
		t.Fatalf("Entire source used: %+v %v", got, err)
	}
}

func TestUniqueImageLimitKeepsOriginsFromLaterSessions(t *testing.T) {
	f := linktest.New(t)
	secondID := "aaaaaaaa-0000-4000-8000-000000000002"
	f.AddSession(t, secondID, f.Repo, "Inspect the screenshot")
	found, _, err := sessions.Load(context.Background(), f.Repo, f.Store)
	if err != nil || len(found) != 2 {
		t.Fatalf("sessions: %d %v", len(found), err)
	}
	for _, s := range found {
		var blocks []any
		blocks = append(blocks, map[string]any{"type": "text", "text": "Here is the screenshot"})
		repeats := 1
		if s.ID == linktest.SessionID {
			repeats = 25
		}
		for range repeats {
			blocks = append(blocks, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString(assembletest.PNG)}})
		}
		line, _ := json.Marshal(map[string]any{"type": "user", "sessionId": s.ID, "uuid": "image-ask", "cwd": f.Repo, "timestamp": "2026-07-01T10:29:00Z", "message": map[string]any{"role": "user", "content": blocks}})
		file, err := os.OpenFile(s.Path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.Write(append(line, '\n'))
		_ = file.Close()
		if err != nil {
			t.Fatal(err)
		}
	}
	source := LocalSessions{Dir: f.Repo, Stores: f.Store}
	images, notes, err := source.ImageEvidence(context.Background(), []bundle.Session{{RootSessionID: linktest.SessionID}, {RootSessionID: secondID}}, 1, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	merged, _, _ := mergeImages(nil, nil, images, DefaultLimits())
	if len(merged) != 1 || len(merged[0].Origins) != 26 || merged[0].Origins[25].Session != secondID {
		t.Fatalf("repeated captures lost later provenance: %+v %v", merged, notes)
	}
}

func TestLatestReadsKeepsTheNewestReadOfEachFile(t *testing.T) {
	at := func(minute int) *time.Time {
		v := time.Date(2026, 11, 30, 14, minute, 0, 0, time.UTC)
		return &v
	}
	sources := []sessionimages.Source{
		{SessionID: "s", ToolUseID: "read-1", File: "light", Timestamp: at(10)},
		{SessionID: "s", ToolUseID: "read-2", File: "dark", Timestamp: at(10)},
		{SessionID: "s", ToolUseID: "shot", Timestamp: at(11)},
		// A PDF read returns several images; all of the newest read stay.
		{SessionID: "s", ToolUseID: "read-3", File: "light", Timestamp: at(29), Position: 1, EditsBefore: 2},
		{SessionID: "s", ToolUseID: "read-3", File: "light", Timestamp: at(29), Position: 2, EditsBefore: 2},
		// Another linked session read the dark one later.
		{SessionID: "t", ToolUseID: "read-1", File: "dark", Timestamp: at(33)},
		// Without a time, the later one in order is the newer.
		{SessionID: "s", ToolUseID: "read-4", File: "plan"},
		{SessionID: "s", ToolUseID: "read-5", File: "plan", EditsBefore: 1},
		// An earlier time listed later does not win.
		{SessionID: "s", ToolUseID: "read-6", File: "light", Timestamp: at(20), EditsBefore: 1},
		// Pages saved one after another to one path, with no edit between
		// them, are different screenshots: all stay. One from before the
		// last edit does not.
		{SessionID: "s", ToolUseID: "read-7", File: "shot.png", Timestamp: at(35), EditsBefore: 2},
		{SessionID: "s", ToolUseID: "read-8", File: "shot.png", Timestamp: at(40), EditsBefore: 3},
		{SessionID: "s", ToolUseID: "read-9", File: "shot.png", Timestamp: at(41), EditsBefore: 3},
		// A subagent's read is the same session's: no edit, no replacement.
		{SessionID: "s", ChildSessionID: "child", ToolUseID: "read-10", File: "shot.png", Timestamp: at(42), EditsBefore: 3},
	}
	want := []bool{false, false, true, true, true, true, false, true, false, false, true, true, true}
	if got := latestReads(sources); !slices.Equal(got, want) {
		t.Fatalf("latestReads = %v, want %v", got, want)
	}
}

// A screenshot the session took again replaces its earlier capture, and the
// description image with the earlier bytes, which the PR's author has not
// updated yet.
func TestMergeReplacesOutdatedCaptures(t *testing.T) {
	before, after := screenshot(t, "png", 40, 30), screenshot(t, "png", 80, 60)
	sum := sha256.Sum256(before)
	description := bundle.DescriptionImage{ID: "att_0123456789abcdef0123456789abcdef", State: bundle.AttachmentStored, SourceURL: "https://github.com/user-attachments/assets/1",
		ContentType: "image/png", Width: 40, Height: 30, SHA256: hex.EncodeToString(sum[:])}
	outdated := SessionImage{Bytes: before, Superseded: true, file: "shot"}
	newest := sessionImage(after)
	newest.file = "shot"
	merged, data, notes := mergeImages([]bundle.DescriptionImage{description}, map[string][]byte{description.ID: before}, []SessionImage{outdated, newest}, DefaultLimits())
	if len(merged) != 1 || !bytes.Equal(data[merged[0].ID], after) || len(merged[0].Origins) != 1 || merged[0].Position != 1 || len(data) != 1 || len(notes) != 1 {
		t.Fatalf("outdated capture kept: %+v, notes %v", merged, notes)
	}
	// When a limit leaves the newer capture out, the description's copy stays.
	limits := DefaultLimits()
	limits.MaxImageBytes = int64(len(before))
	if len(after) <= len(before) {
		t.Fatal("the newer capture must be the larger one")
	}
	merged, _, _ = mergeImages([]bundle.DescriptionImage{description}, map[string][]byte{description.ID: before}, []SessionImage{outdated, newest}, limits)
	if len(merged) != 1 || merged[0].ID != description.ID {
		t.Fatalf("neither capture kept under the byte limit: %+v", merged)
	}
	limits = DefaultLimits()
	limits.MaxImages = 1
	merged, _, _ = mergeImages([]bundle.DescriptionImage{description}, map[string][]byte{description.ID: before}, []SessionImage{outdated, newest}, limits)
	if len(merged) != 1 || merged[0].ID != description.ID {
		t.Fatalf("neither capture kept under the image limit: %+v", merged)
	}
	// Bytes the session also read again unchanged are not outdated.
	again := sessionImage(before)
	merged, _, notes = mergeImages([]bundle.DescriptionImage{description}, map[string][]byte{description.ID: before}, []SessionImage{outdated, again, newest}, DefaultLimits())
	if len(merged) != 2 || merged[0].ID != description.ID || len(notes) != 0 {
		t.Fatalf("current capture dropped: %+v, notes %v", merged, notes)
	}
}
