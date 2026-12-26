package orchestrate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/agent"
	"github.com/baum-ai/baum/reviewv2"
	"github.com/baum-ai/baum/tiles/view"
)

// middleLevels runs the section level and the tile level: the section
// agents at once, the mechanical section's summary by the host, the reused
// sections without calls, then the context agent with the sections' text,
// and each tile as soon as its owner is written (the overview's main
// diagram at once).
func (o *orchestration) middleLevels(ctx context.Context) {
	o.mu.Lock()
	sections := slices.Clone(o.plan.Sections)
	planned := slices.Clone(o.plan.Tiles)
	o.mu.Unlock()
	reused, refill := o.reuse(sections)
	histories := o.histories(sections)
	var toWrite []reviewv2.Section
	for _, s := range sections {
		switch {
		case reused[s.ID]:
		case s.Kind == "mechanical":
			o.mechanical(s)
		case len(s.Hunks) == 0:
			o.setSection(s.ID, func(sec *reviewv2.Section) { sec.Details = "" })
			o.record(LevelSections, s.ID, StatusSkipped, "the section has no hunks")
		default:
			toWrite = append(toWrite, s)
		}
	}
	mandatory := o.mandatoryTiles(sections)
	tileCalls := 0
	for _, t := range planned {
		if !reused[t.Owner] && t.Type != TypeCode {
			tileCalls++
		}
	}
	for _, list := range mandatory {
		tileCalls += len(list)
	}
	for _, list := range refill {
		tileCalls += len(list)
	}
	o.growTime(len(toWrite))
	o.budget.expect(1, len(toWrite)+1)
	o.budget.expect(2, tileCalls)
	o.step("Writing " + count(len(toWrite), "section"))

	var tiles, written sync.WaitGroup
	ownedBy := func(owner string) []reviewv2.Tile {
		var out []reviewv2.Tile
		for _, t := range planned {
			if t.Owner == owner {
				out = append(out, t)
			}
		}
		return out
	}
	startTiles := func(owner string, list []reviewv2.Tile) {
		for _, t := range list {
			tiles.Go(func() { o.tileLevel(ctx, t, owner) })
		}
	}
	// The overview's main diagram needs only the map.
	startTiles(reviewv2.OwnerOverview, ownedBy(reviewv2.OwnerOverview))
	for _, s := range sections {
		if s.Kind == "mechanical" && !reused[s.ID] {
			startTiles(s.ID, ownedBy(s.ID))
		}
		// A reused section's text is in: its mandatory tiles, and the tiles
		// it keeps that are filled again, start now.
		if reused[s.ID] {
			startTiles(s.ID, append(refill[s.ID], mandatory[s.ID]...))
		}
	}
	// A written section's mandatory tiles start once its text is in, as its
	// own do, but never pass through it: a section cannot drop them.
	for _, s := range toWrite {
		written.Go(func() {
			list := o.sectionLevel(ctx, s, histories[s.ID], ownedBy(s.ID))
			startTiles(s.ID, append(list, mandatory[s.ID]...))
		})
	}
	// The context reads what the sections say, so it says only what they
	// do not; their tiles are drawn meanwhile.
	written.Wait()
	if !o.onlyFailed {
		o.contextLevel(ctx)
	}
	startTiles(reviewv2.OwnerContext, append(ownedBy(reviewv2.OwnerContext), mandatory[reviewv2.OwnerContext]...))
	o.budget.close(1)
	if n := o.pendingTiles(); n > 0 {
		o.step("Drawing " + count(n, "tile"))
	}
	tiles.Wait()
	o.budget.close(2)
}

// mandatoryTiles adds a pending tile for each type of Run.Always that no
// tile of the plan or of a reused section has, by owner. Each stands on
// the logical section with the most hunks, resting on its hunks, or on the
// context, resting on every hunk, when there is no such section. The map's
// own tile of the type, where it planned one, is placed and briefed as the
// map chose; these are the ones it left out.
func (o *orchestration) mandatoryTiles(sections []reviewv2.Section) map[string][]reviewv2.Tile {
	if len(o.run.Always) == 0 {
		return nil
	}
	owner, hunks := reviewv2.OwnerContext, []string(nil)
	for _, s := range sections {
		if s.Kind == reviewv2.KindLogical && len(s.Hunks) > len(hunks) {
			owner, hunks = s.ID, s.Hunks
		}
	}
	if owner == reviewv2.OwnerContext {
		hunks = o.facts.refs.HunkIDs()
	}
	o.mu.Lock()
	planned := map[string]bool{}
	for _, t := range o.tiles {
		planned[t.Type] = true
	}
	o.mu.Unlock()
	taken := o.tileIDs()
	out := map[string][]reviewv2.Tile{}
	for _, name := range o.run.Always {
		kind, ok := o.registry.Get(name)
		if !ok || !kind.Dedicated || planned[name] {
			continue
		}
		planned[name] = true
		t := reviewv2.Tile{ID: mandatoryTileID(name, taken), Type: name, Owner: owner, Cites: hunkAnchors(hunks), State: reviewv2.TilePending,
			Shows: cut(kind.Title+" of this pull request, a tile filled on every review of it", reviewv2.MaxShows)}
		taken[t.ID] = true
		o.setTile(t)
		out[owner] = append(out[owner], t)
	}
	if len(out) > 0 {
		o.publish()
	}
	return out
}

