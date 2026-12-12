package assemble

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/baum-ai/agentsessions/sessionimages"
	"github.com/baum-ai/agentsessions/vendors"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/internal/locallink"
	"github.com/baum-ai/baum/sessions"
)

// SessionImage is a retained native image, read only after its session was
// selected as evidence for the pull request. Bytes never enter bundle JSON.
type SessionImage struct {
	Bytes  []byte
	Origin bundle.ImageOrigin
	// Superseded marks a capture from an earlier read of a file a session
	// read again after more edits (latestReads), reported only when a
	// current capture of that file was kept. It is never attached: it only
	// tells mergeImages that a description image with these bytes, and no
	// current capture with them, is out of date. Its Origin is empty.
	Superseded bool
	// file is the read's key (sessionimages.Source.File), which ties a
	// superseded capture to the current one that replaces it.
	file string
}

type SessionImages interface {
	ImageEvidence(context.Context, []bundle.Session, int, int64) ([]SessionImage, []string, error)
}

func (l LocalSessions) ImageEvidence(ctx context.Context, linked []bundle.Session, maxImages int, maxBytes int64) ([]SessionImage, []string, error) {
	if len(linked) == 0 || maxImages <= 0 || maxBytes <= 0 {
		return nil, nil, nil
	}
	var ids []string
	for _, s := range linked {
		if !s.Restricted && s.RootSessionID != "" && !slices.Contains(ids, s.RootSessionID) {
			ids = append(ids, s.RootSessionID)
		}
	}
	if len(ids) == 0 {
		return nil, nil, nil
	}
	opts := l.Stores
	// Only the linked sessions are read; mapping every session of the
	// repository decoded gigabytes of unrelated transcripts.
	opts.SessionIDs = ids
	opts.Sources = nil
	for _, source := range []vendors.Slug{vendors.ClaudeCode, vendors.Codex} {
		if len(l.Stores.Sources) == 0 || slices.Contains(l.Stores.Sources, source) {
			opts.Sources = append(opts.Sources, source)
		}
	}
	if len(opts.Sources) == 0 {
		return nil, nil, nil
	}
	found, _, err := sessions.Load(ctx, l.Dir, opts)
	if err != nil {
		return nil, nil, err
	}
	byID := map[string]sessions.Session{}
	for _, s := range found {
		if !sessions.IsGenerationRun(s.Graph) {
			byID[s.ID] = s
		}
	}
	type read struct {
		image    sessionimages.Image
		promptOf func(string) (bundle.ImageOrigin, bool)
	}
	var reads []read
	var notes []string
	budget := int64(64 << 20)
	for _, linked := range linked {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if linked.Restricted {
			continue
		}
		s, ok := byID[linked.RootSessionID]
		if !ok {
			notes = append(notes, "native image transcript unavailable for a linked session")
			continue
		}
		if budget <= 0 {
			notes = append(notes, "session image discovery stopped at the aggregate decoded-byte limit")
			break
		}
		// Bound raw candidates separately from unique attachments, so repeated
		// captures do not crowd distinct images out of later linked sessions.
		result := sessionimages.Read(ctx, s, sessionimages.Limits{MaxImages: min(maxImages, 20) * 40, MaxImageBytes: maxBytes, MaxTotalBytes: budget})
		for _, diagnostic := range result.Diagnostics {
			// Reader diagnostics contain categories, never transcript text or paths.
			notes = append(notes, fmt.Sprintf("session image unavailable: %v", diagnostic))
		}
		promptOf := locallink.ImagePromptResolver(s)
		for _, image := range result.Images {
			budget -= int64(len(image.Bytes))
			reads = append(reads, read{image, promptOf})
		}
	}
	sources := make([]sessionimages.Source, len(reads))
	for i, r := range reads {
		sources[i] = r.image.Source
	}
	latest := latestReads(sources)
	var images []SessionImage
	unique := map[[32]byte]int{}
	originCounts := map[[32]byte]int{}
	// Files with a current capture kept: only their earlier captures are
	// reported as superseded, so a description copy of one is never dropped
	// with nothing to take its place.
	current := map[string]bool{}
	var outdated []int
	for i, r := range reads {
		image := r.image
		mime, width, height, valid := bundle.SniffImage(image.Bytes)
		if !valid || width < 1 || height < 1 || height > 40_000_000/width || mime != image.MediaType {
			notes = append(notes, "session image omitted: unsupported image bytes or dimensions")
			continue
		}
		if !latest[i] {
			// The session took this screenshot again after more work: only
			// the newest capture shows what the change looks like now.
			outdated = append(outdated, i)
			continue
		}
		hash := sha256.Sum256(image.Bytes)
		if at, seen := unique[hash]; seen {
			if originCounts[hash] >= 40 {
				if !slices.Contains(notes, "additional session image origins omitted beyond the 40-origin limit") {
					notes = append(notes, "additional session image origins omitted beyond the 40-origin limit")
				}
				continue
			}
			image.Bytes = images[at].Bytes
		} else {
			if len(unique) >= maxImages {
				if !slices.Contains(notes, "session image omitted beyond the unique-image limit") {
					notes = append(notes, "session image omitted beyond the unique-image limit")
				}
				continue
			}
		}
		origin, ok := r.promptOf(image.Source.TurnID)
		if !ok {
			notes = append(notes, "session image omitted because its owning prompt is unavailable")
			continue
		}
		origin.Kind, origin.Tool, origin.ToolName = image.Source.Kind, image.Source.ToolUseID, image.Source.ToolName
		origin.Position, origin.Timestamp = image.Source.Position, image.Source.Timestamp
		if originCounts[hash] == 0 {
			unique[hash] = len(images)
		}
		originCounts[hash]++
		images = append(images, SessionImage{Bytes: image.Bytes, Origin: origin, file: image.Source.File})
		if image.Source.File != "" {
			current[image.Source.File] = true
		}
	}
	for _, i := range outdated {
		if current[sources[i].File] {
			images = append(images, SessionImage{Bytes: reads[i].image.Bytes, Superseded: true, file: sources[i].File})
		}
	}
	return images, notes, nil
}

