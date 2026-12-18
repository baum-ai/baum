package orchestrate

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/baum-ai/baum/reviewv2"
	"github.com/baum-ai/baum/tiles/view"
)

// The replies of the levels, as the model writes them.

type mapReply struct {
	ChangeKind string        `json:"change_kind"`
	Sections   []mapSection  `json:"sections"`
	Tiles      []plannedTile `json:"tiles"`
}

type mapSection struct {
	ID           string        `json:"id"`
	Title        string        `json:"title"`
	Kind         string        `json:"kind"`
	Hunks        []string      `json:"hunks"`
	Gist         string        `json:"gist"`
	Scope        *string       `json:"scope"`
	Level        *int          `json:"level"`
	LevelReasons []reasonReply `json:"level_reasons"`
}

type reasonReply struct {
	Text  string            `json:"text"`
	Cites []json.RawMessage `json:"cites"`
}

type plannedTile struct {
	ID    string   `json:"id"`
	Type  string   `json:"type"`
	Owner string   `json:"owner"`
	Shows string   `json:"shows"`
	Hunks []string `json:"hunks"`
}

type sectionReply struct {
	Keep    bool         `json:"keep"`
	Body    []blockReply `json:"body"`
	Risks   []riskReply  `json:"risks"`
	Tiles   []tileBrief  `json:"tiles"`
	Propose *proposal    `json:"propose"`
}

// blockReply is one block of a section's body as the model writes it: the
// fields its type does not use are null.
type blockReply struct {
	Type  string       `json:"type"`
	Title *string      `json:"title"`
	Kind  *string      `json:"kind"`
	Text  *string      `json:"text"`
	Items []pointReply `json:"items"`
	Tile  *string      `json:"tile"`
}

type pointReply struct {
	Text  string            `json:"text"`
	More  *string           `json:"more"`
	Tone  *string           `json:"tone"`
	Cites []json.RawMessage `json:"cites"`
}

type riskReply struct {
	ID       string            `json:"id"`
	Tier     string            `json:"tier"`
	Category string            `json:"category"`
	Text     string            `json:"text"`
	Cites    []json.RawMessage `json:"cites"`
}

// tileBrief is a section's word on a planned tile. Focus is a code tile's
// new-side lines that matter most, which the page highlights.
type tileBrief struct {
	ID     string            `json:"id"`
	Shows  string            `json:"shows"`
	Cites  []json.RawMessage `json:"cites"`
	Focus  []int             `json:"focus"`
	Drop   bool              `json:"drop"`
	Reason *string           `json:"reason"`
}

type proposal struct {
	ID    string            `json:"id"`
	Type  string            `json:"type"`
	Shows string            `json:"shows"`
	Cites []json.RawMessage `json:"cites"`
	Focus []int             `json:"focus"`
}

type contextReply struct {
	Area      contextPart `json:"area"`
	ReachedBy contextPart `json:"reached_by"`
	Contracts contextPart `json:"contracts"`
	Related   contextPart `json:"related"`
}

type contextPart struct {
	Text  string   `json:"text"`
	Files []string `json:"files"`
}

type overviewReply struct {
	Summary string `json:"summary"`
	Verdict struct {
		Decision string `json:"decision"`
		Text     string `json:"text"`
		Points   []struct {
			Text    string  `json:"text"`
			Section *string `json:"section"`
			When    string  `json:"when"`
			Detail  *string `json:"detail"`
			Link    *struct {
				Label string `json:"label"`
				URL   string `json:"url"`
			} `json:"link"`
		} `json:"points"`
	} `json:"verdict"`
	RiskWhy     string   `json:"risk_why"`
	Screenshots []string `json:"screenshots"`
	Videos      []string `json:"videos"`
	Diagram     *string  `json:"diagram"`
	Intent      []struct {
		Session string `json:"session"`
		Prompt  int    `json:"prompt"`
		Asked   string `json:"asked"`
		Got     string `json:"got"`
	} `json:"intent"`
}

var (
	sectionID = regexp.MustCompile(`^sec_[a-z0-9_]{1,60}$`)
	tileID    = regexp.MustCompile(`^tl_[a-z0-9_]{1,60}$`)
	riskID    = regexp.MustCompile(`^rsk_[a-z0-9_]{1,60}$`)
)