// mandatoryTileID is tl_ and the type's name as a slug, made unique among
// taken.
func mandatoryTileID(name string, taken map[string]bool) string {
	slug := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '_'
	}, name)
	if len(slug) > 50 {
		slug = slug[:50]
	}
	if slug == "" {
		slug = "tile"
	}
	id := "tl_" + slug
	for n := 2; taken[id]; n++ {
		id = fmt.Sprintf("tl_%s_%d", slug, n)
	}
	return id
}

// setSection changes a section under the lock.
func (o *orchestration) setSection(id string, change func(*reviewv2.Section)) {
	o.mu.Lock()
	if s := o.sections[id]; s != nil {
		change(s)
	}
	o.mu.Unlock()
}

// pendingTiles counts the tiles still being drawn.
func (o *orchestration) pendingTiles() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, t := range o.tiles {
		if t.State == reviewv2.TilePending {
			n++
		}
	}
	return n
}

// setTile changes a tile under the lock, adding it when it is new.
func (o *orchestration) setTile(t reviewv2.Tile) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := range o.tiles {
		if o.tiles[i].ID == t.ID {
			o.tiles[i] = t
			return
		}
	}
	o.tiles = append(o.tiles, t)
}

// dropTile removes a tile.
func (o *orchestration) dropTile(id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.tiles = slices.DeleteFunc(o.tiles, func(t reviewv2.Tile) bool { return t.ID == id })
}

// reuse keeps the previous version's text and tiles of each section whose
// hunks are unchanged and whose text was complete, under its ID or renamed
// (reviewv2.ReusableSections). The map's tiles of a reused section give way to the
// previous ones. A previous tile whose type is no longer offered with the
// definition it was filled with (sameDefinition) stands pending, with its
// ID, type and brief, so the text's tile block still places it: it is
// returned by owner (refill) to be filled again. So does a tile that names
// an image the run does not offer (missingAttachment), and a section whose
// text or risks name one is written again: the image may be over the
// limits, or gone since.
func (o *orchestration) reuse(sections []reviewv2.Section) (reused map[string]bool, refill map[string][]reviewv2.Tile) {
	reused, refill = map[string]bool{}, map[string][]reviewv2.Tile{}
	var members []byte
	if o.run.Group != nil {
		members = o.run.Group.MemberSections
	}
	if (len(o.run.Previous) == 0 && len(members) == 0) || o.run.NoReuse {
		return reused, refill
	}
	logical := map[string]bool{}
	for _, s := range sections {
		if len(s.Hunks) > 0 && s.Kind == reviewv2.KindLogical {
			logical[s.ID] = true
		}
	}
	// Every section is given, so a section renamed over the same hunks
	// is reused too. The previous version's sections come first, then the
	// members' own (Group.MemberSections).
	reusable := reviewv2.ReusableSections(o.run.Previous, sections, o.facts.refs)
	for id, r := range reviewv2.ReusableSections(members, sections, o.facts.refs) {
		if _, ok := reusable[id]; !ok {
			if reusable == nil {
				reusable = map[string]reviewv2.Reused{}
			}
			reusable[id] = r
		}
	}
	for id, r := range reusable {
		if !logical[id] || len(r.Section.Body) == 0 || o.missingAttachment(r.Section.Body) || o.missingAttachment(r.Section.Risks) {
			continue
		}
		reused[id] = true
		o.setSection(id, func(sec *reviewv2.Section) {
			sec.Body, sec.Risks, sec.Details = r.Section.Body, r.Section.Risks, ""
		})
		o.record(LevelSections, id, StatusReused, "")
		o.mu.Lock()
		o.tiles = slices.DeleteFunc(o.tiles, func(t reviewv2.Tile) bool { return t.Owner == id })
		o.mu.Unlock()
		for _, t := range r.Tiles {
			if !o.sameDefinition(t) || o.missingAttachment(t.Data) {
				t.Title, t.Caption, t.Data, t.Definition, t.Problems, t.State = "", "", nil, nil, nil, reviewv2.TilePending
				o.setTile(t)
				refill[id] = append(refill[id], t)
				continue
			}
			o.setTile(t)
			o.record(LevelTiles, t.ID, StatusReused, "")
		}
	}
	if len(reused) > 0 {
		o.publish()
	}
	return reused, refill
}

// history is what a section's agent is given of the previous version: its
// text to revise when it wrote the section over other hunks (rev), else the
// code it takes over from other sections (joined), and the risk IDs fixed
// earlier, which no risk of the reply may take.
type history struct {
	rev    *reviewv2.Revised
	joined *reviewv2.Joined
	fixed  []string
}