// latestReads marks, for each image, whether it is still current. An image
// read from a file is replaced by the newest read of the same file (the last
// tool use that read it, by its timestamp, then by order) when files were
// edited between the two reads, or when the newest read is in another linked
// session: the screenshot was taken again after the work moved on. Reads of
// one path with no edit between them show different things saved to the
// same path (one page after another) and are all kept, as are all images of
// one read (a PDF's pages) and images not read from one file.
func latestReads(sources []sessionimages.Source) []bool {
	type use struct {
		session, tool string
		at            *time.Time
		edits         int
	}
	newest := map[string]use{}
	for _, s := range sources {
		if s.File == "" {
			continue
		}
		u := use{s.SessionID + "\x00" + s.ChildSessionID, s.ToolUseID, s.Timestamp, s.EditsBefore}
		previous, seen := newest[s.File]
		switch {
		case !seen:
			newest[s.File] = u
		case previous.session == u.session && previous.tool == u.tool:
		case u.at != nil && previous.at != nil && !u.at.Equal(*previous.at):
			if u.at.After(*previous.at) {
				newest[s.File] = u
			}
		default:
			newest[s.File] = u
		}
	}
	kept := make([]bool, len(sources))
	for i, s := range sources {
		if s.File == "" {
			kept[i] = true
			continue
		}
		u := newest[s.File]
		sameSession := strings.HasPrefix(u.session, s.SessionID+"\x00")
		kept[i] = (u.session == s.SessionID+"\x00"+s.ChildSessionID && u.tool == s.ToolUseID) ||
			(sameSession && u.edits <= s.EditsBefore)
	}
	return kept
}