// decode reads a reply into its type, or says why it does not.
func decode(reply []byte, into any) string {
	if err := json.Unmarshal(reply, into); err != nil {
		return "/: the reply does not have its schema's shape: " + err.Error()
	}
	return ""
}

// plan is an accepted map.
type plan struct {
	ChangeKind string
	Sections   []reviewv2.Section
	Tiles      []reviewv2.Tile
	// Hunks are the hunks each planned tile rests on, by tile ID.
	Hunks map[string][]string
}

// checkMap checks a map against the pull request and the registry: every
// hunk in a section, ids and owners that exist, the limits of every text.
// It returns the plan, and the findings that send it back.
func checkMap(reply []byte, f *facts, r *Registry, lenient bool) (plan, string) {
	var m mapReply
	if problem := decode(reply, &m); problem != "" {
		return plan{}, problem
	}
	c := &checker{lenient: lenient, members: f.members}
	p := plan{ChangeKind: m.ChangeKind, Hunks: map[string][]string{}}
	if !slices.Contains(reviewv2.ChangeKinds, m.ChangeKind) {
		c.add("/change_kind", "must be one of %s", strings.Join(reviewv2.ChangeKinds, ", "))
	}
	ids := map[string]bool{}
	covered := map[string]bool{}
	mechanical := 0
	for i, s := range m.Sections {
		at := fmt.Sprintf("/sections/%d", i)
		if !sectionID.MatchString(s.ID) {
			c.add(at+"/id", "must be sec_ and a slug of lowercase letters, digits and underscores")
		}
		if ids[s.ID] {
			c.add(at+"/id", "%s is another section's id", s.ID)
		}
		ids[s.ID] = true
		section := reviewv2.Section{ID: s.ID, Kind: s.Kind, Hunks: []string{}, LevelReasons: []reviewv2.LevelReason{}, Body: []reviewv2.Block{}, Risks: []reviewv2.Risk{}}
		section.Title = c.title(at+"/title", s.Title, reviewv2.MaxTitle)
		section.Gist = c.completeText(at+"/gist", s.Gist, reviewv2.MaxGist, true)
		if s.Scope != nil {
			section.Scope = c.text(at+"/scope", *s.Scope, reviewv2.MaxScope, false)
		}
		for _, h := range s.Hunks {
			if _, ok := f.hunks[h]; !ok {
				c.add(at+"/hunks", "%s is not a hunk of this pull request", h)
				continue
			}
			if !slices.Contains(section.Hunks, h) {
				section.Hunks = append(section.Hunks, h)
			}
			covered[h] = true
		}
		switch s.Kind {
		case "mechanical":
			mechanical++
		case "logical":
			if len(section.Hunks) > 0 {
				if s.Level == nil || *s.Level < 1 || *s.Level > 5 {
					c.add(at+"/level", "a logical section with hunks needs a level from 1 to 5")
				} else {
					level := *s.Level
					section.Level = &level
				}
				if len(s.LevelReasons) == 0 {
					c.add(at+"/level_reasons", "a logical section with hunks needs one to three reasons for its level")
				}
				for j, reason := range s.LevelReasons {
					text := c.completeText(fmt.Sprintf("%s/level_reasons/%d/text", at, j), reason.Text, reviewv2.MaxLevelReason, true)
					kept, _ := f.cites(reason.Cites)
					section.LevelReasons = append(section.LevelReasons, reviewv2.LevelReason{Text: text, Cites: kept})
				}
			}
		}
		p.Sections = append(p.Sections, section)
	}
	if mechanical > 1 {
		c.add("/sections", "has %d mechanical sections; put every mechanical hunk in one", mechanical)
	}
	var missing []string
	for _, h := range f.order {
		if !covered[h] && !f.refs.Context[h] {
			missing = append(missing, h)
		}
	}
	if len(missing) > 0 {
		shown := missing[:min(len(missing), 30)]
		c.add("/sections", "these hunks are in no section; put each in the section of the behaviour it serves: %s", strings.Join(shown, ", "))
	}
	p.Tiles, p.Hunks = checkPlannedTiles(c, m.Tiles, ids, f, r)
	c.merge(reviewv2.CheckMap(p.ChangeKind, p.Sections, p.Tiles, f.refsFor(r)))
	if len(c.findings) > 0 {
		return p, c.String()
	}
	return p, ""
}