// histories are each section's history by ID (reviewv2.RevisableSections,
// a renamed section's included, JoinedSections, FixedRiskIDs). A run that
// reuses nothing is given none.
func (o *orchestration) histories(sections []reviewv2.Section) map[string]history {
	out := map[string]history{}
	if len(o.run.Previous) == 0 || o.run.NoReuse {
		return out
	}
	fixed := reviewv2.FixedRiskIDs(o.run.Previous)
	for _, s := range sections {
		out[s.ID] = history{fixed: fixed}
	}
	for id, r := range reviewv2.RevisableSections(o.run.Previous, sections, o.facts.refs) {
		h := out[id]
		h.rev = &r
		out[id] = h
	}
	for id, j := range reviewv2.JoinedSections(o.run.Previous, sections, o.facts.refs) {
		h := out[id]
		h.joined = &j
		out[id] = h
	}
	return out
}

// mechanical writes the mechanical section's one prose block from its
// hunks' roles: no call, no risks.
func (o *orchestration) mechanical(s reviewv2.Section) {
	roles := map[string]bool{}
	locks := false
	for _, id := range s.Hunks {
		h := o.facts.hunks[id]
		roles[h.Role] = true
		base := h.Path[strings.LastIndex(h.Path, "/")+1:]
		if strings.HasSuffix(base, ".lock") || strings.HasSuffix(base, "-lock.json") || strings.HasSuffix(base, "-lock.yaml") || base == "go.sum" {
			locks = true
		}
	}
	var parts []string
	if roles["generated"] {
		parts = append(parts, "regenerates generated code")
	}
	if locks {
		parts = append(parts, "updates the lockfiles")
	}
	if roles["vendored"] {
		parts = append(parts, "updates vendored code")
	}
	if len(parts) == 0 {
		parts = append(parts, "renames, moves and reformats code without changing what it does")
	}
	summary := "This part " + joinWords(parts) + "."
	o.setSection(s.ID, func(sec *reviewv2.Section) {
		sec.Body, sec.Details, sec.Risks = []reviewv2.Block{{Type: reviewv2.BlockProse, Text: summary}}, "", []reviewv2.Risk{}
	})
	o.record(LevelSections, s.ID, StatusSkipped, "the host summarised the mechanical section")
	o.publish()
}