func mergeImages(descriptions []bundle.DescriptionImage, contents map[string][]byte, candidates []SessionImage, limits Limits) ([]bundle.DescriptionImage, map[string][]byte, []string) {
	if contents == nil {
		contents = map[string][]byte{}
	}
	var images []bundle.DescriptionImage
	var notes []string
	byHash := map[string]int{}
	videos := 0 // description clips have their own limit
	add := func(image bundle.DescriptionImage, data []byte) {
		if at, ok := byHash[image.SHA256]; ok {
			previous := &images[at]
			if image.SourceURL != "" && image.SourceURL != previous.SourceURL && !slices.Contains(previous.SourceURLs, image.SourceURL) {
				previous.SourceURLs = append(previous.SourceURLs, image.SourceURL)
			}
			if len(previous.Origins) < 40 {
				previous.Origins = append(previous.Origins, image.Origins[:min(len(image.Origins), 40-len(previous.Origins))]...)
			}
			return
		}
		if bundle.IsVideo(image.ContentType) {
			videos++
		} else if len(images)-videos >= limits.MaxImages {
			notes = append(notes, "image omitted beyond the shared description/session image-count limit")
			return
		}
		image.Position = len(images) + 1
		byHash[image.SHA256] = len(images)
		images = append(images, image)
		contents[image.ID] = data
	}
	// A description image with the bytes of a capture the session has since
	// taken again shows the change as it was, not as it is: the newer capture
	// takes its place. It is kept until that capture is attached, so a limit
	// that leaves the newer one out never leaves neither.
	outdated := map[string]string{}
	for _, candidate := range candidates {
		if candidate.Superseded && candidate.file != "" {
			sum := sha256.Sum256(candidate.Bytes)
			outdated[hex.EncodeToString(sum[:])] = candidate.file
		}
	}
	for _, candidate := range candidates {
		if !candidate.Superseded {
			sum := sha256.Sum256(candidate.Bytes)
			delete(outdated, hex.EncodeToString(sum[:]))
		}
	}
	for _, image := range descriptions {
		if image.State == bundle.AttachmentStored {
			add(image, contents[image.ID])
		}
	}
	attached := map[string]bool{}
	for _, candidate := range candidates {
		if candidate.Superseded {
			continue
		}
		if int64(len(candidate.Bytes)) > limits.MaxImageBytes {
			notes = append(notes, "session image omitted beyond the per-image byte limit")
			continue
		}
		mime, width, height, ok := bundle.SniffImage(candidate.Bytes)
		if !ok || width < 1 || height < 1 || height > 40_000_000/width || candidate.Origin.Turn < 1 {
			notes = append(notes, "session image omitted: unsupported image bytes, dimensions or prompt provenance")
			continue
		}
		sum := sha256.Sum256(candidate.Bytes)
		original := hex.EncodeToString(sum[:])
		data, hash := candidate.Bytes, original
		// Deduplicate on the captured bytes first, so a session copy of a
		// description image, or a repeat of an already resized image, is not
		// decoded again and merges with the copy already kept.
		if at, seen := byHash[original]; seen {
			hash = images[at].SHA256
		} else if len(images)-videos >= limits.MaxImages {
			// A new image would be dropped; do not decode it first.
			notes = append(notes, "image omitted beyond the shared description/session image-count limit")
			continue
		} else if small, smallMime, w, h, ok := downscale(candidate.Bytes, mime, width, height); ok {
			data, mime, width, height = small, smallMime, w, h
			sum = sha256.Sum256(data)
			hash = hex.EncodeToString(sum[:])
		}
		alt := "Agent session image"
		if candidate.Origin.Kind == "human_input" {
			alt = "Human-supplied session image"
		}
		add(bundle.DescriptionImage{ID: "att_" + hash[:32], State: bundle.AttachmentStored,
			ContentType: mime, Width: width, Height: height, Size: int64(len(data)),
			SHA256: hash, Alt: alt, Origins: []bundle.ImageOrigin{candidate.Origin}}, data)
		if at, kept := byHash[hash]; kept {
			byHash[original] = at
			if candidate.file != "" {
				attached[candidate.file] = true
			}
		}
	}
	// Outdated description images whose file's newer capture was attached
	// make way for it.
	dropped := 0
	images = slices.DeleteFunc(images, func(image bundle.DescriptionImage) bool {
		file, ok := outdated[image.SHA256]
		if !ok || image.SourceURL == "" || !attached[file] {
			return false
		}
		delete(contents, image.ID)
		dropped++
		return true
	})
	for i := range images {
		images[i].Position = i + 1
	}
	if dropped > 0 {
		notes = append(notes, "description image omitted: a session has since taken it again")
	}
	return images, contents, notes
}

// A session trimmed from the generation input cannot leave image bytes behind.
func pruneImageOrigins(b *bundle.Bundle) {
	readable := map[string]bool{}
	for _, session := range b.Sessions {
		readable[session.RootSessionID] = !session.Restricted
	}
	for i := range b.Attachments {
		a := &b.Attachments[i]
		a.Origins = slices.DeleteFunc(a.Origins, func(origin bundle.ImageOrigin) bool { return !readable[origin.Session] })
	}
	b.Attachments = slices.DeleteFunc(b.Attachments, func(a bundle.Attachment) bool { return a.SourceURL == "" && len(a.Origins) == 0 })
	b.Sources["attachments"] = len(b.Attachments) > 0
}