// checkPlannedTiles checks the map's tiles: at most reviewv2.MaxTiles, one owned by
// the overview, MaxSectionTiles per section, types and hunks that exist.
func checkPlannedTiles(c *checker, planned []plannedTile, sections map[string]bool, f *facts, r *Registry) ([]reviewv2.Tile, map[string][]string) {
	out := []reviewv2.Tile{}
	hunks := map[string][]string{}
	if len(planned) > reviewv2.MaxTiles {
		c.add("/tiles", "has %d tiles; plan at most %d, only where a tile shows what text cannot", len(planned), reviewv2.MaxTiles)
	}
	owned := map[string]int{}
	seen := map[string]bool{}
	for i, t := range planned {
		at := fmt.Sprintf("/tiles/%d", i)
		if !tileID.MatchString(t.ID) || seen[t.ID] {
			c.add(at+"/id", "must be tl_ and a slug no other tile has")
		}
		seen[t.ID] = true
		if _, ok := r.Get(t.Type); !ok {
			c.add(at+"/type", "%s is not an offered type", t.Type)
		}
		switch {
		case t.Owner == reviewv2.OwnerOverview || t.Owner == reviewv2.OwnerContext:
		case sections[t.Owner]:
		default:
			c.add(at+"/owner", "must be a section id, overview or context")
		}
		owned[t.Owner]++
		if t.Owner == reviewv2.OwnerOverview && owned[t.Owner] == 2 {
			c.add(at+"/owner", "the overview has one main diagram at most")
		}
		if sections[t.Owner] && owned[t.Owner] == MaxSectionTiles+1 {
			c.add(at+"/owner", "%s has more than %d tiles; keep the ones that explain most", t.Owner, MaxSectionTiles)
		}
		shows := c.text(at+"/shows", t.Shows, reviewv2.MaxShows, true)
		var rests []string
		for _, h := range t.Hunks {
			if _, ok := f.hunks[h]; ok && !slices.Contains(rests, h) {
				rests = append(rests, h)
			}
		}
		if sections[t.Owner] && len(rests) == 0 {
			c.add(at+"/hunks", "a section's tile rests on at least one of the pull request's hunks")
		}
		hunks[t.ID] = rests
		out = append(out, reviewv2.Tile{ID: t.ID, Type: t.Type, Owner: t.Owner, Shows: shows, Cites: hunkAnchors(rests), State: reviewv2.TilePending})
	}
	return out, hunks
}

// sectionResult is a written section: its body and risks and what it asks
// of its tiles.
type sectionResult struct {
	Body    []reviewv2.Block
	Risks   []reviewv2.Risk
	Briefs  map[string]tileBrief
	Propose *reviewv2.Tile
	// ProposeFocus is a proposed code tile's focus lines.
	ProposeFocus []int
	Dropped      map[string]string
	// Kept is a reply that kept the previous version's body and risks.
	Kept bool
	// Rechecked is a reply sent back for previous claims it repeats over
	// changed code (unrevisedClaims).
	Rechecked bool
}