func joinWords(parts []string) string {
	switch len(parts) {
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// sectionLevel writes one section and returns its tiles, sharpened, for the
// tile level. A section that fails keeps the map's briefs for its tiles. A
// revised section (rev) is written from its previous text, or keeps it.
func (o *orchestration) sectionLevel(ctx context.Context, s reviewv2.Section, h history, planned []reviewv2.Tile) []reviewv2.Tile {
	rev := h.rev
	o.mu.Lock()
	p := o.plan
	o.mu.Unlock()
	input := basics(o.run.Bundle, o.run.Worktree, true) + "\n" + diffIndex(o.run.Bundle) + "\n" + mapBlock(p) + "\n" + sectionBrief(s, planned, p.Hunks)
	switch {
	case rev != nil:
		input += "\n" + revisionBlock(s.ID, *rev, h.fixed)
	case h.joined != nil:
		input += "\n" + joinedBlock(*h.joined, h.fixed)
	}
	var result sectionResult
	c := call{level: LevelSections, id: s.ID, label: label("section", s.ID), input: input, schema: SectionSchema(o.registry.names()),
		instructions: o.prompt.Section + "\nYour reply's schema file: `" + agent.TaskSchemaFile(label("section", s.ID)) + "`.\n"}
	// A revision is sent back at most once to re-check previous claims it
	// repeats over changed code; the same text after is taken as checked.
	recheck := true
	c.check = func(reply []byte, lenient bool) string {
		r, findings := checkSection(reply, s, rev, h.fixed, planned, o.tileIDs(), o.facts, o.registry, lenient, recheck)
		if r.Rechecked {
			recheck = false
		}
		if findings == "" {
			result = r
		}
		return findings
	}
	levelCtx, cancel := o.levelContext(ctx, LevelSections)
	defer cancel()
	reply, outcome, err := o.runCall(levelCtx, c)
	if reply == nil {
		o.setSection(s.ID, func(sec *reviewv2.Section) { sec.Details = "failed" })
		o.record(LevelSections, s.ID, StatusFailed, reason(err, outcome))
		o.publish()
		return planned
	}
	var out []reviewv2.Tile
	for _, t := range planned {
		if why, dropped := result.Dropped[t.ID]; dropped {
			o.dropTile(t.ID)
			o.record(LevelTiles, t.ID, StatusSkipped, "dropped by its section: "+why)
			o.budget.expect(2, -1)
			continue
		}
		if brief, ok := result.Briefs[t.ID]; ok {
			t.Shows = brief.Shows
			if len(hunkCites(brief.Cites)) > 0 {
				t.Cites = brief.Cites
			}
			if t.Type == TypeCode {
				o.setFocus(t.ID, brief.Focus)
			}
		}
		o.setTile(t)
		out = append(out, t)
	}
	if rev != nil {
		out = o.keepTiles(out, rev.Tiles, result.Kept)
	}
	// The section's drops free their places before its proposal claims one.
	o.claimProposal(&result)
	o.setSection(s.ID, func(sec *reviewv2.Section) {
		sec.Body, sec.Risks, sec.Details = result.Body, result.Risks, ""
	})
	why := ""
	switch {
	case result.Kept:
		why = ReasonKept
	case rev != nil:
		why = ReasonRevised
	}
	o.record(LevelSections, s.ID, StatusRan, why)
	if extra := result.Propose; extra != nil {
		o.budget.expect(2, 1)
		out = append(out, *extra)
	}
	o.publish()
	return out
}

// keepTiles keeps, of a revised section's tiles to fill (tiles, with the
// briefs its agent answered), each that its previous section drew
// (previous, its ready tiles) under the same ID and type, citing hunks the
// pull request still has and the same hunks the brief cites now, with the
// same brief: the previous tile stands without a call. A native tile is
// drawn beside its section's text, so it is kept only when that text was
// kept (textKept). A code tile follows its own rule. It returns the tiles
// still to fill.
func (o *orchestration) keepTiles(tiles, previous []reviewv2.Tile, textKept bool) []reviewv2.Tile {
	var out []reviewv2.Tile
	for _, t := range tiles {
		i := slices.IndexFunc(previous, func(p reviewv2.Tile) bool { return p.ID == t.ID })
		kind, offered := o.registry.Get(t.Type)
		native := offered && !kind.Dedicated && !kind.Host
		if t.Type == TypeCode || i < 0 || native && !textKept || !o.unchangedTile(previous[i], t) {
			out = append(out, t)
			continue
		}
		kept := previous[i]
		kept.Owner = t.Owner
		o.setTile(kept)
		o.record(LevelTiles, t.ID, StatusReused, "")
		o.budget.expect(2, -1)
	}
	return out
}

// unchangedTile reports whether a previous tile still shows what a planned
// one is to: the same type and brief, ready, every hunk it cited (at least
// one) still in the pull request, and the same hunks as the brief cites.
func (o *orchestration) unchangedTile(previous, t reviewv2.Tile) bool {
	cited := hunkCites(previous.Cites)
	return previous.Type == t.Type && previous.Shows == t.Shows && previous.State == reviewv2.TileReady && !previous.Added &&
		sameSet(cited, hunkCites(t.Cites)) &&
		len(cited) > 0 && !slices.ContainsFunc(cited, func(h string) bool { return !o.facts.refs.HasHunk(h) }) && o.sameDefinition(previous)
}

// sameSet reports whether two lists hold the same IDs, in any order.
func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// sameDefinition reports whether a drawn tile's type is still offered with
// the definition it was filled with. A native type is drawn by the page's
// own code, which has no version to compare, so it always is; a dedicated
// type compares its definition's digest (its encoded definition when either
// has no digest).
func (o *orchestration) sameDefinition(t reviewv2.Tile) bool {
	kind, ok := o.registry.Get(t.Type)
	if !ok {
		return false
	}
	if !kind.Dedicated || kind.Entry == nil {
		return true
	}
	var drawn struct {
		Digest string `json:"digest"`
	}
	if json.Unmarshal(t.Definition, &drawn) != nil {
		return false
	}
	if current := kind.Entry.Definition.Digest; drawn.Digest != "" && current != "" {
		return drawn.Digest == current
	}
	var a, b bytes.Buffer
	return json.Compact(&a, t.Definition) == nil && json.Compact(&b, kind.Entry.Encoded) == nil && bytes.Equal(a.Bytes(), b.Bytes())
}

// attachmentID matches an attachment's ID wherever reused text or a tile's
// data names one (a cite, an images item).
var attachmentID = regexp.MustCompile(`att_[0-9a-f]{32}`)

// missingAttachment reports whether v names an attachment the run's bundle
// does not offer.
func (o *orchestration) missingAttachment(v any) bool {
	encoded, err := json.Marshal(v)
	if err != nil {
		return true
	}
	for _, id := range attachmentID.FindAll(encoded, -1) {
		if !o.facts.refs.Attachments[string(id)] {
			return true
		}
	}
	return false
}

// tileIDs are the IDs of every tile the map planned or a section proposed.
func (o *orchestration) tileIDs() map[string]bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	ids := map[string]bool{}
	for _, t := range o.plan.Tiles {
		ids[t.ID] = true
	}
	for _, t := range o.tiles {
		ids[t.ID] = true
	}
	return ids
}

// claimProposal gives a section's proposed tile an ID no tile has now (a
// section written at the same time may have taken the one it checked), and
// the body's tile blocks that place it the new ID. The ID check, the
// reviewv2.MaxTiles check and the insert happen under one hold of o.mu, so sections
// running together cannot take the same ID or exceed the cap. A proposal
// over the cap is dropped from result.
func (o *orchestration) claimProposal(result *sectionResult) {
	extra := result.Propose
	if extra == nil {
		return
	}
	id := extra.ID
	o.mu.Lock()
	taken := map[string]bool{}
	for _, t := range o.plan.Tiles {
		taken[t.ID] = true
	}
	for _, t := range o.tiles {
		taken[t.ID] = true
	}
	for n := 2; taken[extra.ID]; n++ {
		extra.ID = fmt.Sprintf("%s_%d", id, n)
	}
	if len(o.tiles) >= reviewv2.MaxTiles {
		o.mu.Unlock()
		result.Propose = nil
		return
	}
	o.tiles = append(o.tiles, *extra)
	o.mu.Unlock()
	o.setFocus(extra.ID, result.ProposeFocus)
	if extra.ID == id {
		return
	}
	for i := range result.Body {
		if result.Body[i].Type == reviewv2.BlockTile && result.Body[i].Tile == id {
			result.Body[i].Tile = extra.ID
		}
	}
}

// contextLevel writes "Where this fits", once the sections are written,
// from their text. A context that fails is left out.
func (o *orchestration) contextLevel(ctx context.Context) {
	o.step("Writing the context")
	o.mu.Lock()
	p := o.plan
	sections := o.orderedSections()
	o.mu.Unlock()
	var accepted *reviewv2.Context
	c := call{level: LevelContext, id: "context", label: "context", instructions: o.prompt.Context, schema: ContextSchema(),
		input: basics(o.run.Bundle, o.run.Worktree, true) + "\n" + diffIndex(o.run.Bundle) + "\n" + mapBlock(p) + "\n" + sectionsText(sections)}
	c.check = func(reply []byte, lenient bool) string {
		x, findings := checkContext(reply, o.facts, lenient)
		if findings == "" {
			accepted = x
		}
		return findings
	}
	levelCtx, cancel := o.levelContext(ctx, LevelContext)
	defer cancel()
	reply, outcome, err := o.runCall(levelCtx, c)
	if reply == nil {
		o.record(LevelContext, "context", StatusFailed, reason(err, outcome))
		return
	}
	o.mu.Lock()
	o.context = accepted
	o.mu.Unlock()
	o.record(LevelContext, "context", StatusRan, "")
	o.publish()
}

// tileLevel fills one tile: the host's code excerpt, a library type's fill,
// or a native tile's agent.
func (o *orchestration) tileLevel(ctx context.Context, t reviewv2.Tile, owner string) {
	kind, ok := o.registry.Get(t.Type)
	switch {
	case !ok:
		t.State = reviewv2.TileFailed
		o.setTile(t)
		o.record(LevelTiles, t.ID, StatusFailed, "its type is not offered")
	case kind.Host:
		o.codeTile(t)
	case kind.Dedicated:
		o.dedicatedTile(ctx, t, kind, owner)
	default:
		o.nativeTile(ctx, t, kind, owner)
	}
	o.publish()
}

// codeData is a code tile's data before the host fills it: its first hunk
// cite, with the lines the section chose; false when it cites no hunk.
func codeData(cites []reviewv2.Anchor) (reviewv2.CodeData, bool) {
	for _, raw := range cites {
		var a anchor
		if json.Unmarshal(raw, &a) == nil && a.Type == "hunk" && a.ID != "" {
			data := reviewv2.CodeData{Hunk: a.ID}
			if len(a.Lines) == 2 {
				data.Lines = a.Lines
			}
			return data, true
		}
	}
	return reviewv2.CodeData{}, false
}

// setFocus keeps the lines a section highlights in a code tile until
// codeTile writes its data; the host keeps those within the excerpt. A
// pending tile keeps no data, so a draft leaves it pending.
func (o *orchestration) setFocus(tile string, focus []int) {
	if len(focus) == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.focus == nil {
		o.focus = map[string][]int{}
	}
	o.focus[tile] = focus
}

// codeTile is a code tile: its first hunk cite, with the lines the section
// chose and the ones it highlights, and its brief as its title. The host
// fills the text.
func (o *orchestration) codeTile(t reviewv2.Tile) {
	data, ok := codeData(t.Cites)
	if !ok {
		t.State = reviewv2.TileFailed
		o.setTile(t)
		o.record(LevelTiles, t.ID, StatusFailed, "a code tile needs a hunk")
		return
	}
	o.mu.Lock()
	data.Focus = o.focus[t.ID]
	o.mu.Unlock()
	t.Data, _ = json.Marshal(data)
	t.Title = cut(strings.TrimRight(clean(t.Shows), "."), reviewv2.MaxTileTitle)
	t.State = reviewv2.TileReady
	o.setTile(t)
	o.record(LevelTiles, t.ID, StatusSkipped, "the host fills a code tile")
}

// ownerOf is the text a tile stands beside, and the map for the overview's.
func (o *orchestration) ownerOf(owner string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch owner {
	case reviewv2.OwnerOverview:
		return mapBlock(o.plan)
	case reviewv2.OwnerContext:
		return ownerText(nil, o.context)
	}
	if s := o.sections[owner]; s != nil {
		copied := *s
		return ownerText(&copied, nil)
	}
	return ""
}

// nativeBrief shares only questions with other diagrams. All tiles of a
// section get their revised briefs before any of them starts drawing.
// A sibling's answer may still be pending or belong to a previous run.
func (o *orchestration) nativeBrief(t reviewv2.Tile, owner string) map[string]any {
	brief := map[string]any{"id": t.ID, "type": t.Type, "owner": owner, "shows": t.Shows, "hunks": hunkCites(t.Cites)}
	if owner == reviewv2.OwnerOverview {
		return brief // The main diagram receives the whole map.
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	var peers []string
	for _, other := range o.tiles {
		if other.ID == t.ID || other.Shows == "" {
			continue
		}
		switch other.Owner {
		case reviewv2.OwnerOverview:
			brief["overview_shows"] = other.Shows
		case owner:
			peers = append(peers, other.Shows)
		}
	}
	if len(peers) > 0 {
		brief["alongside"] = peers
	}
	return brief
}

// nativeTile draws a native tile through the shared tile prompt with its
// type's part and schema.
func (o *orchestration) nativeTile(ctx context.Context, t reviewv2.Tile, kind TileType, owner string) {
	brief := o.nativeBrief(t, owner)
	input := basics(o.run.Bundle, o.run.Worktree, false) + "\n" + diffIndex(o.run.Bundle) + "\nThe tile (model-written brief): " + jsonText(brief) + "\n\nWhat it stands beside:\n" + o.ownerOf(owner) + "\n"
	instructions := o.prompt.Tile + "\n" + kind.Fill(o.prompt) + "\nYour reply's schema file: `" + agent.TaskSchemaFile(label("tile", t.ID)) + "`.\n"
	var drawn reviewv2.Tile
	c := call{level: LevelTiles, id: t.ID, label: label("tile", t.ID), instructions: instructions, input: input, schema: kind.Schema}
	c.check = func(reply []byte, lenient bool) string {
		x, findings := checkNative(reply, kind.Name, t.Cites, o.facts, lenient)
		if findings == "" {
			drawn = x
		}
		return findings
	}
	levelCtx, cancel := o.levelContext(ctx, LevelTiles)
	defer cancel()
	reply, outcome, err := o.runCall(levelCtx, c)
	if reply == nil {
		t.State = reviewv2.TileFailed
		o.setTile(t)
		o.record(LevelTiles, t.ID, StatusFailed, reason(err, outcome))
		return
	}
	t.Title, t.Caption, t.Data, t.State = drawn.Title, drawn.Caption, drawn.Data, reviewv2.TileReady
	if len(drawn.Cites) > 0 {
		t.Cites = drawn.Cites
	}
	o.setTile(t)
	o.record(LevelTiles, t.ID, StatusRan, "")
}

// dedicatedTile fills a library or saved type through the library's fill
// path, with the tile's brief and owner.
func (o *orchestration) dedicatedTile(ctx context.Context, t reviewv2.Tile, kind TileType, owner string) {
	levelCtx, cancel := o.levelContext(ctx, LevelTiles)
	defer cancel()
	select {
	case o.sem <- struct{}{}:
	case <-levelCtx.Done():
		t.State = reviewv2.TileFailed
		o.setTile(t)
		o.record(LevelTiles, t.ID, StatusFailed, "the level's time ran out")
		return
	}
	budgets := o.budget.take(2)
	started := timeNow()
	prompts := o.run.FillPrompts
	if prompts == nil {
		prompts = fillPrompts{}
	}
	result := o.run.Generator.FillTile(levelCtx, agent.FillTileRun{
		Bundle: o.run.Bundle, Directory: o.dir, Entry: *kind.Entry, Prompts: prompts, Budgets: budgets, Redactor: o.redactor,
		Endpoint: o.run.Endpoint, Hunks: hunkCites(t.Cites), Brief: t.Shows, Owner: o.ownerOf(owner), Label: label("tile", t.ID),
		MCP: o.run.MCP, Shell: o.run.Shell, ReadDirs: readDirs(o.run.Worktree), Tools: o.tools,
	})
	<-o.sem
	o.budget.give(2, budgets, result.Outcome)
	o.account(LevelTiles, result.Outcome, started)
	if o.run.Record != nil {
		o.mu.Lock()
		o.run.Record(Call{Level: LevelTiles, ID: t.ID, Pass: 1, Prompt: "library fill of " + kind.Name, Input: t.Shows, Reply: result.Data, Findings: result.Reason})
		o.mu.Unlock()
	}
	switch result.State {
	case agent.FillReady:
		t.Title, t.Data, t.Definition, t.State = kind.Entry.Definition.Title, result.Data, kind.Entry.Encoded, reviewv2.TileReady
		o.setTile(t)
		o.record(LevelTiles, t.ID, StatusRan, "")
	case agent.FillNotApplies:
		o.dropTile(t.ID)
		o.record(LevelTiles, t.ID, StatusSkipped, "the type does not apply")
	default:
		t.State = reviewv2.TileFailed
		o.setTile(t)
		o.record(LevelTiles, t.ID, StatusFailed, result.Reason)
	}
}

// overviewLevel writes the overview by resuming the map's session, or in a
// fresh call with the map in its input. Either revises a previous
// baum.review/2 version's overview, unless NoReuse. A failed overview falls
// back.
func (o *orchestration) overviewLevel(ctx context.Context) {
	o.step("Writing the overview")
	o.mu.Lock()
	p := o.plan
	sections := o.orderedSections()
	tiles := slices.Clone(o.tiles)
	session := o.mapSession
	o.mu.Unlock()
	results := overviewInput(sections, tiles, o.run.Bundle)
	if !o.run.NoReuse {
		if prev := previousOverview(o.run.Previous); prev != "" {
			results += "\n" + prev
		}
	}
	o.budget.expect(3, 1)
	var accepted overviewResult
	check := func(reply []byte, lenient bool) string {
		r, findings := checkOverview(reply, o.facts, sections, tiles, lenient)
		if findings == "" {
			accepted = r
		}
		return findings
	}
	levelCtx, cancel := o.levelContext(ctx, LevelOverview)
	defer cancel()
	if o.run.Unit != nil {
		// The wait leaves the overview at least three quarters of its time.
		wait := UnitWait
		if deadline, ok := levelCtx.Deadline(); ok {
			wait = min(wait, time.Until(deadline)/4)
		}
		unitCtx, stop := context.WithTimeout(levelCtx, wait)
		if unit := o.run.Unit(unitCtx); unit != "" {
			results += "\n" + unit
		}
		stop()
	}
	var reply []byte
	var outcome agent.Outcome
	var err error
	if session != "" && agent.KeepsSessions(o.run.Generator.Backend) {
		c := call{level: LevelOverview, id: "overview", label: "overview", resume: session, schema: OverviewSchema(), check: check,
			instructions: "You wrote the map of this pull request earlier in this session; the other calls are done.\n\n" + o.prompt.Overview,
			input:        results}
		reply, outcome, err = o.runCall(levelCtx, c)
	}
	if reply == nil && levelCtx.Err() == nil {
		c := call{level: LevelOverview, id: "overview", label: "overview", schema: OverviewSchema(), check: check,
			instructions: o.prompt.Overview,
			input:        basics(o.run.Bundle, o.run.Worktree, true) + "\n" + diffIndex(o.run.Bundle) + "\n" + mapBlock(p) + "\n" + results}
		reply, outcome, err = o.runCall(levelCtx, c)
	}
	if reply == nil {
		o.record(LevelOverview, "overview", StatusFailed, reason(err, outcome))
		return
	}
	o.mu.Lock()
	o.overview = &accepted
	o.mu.Unlock()
	o.record(LevelOverview, "overview", StatusRan, "")
}

// orderedSections are the sections in the map's order. o.mu is held.
func (o *orchestration) orderedSections() []reviewv2.Section {
	out := make([]reviewv2.Section, 0, len(o.plan.Sections))
	for _, s := range o.plan.Sections {
		if sec := o.sections[s.ID]; sec != nil {
			out = append(out, *sec)
		}
	}
	return out
}

// document is the authored document so far; final settles what is still
// pending (failed) and falls back for an overview that failed.
func (o *orchestration) document(final bool) reviewv2.Document {
	o.mu.Lock()
	defer o.mu.Unlock()
	doc := reviewv2.Document{Schema: reviewv2.Name, Sections: o.orderedSections(), Tiles: slices.Clone(o.tiles), Context: o.context,
		Overview: reviewv2.Overview{Screenshots: []string{}, Intent: []reviewv2.Intent{}}}
	doc.Summary = reviewv2.Summary{Title: o.run.Bundle.PullRequest.Title, ChangeKind: o.plan.ChangeKind}
	if final {
		for i := range doc.Sections {
			if doc.Sections[i].Details == "pending" {
				doc.Sections[i].Details = "failed"
			}
		}
		for i := range doc.Tiles {
			if doc.Tiles[i].State == reviewv2.TilePending {
				doc.Tiles[i].State = reviewv2.TileFailed
			}
		}
	}
	for i := range doc.Sections {
		s := &doc.Sections[i]
		if s.Body == nil {
			s.Body = []reviewv2.Block{}
		}
		if s.Risks == nil {
			s.Risks = []reviewv2.Risk{}
		}
	}
	switch {
	case o.overview != nil:
		doc.Summary.Text, doc.Summary.Verdict, doc.Summary.RiskWhy = o.overview.Text, o.overview.Verdict, o.overview.RiskWhy
		doc.Overview = o.overview.Overview
	case final:
		doc.Summary.Text, doc.Summary.Verdict, doc.Summary.RiskWhy = fallbackOverview(doc.Sections)
	}
	if final && doc.Overview.Diagram == nil {
		doc.Overview.Diagram = mainDiagram(doc.Tiles)
	}
	gen := o.out.Generation
	gen.Sections, gen.Tiles = cloneRecords(gen.Sections), cloneRecords(gen.Tiles)
	doc.Generation = &gen
	return doc
}

func cloneRecords(m map[string]reviewv2.CallRecord) map[string]reviewv2.CallRecord {
	if m == nil {
		return nil
	}
	out := make(map[string]reviewv2.CallRecord, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// fallbackOverview is the overview of a run whose overview failed: the
// sections' gists as the lede, look first without points, the reason of
// the highest level as why.
func fallbackOverview(sections []reviewv2.Section) (string, *reviewv2.Verdict, string) {
	var gists []string
	why, best := "", 0
	for _, s := range sections {
		if s.Gist != "" && s.Kind != "mechanical" {
			gists = append(gists, strings.TrimRight(s.Gist, ".")+".")
		}
		if s.Level != nil && *s.Level > best && len(s.LevelReasons) > 0 {
			best, why = *s.Level, s.LevelReasons[0].Text
		}
	}
	if len(gists) == 0 {
		for _, s := range sections {
			if s.Gist != "" {
				gists = append(gists, strings.TrimRight(s.Gist, ".")+".")
			}
		}
	}
	return strings.Join(gists, " "), &reviewv2.Verdict{Decision: "look_first", Points: []reviewv2.VerdictPoint{}}, why
}

// mainDiagram is the overview's diagram when the overview names none: its
// own tile when ready, else the first ready native section tile, else none.
func mainDiagram(tiles []reviewv2.Tile) *string {
	for _, t := range tiles {
		if t.Owner == reviewv2.OwnerOverview && t.State == reviewv2.TileReady {
			id := t.ID
			return &id
		}
	}
	for _, t := range tiles {
		if t.State == reviewv2.TileReady && slices.Contains(view.NativeTypes, t.Type) && t.Owner != reviewv2.OwnerContext {
			id := t.ID
			return &id
		}
	}
	return nil
}

// complete completes a document (Run.Complete or reviewv2.Complete).
func (o *orchestration) complete(doc reviewv2.Document) (reviewv2.Document, error) {
	complete := o.run.Complete
	if complete == nil {
		complete = reviewv2.Complete
	}
	in := o.run.CompleteInput
	o.mu.Lock()
	model := o.out.Model
	o.mu.Unlock()
	if model != "" && len(in.Generator) > 0 {
		var gen map[string]any
		if json.Unmarshal(in.Generator, &gen) == nil {
			gen["model"] = model
			if encoded, err := json.Marshal(gen); err == nil {
				in.Generator = encoded
			}
		}
	}
	return complete(doc, in)
}

// publish asks for a draft of the document so far; the drafts goroutine
// coalesces requests that land while one is delivered.
func (o *orchestration) publish() {
	if o.drafts == nil {
		return
	}
	select {
	case o.drafts <- struct{}{}:
	default:
	}
}

func (o *orchestration) deliverDrafts() {
	defer close(o.draftsDone)
	for range o.drafts {
		func() {
			defer func() { _ = recover() }()
			if doc, err := o.complete(o.document(false)); err == nil {
				o.run.Draft(doc)
			}
		}()
	}
}

func (o *orchestration) stopDrafts() {
	if o.drafts == nil {
		return
	}
	close(o.drafts)
	<-o.draftsDone
	o.drafts = nil
}

// workspaceSection says where the calls run: a git worktree at the head,
// with the merge base named, or the unpacked trees; and whether they may run
// commands that read.
func workspaceSection(w Worktree, group, shell bool) string {
	var b strings.Builder
	b.WriteString("## Your workspace\n\n")
	switch {
	case group:
		b.WriteString("Your working directory holds, for each pull request of the review, `members/<number>/head/`, the repository at its head, and `members/<number>/merge-base/`, the repository at its merge base (both without git history); `members.json`, the pull requests' own reviews in brief; and `bundle.json`, the pull requests together as one JSON document. Paths you write stay repository-relative, without the `members/<number>/head/` prefix.\n")
	case w.Dir != "":
		fmt.Fprintf(&b, "Your working directory is a git worktree of the repository at the pull request's head (`%s`), with its full history. The merge base is `%s`: `git diff %s..HEAD` is the pull request's change, and `git log`, `git show` and `git blame` work as in any clone. `bundle.json` beside the code holds the pull request as one JSON document.\n", short(w.Head), short(w.MergeBase), short(w.MergeBase))
	default:
		b.WriteString("Your working directory holds `head/`, the repository at the pull request's head, `merge-base/`, the repository at its merge base (both without git history), and `bundle.json`, the pull request as one JSON document.\n")
	}
	if shell {
		b.WriteString("\nYou may use git and the shell to read freely (git, rg, ls, cat, find and the like), as much as the work needs. Commands run in a sandbox that writes nowhere outside the working directory and has no network; do not run tests or builds.\n")
	}
	return b.String()
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// fillPrompts stand in for a run without Run.FillPrompts: a dedicated tile
// then fails, and the run goes on.
type fillPrompts struct{}

func (fillPrompts) TileAnalysisInstructions(context.Context, string) (agent.TileAnalysisPrompt, error) {
	return agent.TileAnalysisPrompt{}, fmt.Errorf("no library fill prompt")
}