// checkSection checks a section agent's reply. taken are the IDs of the
// tiles the document already has, which a proposed tile's ID may not repeat
// (it is made unique). rev is the section's previous text and its hunks'
// statuses when the agent was given them to revise, else nil; fixed are the
// IDs of risks fixed in an earlier version, which a risk may not take.
//
// A tile block must name a tile of this section that is kept: planned and
// not dropped by this reply, or the tile it proposes. One that names
// anything else is dropped, and a tile the body places twice is placed
// where it first is.
//
// A reply that keeps (keep, with no body or risks) takes the previous body
// and risks as they are, its tiles and proposal checked as any reply's. It
// is sent back when there is no previous text, when the change is not only
// added code (reviewv2.Revised.Additive: what the text describes may have
// changed even where it cites nothing), or when the text cites a hunk the
// section no longer has; the agent then writes the section.
//
// A revision that repeats word for word a previous point or risk resting on
// a gone hunk, now citing a new one, is sent back once to re-check it
// (unrevisedClaims) when recheck is set and the pass is not lenient; the
// caller clears recheck once a reply was (sectionResult.Rechecked), so the
// same text on a later pass is taken as checked.
func checkSection(reply []byte, section reviewv2.Section, rev *reviewv2.Revised, fixed []string, planned []reviewv2.Tile, taken map[string]bool, f *facts, r *Registry, lenient, recheck bool) (sectionResult, string) {
	var s sectionReply
	if problem := decode(reply, &s); problem != "" {
		return sectionResult{}, problem
	}
	c := &checker{lenient: lenient, members: f.members}
	out := sectionResult{Briefs: map[string]tileBrief{}, Dropped: map[string]string{}, Body: []reviewv2.Block{}, Risks: []reviewv2.Risk{}}
	if s.Keep {
		switch {
		case rev == nil:
			c.add("/keep", "there is no previous version of this section to keep; set keep to false and write the body and risks")
		case len(s.Body) > 0 || len(s.Risks) > 0:
			c.add("/keep", "keep takes the previous body and risks as they were; leave body and risks empty, or set keep to false and write them all")
		case !rev.Additive():
			c.add("/keep", "the code this text describes changed (hunks of the previous version are moved or gone, none is unchanged, or risks came with joined code); set keep to false and write the section, copying word for word what still holds")
		default:
			out.Kept = true
		}
		if !out.Kept {
			return out, c.String()
		}
	}
	slug := strings.TrimPrefix(section.ID, "sec_")
	ids := map[string]bool{}
	for i, risk := range s.Risks {
		at := fmt.Sprintf("/risks/%d", i)
		// The last pass renames a risk that takes a fixed ID rather than
		// lose the section over it.
		if slices.Contains(fixed, risk.ID) && lenient {
			id := risk.ID
			for n := 2; slices.Contains(fixed, risk.ID) || ids[risk.ID] || slices.ContainsFunc(s.Risks, func(r riskReply) bool { return r.ID == risk.ID }); n++ {
				risk.ID = fmt.Sprintf("%s_%d", id, n)
			}
		}
		switch {
		case !riskID.MatchString(risk.ID) || ids[risk.ID]:
			c.add(at+"/id", "must be rsk_ and a slug no other risk of the section has")
		case slices.Contains(fixed, risk.ID):
			c.add(at+"/id", "%s is a risk fixed in an earlier version; give this risk a new ID", risk.ID)
		}
		ids[risk.ID] = true
		if !slices.Contains(reviewv2.RiskTiers, risk.Tier) {
			c.add(at+"/tier", "must be one of %s", strings.Join(reviewv2.RiskTiers, ", "))
		}
		body := c.completeText(at+"/text", risk.Text, reviewv2.MaxRiskText, true)
		kept, _ := f.cites(risk.Cites)
		if len(hunkCites(kept)) == 0 {
			c.add(at+"/cites", "a risk cites at least one hunk of the pull request at the lines responsible")
		}
		out.Risks = append(out.Risks, reviewv2.Risk{ID: risk.ID, Tier: risk.Tier, Category: risk.Category, Text: body, Cites: kept})
	}
	plannedIDs := map[string]reviewv2.Tile{}
	for _, t := range planned {
		plannedIDs[t.ID] = t
	}
	for i, brief := range s.Tiles {
		at := fmt.Sprintf("/tiles/%d", i)
		t, ok := plannedIDs[brief.ID]
		if !ok {
			continue
		}
		if brief.Drop {
			reason := "the section agent dropped it"
			if brief.Reason != nil {
				reason = clean(*brief.Reason)
			}
			out.Dropped[brief.ID] = cut(reason, MaxReasonText)
			continue
		}
		if t.Type == TypeCode {
			brief.Shows = c.title(at+"/shows", brief.Shows, reviewv2.MaxTileTitle)
		} else {
			brief.Shows = c.text(at+"/shows", brief.Shows, reviewv2.MaxShows, true)
		}
		brief.Cites, _ = f.cites(brief.Cites)
		out.Briefs[brief.ID] = brief
	}
	// placeable are the tiles a tile block may name, by the ID the model
	// wrote: the section's planned tiles it did not drop, and its proposal.
	placeable := map[string]string{}
	for _, t := range planned {
		if _, dropped := out.Dropped[t.ID]; !dropped {
			placeable[t.ID] = t.ID
		}
	}
	if p := s.Propose; p != nil {
		t, ok := r.Get(p.Type)
		if !ok {
			c.add("/propose/type", "%s is not an offered type", p.Type)
		} else {
			shows := c.text("/propose/shows", p.Shows, reviewv2.MaxShows, true)
			kept, _ := f.cites(p.Cites)
			if len(hunkCites(kept)) == 0 {
				c.add("/propose/cites", "a proposed tile cites at least one hunk")
			}
			id := p.ID
			if !tileID.MatchString(id) {
				id = "tl_" + slug + "_more"
			}
			final := id
			for n := 2; taken[final] || plannedIDs[final].ID != ""; n++ {
				final = fmt.Sprintf("%s_%d", id, n)
			}
			// A body that names the ID the model gave places the proposal,
			// unless that ID is one of the section's planned tiles.
			if _, isPlanned := plannedIDs[p.ID]; !isPlanned {
				placeable[p.ID] = final
			}
			out.Propose = &reviewv2.Tile{ID: final, Type: t.Name, Owner: section.ID, Shows: shows, Cites: kept, State: reviewv2.TilePending}
			if t.Name == TypeCode {
				out.ProposeFocus = p.Focus
			}
		}
	}
	placed := map[string]bool{}
	if out.Kept {
		var outside []string
		out.Body, out.Risks = keptText(rev.Previous, section.Hunks, placeable, f, &outside)
		if len(outside) > 0 {
			c.add("/keep", "the previous text cites hunks this section no longer has (%s); set keep to false and write the section, keeping what still holds word for word and citing the current hunks", strings.Join(outside, ", "))
		}
		// The previous text passed these checks when it was written: only
		// what is wrong with its structure now sends the keep back.
		kept := &checker{lenient: true}
		kept.merge(reviewv2.CheckSection(reviewv2.Section{ID: section.ID, Kind: section.Kind, Body: out.Body, Risks: out.Risks}, f.refs))
		c.findings = append(c.findings, kept.findings...)
		if len(c.findings) > 0 {
			return out, c.String()
		}
		out.Body, _ = reviewv2.CheckBody(out.Body, f.refs)
		return out, ""
	}
	for i, block := range s.Body {
		at := fmt.Sprintf("/body/%d", i)
		b := reviewv2.Block{Type: block.Type}
		switch block.Type {
		case reviewv2.BlockProse, reviewv2.BlockNote:
			limit := reviewv2.MaxProse
			if block.Type == reviewv2.BlockNote {
				limit = reviewv2.MaxNote
			}
			b.Text = c.inline(at+"/text", deref(block.Text), limit, false)
			if b.Text == "" {
				continue
			}
			b.Title = c.inline(at+"/title", deref(block.Title), reviewv2.MaxBlockTitle, false)
			if block.Type == reviewv2.BlockNote {
				b.Kind = deref(block.Kind)
			}
		case reviewv2.BlockPoints:
			b.Title = c.inline(at+"/title", deref(block.Title), reviewv2.MaxBlockTitle, false)
			for j, item := range block.Items {
				pat := fmt.Sprintf("%s/items/%d", at, j)
				point := reviewv2.Point{Text: c.inline(pat+"/text", item.Text, reviewv2.MaxPoint, false), More: c.inline(pat+"/more", deref(item.More), reviewv2.MaxPointDetail, false), Tone: deref(item.Tone)}
				if point.Text == "" {
					continue
				}
				point.Cites, _ = f.cites(item.Cites)
				b.Items = append(b.Items, point)
			}
			if len(b.Items) == 0 {
				continue
			}
		case reviewv2.BlockTile:
			id, ok := placeable[deref(block.Tile)]
			if !ok || placed[id] {
				continue
			}
			placed[id] = true
			b.Tile = id
		default:
			continue
		}
		out.Body = append(out.Body, b)
	}
	if rev != nil && recheck && !lenient {
		if paths, claims := unrevisedClaims(s, *rev); len(claims) > 0 {
			out.Rechecked = true
			c.add(strings.Join(paths, ", "), "%s; read the new hunk and confirm each claim still holds: rewrite what changed in meaning even if no number or name changed (a deadline that became an idle timeout, a bound that no longer bounds), and send the text again as it is only if all of it still holds", strings.Join(claims, "; "))
		}
	}
	c.merge(reviewv2.CheckSection(reviewv2.Section{ID: section.ID, Kind: section.Kind, Body: out.Body, Risks: out.Risks}, f.refs))
	if len(c.findings) > 0 {
		return out, c.String()
	}
	// What the checks let through is capped: blocks at MaxBlocks, points at
	// MaxPoints.
	out.Body, _ = reviewv2.CheckBody(out.Body, f.refs)
	return out, ""
}

// unrevisedClaims are the points and risks of a revision's reply (their
// paths, and each described) whose text is a previous point's or risk's
// word for word (whitespace aside) that cited a gone hunk, whatever they
// cite now: the code they described changed, but the claims may no longer
// hold. Prose and note blocks, which cite nothing, are only marked in the
// input.
func unrevisedClaims(s sectionReply, rev reviewv2.Revised) (paths, claims []string) {
	stale := map[string][]string{}
	note := func(text string, cites []reviewv2.Anchor) {
		if code, gone, _ := claimCode(reviewv2.CitedHunks(cites), rev); code == codeChanged && len(gone) > 0 {
			key := sameText(text)
			for _, h := range gone {
				if !slices.Contains(stale[key], h) {
					stale[key] = append(stale[key], h)
				}
			}
		}
	}
	for _, b := range rev.Previous.Body {
		for _, p := range b.Items {
			note(p.Text, p.Cites)
		}
	}
	for _, risk := range rev.Previous.Risks {
		note(risk.Text, risk.Cites)
	}
	if len(stale) == 0 {
		return nil, nil
	}
	check := func(path, text string, cites []json.RawMessage) {
		gone, ok := stale[sameText(text)]
		if !ok {
			return
		}
		now := "it cites no hunk now"
		if cited := hunkCites(cites); len(cited) > 0 {
			now = "now " + strings.Join(cited, ", ")
		}
		paths = append(paths, path)
		claims = append(claims, fmt.Sprintf("%q is the previous text unchanged, but the code it described changed (%s gone, %s)", clean(text), strings.Join(gone, ", "), now))
	}
	for i, b := range s.Body {
		for j, p := range b.Items {
			check(fmt.Sprintf("/body/%d/items/%d/text", i, j), p.Text, p.Cites)
		}
	}
	for i, risk := range s.Risks {
		check(fmt.Sprintf("/risks/%d/text", i), risk.Text, risk.Cites)
	}
	return paths, claims
}

// sameText is a text as unrevisedClaims compares it: clean, whitespace
// folded.
func sameText(s string) string {
	return strings.Join(strings.Fields(clean(s)), " ")
}

// keptText is a kept section's previous body and risks as this version
// holds them: cites to what the pull request still has (cited hunks that
// are not among hunks, the section's now, are added to outside), and tile
// blocks only for placeable tiles.
func keptText(previous reviewv2.Section, hunks []string, placeable map[string]string, f *facts, outside *[]string) ([]reviewv2.Block, []reviewv2.Risk) {
	resolve := func(in []json.RawMessage) []json.RawMessage {
		for _, id := range hunkCites(in) {
			if !slices.Contains(hunks, id) && !slices.Contains(*outside, id) {
				*outside = append(*outside, id)
			}
		}
		kept, _ := f.cites(in)
		return kept
	}
	body := []reviewv2.Block{}
	placed := map[string]bool{}
	for _, b := range previous.Body {
		if b.Type == reviewv2.BlockTile {
			id, ok := placeable[b.Tile]
			if !ok || placed[id] {
				continue
			}
			placed[id] = true
			b.Tile = id
		}
		b.Items = slices.Clone(b.Items)
		for i := range b.Items {
			b.Items[i].Cites = resolve(b.Items[i].Cites)
		}
		body = append(body, b)
	}
	risks := []reviewv2.Risk{}
	for _, r := range previous.Risks {
		r.Cites = resolve(r.Cites)
		risks = append(risks, r)
	}
	return body, risks
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// checkContext checks the context agent's reply: area written, every part
// within its limits and its files in the checkout (others are dropped).
func checkContext(reply []byte, f *facts, lenient bool) (*reviewv2.Context, string) {
	var x contextReply
	if problem := decode(reply, &x); problem != "" {
		return nil, problem
	}
	c := &checker{lenient: lenient, members: f.members}
	part := func(name string, p contextPart, required bool) reviewv2.ContextPart {
		out := reviewv2.ContextPart{Text: c.completeText("/"+name+"/text", p.Text, reviewv2.MaxContextPart, required), Files: []string{}}
		for _, path := range p.Files {
			path = strings.TrimPrefix(strings.TrimPrefix(path, "head/"), "merge-base/")
			if f.hasPath(path) && !slices.Contains(out.Files, path) && len(out.Files) < reviewv2.MaxContextFiles {
				out.Files = append(out.Files, path)
			}
		}
		if out.Text == "" {
			out.Files = []string{}
		}
		return out
	}
	out := &reviewv2.Context{
		Area: part("area", x.Area, true), ReachedBy: part("reached_by", x.ReachedBy, false),
		Contracts: part("contracts", x.Contracts, false), Related: part("related", x.Related, false),
	}
	c.merge(reviewv2.CheckContext(*out, f.refs))
	if len(c.findings) > 0 {
		return out, c.String()
	}
	return out, ""
}

// diagramRanges keeps a section's checked line range if the tile agent
// cites that hunk. The tile agent can add, drop or reorder hunks. If the
// brief points to multiple places in one hunk, keep that whole hunk.
func diagramRanges(brief []reviewv2.Anchor) map[string][]int {
	ranges := make(map[string][]int)
	for _, raw := range brief {
		var a anchor
		if json.Unmarshal(raw, &a) != nil || a.Type != "hunk" {
			continue
		}
		if _, seen := ranges[a.ID]; seen {
			ranges[a.ID] = nil
		} else {
			ranges[a.ID] = a.Lines
		}
	}
	return ranges
}

// checkNative checks a native tile agent's reply (view.CheckDiagram): its
// title and caption, its data, and every text in it for the copy rules.
func checkNative(reply []byte, kind string, brief []reviewv2.Anchor, f *facts, lenient bool) (reviewv2.Tile, string) {
	var drawing struct {
		view.ReplyDiagram
		Sources []json.RawMessage `json:"source"`
	}
	if problem := decode(reply, &drawing); problem != "" {
		return reviewv2.Tile{}, problem
	}
	for i, raw := range drawing.Sources {
		var id string
		if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &id) == nil {
			drawing.Sources[i] = reviewv2.HunkAnchor(id, nil)
		}
	}
	checked, _ := f.cites(drawing.Sources)
	d := drawing.ReplyDiagram
	d.Source = hunkCites(checked)
	d.Type = kind
	c := &checker{lenient: lenient, members: f.members}
	title, data, _, problem := view.CheckDiagram(d, func(id string) bool { _, ok := f.hunks[id]; return ok })
	if problem != "" {
		c.add("/", "the tile is not drawable: %s", problem)
		return reviewv2.Tile{}, c.String()
	}
	out := reviewv2.Tile{Type: kind, Data: data}
	out.Title = c.title("/title", title, reviewv2.MaxTileTitle)
	if d.Caption != nil {
		out.Caption = c.completeText("/caption", *d.Caption, reviewv2.MaxCaption, false)
	}
	c.dataStrings("/", data)
	// The data's source anchors are hunk IDs, which reviewv2.CheckTile reads
	// as text naming a hunk: it checks the data without them (the tile's
	// cites carry them).
	c.merge(reviewv2.CheckTile(reviewv2.Tile{ID: "tl_tile", Type: kind, Title: out.Title, Caption: out.Caption, Data: withoutSource(data), State: reviewv2.TileReady}, f.refs))
	var source struct {
		Source []view.Anchor `json:"source"`
	}
	_ = json.Unmarshal(data, &source)
	ranges := diagramRanges(brief)
	// A verified, unambiguous source supplied by the drawing can
	// pinpoint a smaller part of the change, even for an overview.
	for id, lines := range diagramRanges(checked) {
		if len(lines) == 2 {
			ranges[id] = lines
		}
	}
	out.Cites = make([]reviewv2.Anchor, 0, len(source.Source))
	for _, a := range source.Source {
		out.Cites = append(out.Cites, reviewv2.HunkAnchor(a.ID, ranges[a.ID]))
	}
	if len(c.findings) > 0 {
		return out, c.String()
	}
	return out, ""
}

// withoutSource is a native tile's data without its source anchors.
func withoutSource(data json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return data
	}
	fields["source"] = json.RawMessage(`[]`)
	out, err := json.Marshal(fields)
	if err != nil {
		return data
	}
	return out
}

// overviewResult is an accepted overview.
type overviewResult struct {
	Text     string
	Verdict  *reviewv2.Verdict
	RiskWhy  string
	Overview reviewv2.Overview
}

// checkOverview checks the overview's reply; ids it names that do not
// exist are dropped (the diagram falls back to the host's choice).
func checkOverview(reply []byte, f *facts, docSections []reviewv2.Section, tiles []reviewv2.Tile, lenient bool) (overviewResult, string) {
	sections, ready := map[string]bool{}, map[string]bool{}
	for _, s := range docSections {
		sections[s.ID] = true
	}
	for _, t := range tiles {
		if t.State == reviewv2.TileReady {
			ready[t.ID] = true
		}
	}
	var o overviewReply
	if problem := decode(reply, &o); problem != "" {
		return overviewResult{}, problem
	}
	c := &checker{lenient: lenient, members: f.members}
	out := overviewResult{Overview: reviewv2.Overview{Screenshots: []string{}, Intent: []reviewv2.Intent{}}}
	out.Text = c.completeText("/summary", o.Summary, reviewv2.MaxSummary, true)
	if !slices.Contains(reviewv2.Decisions, o.Verdict.Decision) {
		c.add("/verdict/decision", "must be one of %s", strings.Join(reviewv2.Decisions, ", "))
	}
	verdict := &reviewv2.Verdict{Decision: o.Verdict.Decision, Points: []reviewv2.VerdictPoint{}}
	verdict.Text = c.completeText("/verdict/text", o.Verdict.Text, reviewv2.MaxVerdictText, true)
	for i, p := range o.Verdict.Points {
		point := reviewv2.VerdictPoint{Text: c.completeText(fmt.Sprintf("/verdict/points/%d/text", i), p.Text, reviewv2.MaxPointText, true)}
		switch {
		case p.Section == nil:
		case sections[*p.Section]:
			point.Section = *p.Section
		case !lenient:
			// A point kept from the previous version may name a section
			// the map no longer has; the last pass drops the name instead.
			c.add(fmt.Sprintf("/verdict/points/%d/section", i), "%q is not a section; name the section that covers it now, or drop the point", *p.Section)
		}
		at := fmt.Sprintf("/verdict/points/%d", i)
		switch p.When {
		case reviewv2.PointAfter:
			point.When = reviewv2.PointAfter
		case "", reviewv2.PointBefore:
		default:
			c.add(at+"/when", "must be one of %s", strings.Join(reviewv2.PointWhens, ", "))
		}
		if p.Detail != nil {
			point.Detail = c.completeText(at+"/detail", *p.Detail, reviewv2.MaxVerdictDetail, false)
		}
		// A link leaves the review for the browser, so only one into the
		// pull request's own repository is kept; any other is dropped, not
		// sent back, since the step reads as well without it.
		if l := p.Link; l != nil && f.b != nil && reviewv2.RepositoryLink(l.URL, f.b.Repository) {
			point.Link = &reviewv2.PointLink{Label: c.text(at+"/link/label", l.Label, reviewv2.MaxLinkLabel, true), URL: l.URL}
		}
		verdict.Points = append(verdict.Points, point)
	}
	out.Verdict = verdict
	out.RiskWhy = c.completeText("/risk_why", o.RiskWhy, reviewv2.MaxRiskWhy, true)
	for _, id := range o.Screenshots {
		if f.images[id] && !f.refs.Videos[id] && !slices.Contains(out.Overview.Screenshots, id) {
			out.Overview.Screenshots = append(out.Overview.Screenshots, id)
		}
	}
	for _, id := range o.Videos {
		if f.refs.Videos[id] && !slices.Contains(out.Overview.Videos, id) {
			out.Overview.Videos = append(out.Overview.Videos, id)
		}
	}
	if o.Diagram != nil && ready[*o.Diagram] {
		id := *o.Diagram
		out.Overview.Diagram = &id
	}
	for i, in := range o.Intent {
		if !f.prompts[in.Session][in.Prompt] {
			continue
		}
		at := fmt.Sprintf("/intent/%d", i)
		out.Overview.Intent = append(out.Overview.Intent, reviewv2.Intent{Session: in.Session, Prompt: in.Prompt,
			Asked: c.completeText(at+"/asked", in.Asked, reviewv2.MaxIntentText, true), Got: c.completeText(at+"/got", in.Got, reviewv2.MaxIntentText, true)})
	}
	c.merge(reviewv2.CheckOverview(reviewv2.Summary{Text: out.Text, Verdict: out.Verdict, RiskWhy: out.RiskWhy}, out.Overview, docSections, tiles, f.refs))
	if len(c.findings) > 0 {
		return out, c.String()
	}
	return out, ""
}
