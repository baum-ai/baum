package reviewgroups

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/baum-ai/baum/reviewv2"
)

// MemberReview is one member's saved review, as a group run reads it.
type MemberReview struct {
	Number int
	// Head is the member's head the group run reviews.
	Head string
	// Version and Document are the member's latest saved review.
	Version  int
	Document []byte
	// Status is StateMerged or StatusApproved for a member that is done
	// work, read as context; empty for one to review.
	Status string
}

// memberContext is one entry of members.json.
type memberContext struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	// Status is "open", to review, or the done work's StateMerged or
	// StatusApproved.
	Status        string `json:"status"`
	Head          string `json:"head"`
	ReviewVersion int    `json:"review_version"`
	// ReviewedHead is the head the saved review read; it differs from Head
	// when the member moved since.
	ReviewedHead string          `json:"reviewed_head"`
	Summary      string          `json:"summary"`
	ChangeKind   string          `json:"change_kind,omitempty"`
	RiskScore    *int            `json:"risk_score,omitempty"`
	Sections     []memberSection `json:"sections"`
}

type memberSection struct {
	// ID is the section's ID in a review of several pull requests that
	// reuses its details (MemberSectionID).
	ID      string       `json:"id"`
	Hunks   []string     `json:"hunks"`
	Title   string       `json:"title"`
	Kind    string       `json:"kind"`
	Summary string       `json:"summary"`
	Risks   []memberRisk `json:"risks,omitempty"`
}

type memberRisk struct {
	Tier     string `json:"tier"`
	Category string `json:"category"`
	Text     string `json:"text"`
}

// maxMemberContextBytes bounds one member's entry in members.json; sections
// past it are left out.
const maxMemberContextBytes = 24 << 10

// missingDetailsNote stands in members.json for the summary of a section whose
// details are pending or failed.
const missingDetailsNote = "Details for this section are unavailable."

// MembersFile is members.json, the members' saved reviews in brief for the
// group run: each member's title, whether it is to review or done work, the
// head the run reviews, and its review's
// summary, current sections (with their MemberSectionID and hunks) and active
// risks. Stale sections and mitigated risks are left out, and so is what does
// not fit a member's share.
func MembersFile(members []MemberReview) ([]byte, error) {
	out := make([]memberContext, 0, len(members))
	for _, member := range members {
		var doc struct {
			Review struct {
				Head string `json:"head"`
			} `json:"review"`
			Summary struct {
				Title      string `json:"title"`
				Text       string `json:"text"`
				ChangeKind string `json:"change_kind"`
				RiskScore  *struct {
					Score *int `json:"score"`
				} `json:"risk_score"`
			} `json:"summary"`
			Sections []struct {
				ID      string   `json:"id"`
				Hunks   []string `json:"hunks"`
				Title   string   `json:"title"`
				Kind    string   `json:"kind"`
				Details string   `json:"details"`
				Summary *struct {
					Text string `json:"text"`
				} `json:"summary"`
				// Gist is a baum.review/2 section's summary.
				Gist  string `json:"gist"`
				Risks []struct {
					Tier     string `json:"tier"`
					Category string `json:"category"`
					Text     string `json:"text"`
					State    string `json:"state"`
				} `json:"risks"`
				Derived struct {
					State string `json:"state"`
				} `json:"derived"`
			} `json:"sections"`
		}
		if err := json.Unmarshal(member.Document, &doc); err != nil {
			return nil, fmt.Errorf("the saved review of #%d: %w", member.Number, err)
		}
		entry := memberContext{
			Number: member.Number, Title: doc.Summary.Title, Status: cmp.Or(member.Status, "open"), Head: member.Head, ReviewVersion: member.Version,
			ReviewedHead: doc.Review.Head, Summary: doc.Summary.Text, ChangeKind: doc.Summary.ChangeKind, Sections: []memberSection{},
		}
		if doc.Summary.RiskScore != nil {
			entry.RiskScore = doc.Summary.RiskScore.Score
		}
		size := len(entry.Summary) + len(entry.Title)
		for _, section := range doc.Sections {
			if section.Derived.State == "stale" {
				continue
			}
			item := memberSection{ID: MemberSectionID(member.Number, section.ID), Hunks: section.Hunks, Title: section.Title, Kind: section.Kind, Summary: missingDetailsNote}
			if item.Hunks == nil {
				item.Hunks = []string{}
			}
			// A section that lacks its details says so, so the group run
			// knows this member's review is incomplete there.
			if section.Details == "" && section.Summary != nil {
				item.Summary = section.Summary.Text
			} else if section.Gist != "" {
				item.Summary = section.Gist
			}
			for _, risk := range section.Risks {
				if risk.State == "" || strings.EqualFold(risk.State, "active") {
					item.Risks = append(item.Risks, memberRisk{Tier: risk.Tier, Category: risk.Category, Text: risk.Text})
				}
			}
			encoded, _ := json.Marshal(item)
			if size += len(encoded); size > maxMemberContextBytes {
				break
			}
			entry.Sections = append(entry.Sections, item)
		}
		out = append(out, entry)
	}
	encoded, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

// MemberSectionID is the ID a member's section has in a review of several
// pull requests: the member's number and the section's own ID, so the
// sections of two members never share one, within a section ID's length
// (cutID).
func MemberSectionID(number int, id string) string {
	return cutID("sec_pr"+strconv.Itoa(number)+"_"+strings.TrimPrefix(id, "sec_"), 64)
}

// cutID returns id when it is at most limit bytes, else its start with a
// short hash of the whole of it: always the same for one id, and different
// for two that share a long start or differ only at the end.
func cutID(id string, limit int) string {
	if len(id) <= limit {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return strings.TrimRight(id[:limit-9], "_") + "_" + hex.EncodeToString(sum[:4])
}

// MemberSections is the members' saved review sections as one
// baum.review/2 document, whose text and ready tiles a review of several
// pull requests reuses where its map keeps a section's ID and hunks
// (orchestrate.Group.MemberSections). Each section has its
// MemberSectionID, and its tiles IDs of their member too, so two members'
// never share one. Hunk IDs hash their content, so the same hunks are the
// same code. A baum.review/1 review's sections are read as baum.review/2
// ones (reviewv2.Read). The members that are done work offer none: their
// sections in the review are new and short. Nil when none has a section.
func MemberSections(members []MemberReview) ([]byte, error) {
	out := reviewv2.Document{Schema: reviewv2.Name, Sections: []reviewv2.Section{}, Tiles: []reviewv2.Tile{}}
	taken := map[string]bool{}
	for _, member := range members {
		if member.Status != "" {
			continue
		}
		doc, err := reviewv2.Read(member.Document)
		if err != nil {
			continue
		}
		tiles := map[string]string{}
		for _, s := range doc.Sections {
			if s.Details != "" || len(s.Body) == 0 {
				continue
			}
			id := MemberSectionID(member.Number, s.ID)
			for _, t := range doc.Tiles {
				if t.Owner != s.ID {
					continue
				}
				tile := memberTileID(member.Number, t.ID)
				if taken[tile] {
					continue
				}
				taken[tile], tiles[t.ID] = true, tile
				t.ID, t.Owner = tile, id
				out.Tiles = append(out.Tiles, t)
			}
			section := s
			section.ID, section.Derived, section.PullRequests = id, nil, nil
			section.Body = slices.Clone(s.Body)
			for i, b := range section.Body {
				if b.Type == reviewv2.BlockTile {
					section.Body[i].Tile = tiles[b.Tile]
				}
			}
			section.Body = slices.DeleteFunc(section.Body, func(b reviewv2.Block) bool { return b.Type == reviewv2.BlockTile && b.Tile == "" })
			out.Sections = append(out.Sections, section)
		}
	}
	if len(out.Sections) == 0 {
		return nil, nil
	}
	return json.Marshal(out)
}

// SavedIndex is a member's saved review's index (either schema): where the
// hunks its sections cite stood then, which a review of several pull
// requests reads to place them (generate.GroupMember.SavedIndex).
func SavedIndex(document []byte) json.RawMessage {
	var d struct {
		Index json.RawMessage `json:"index"`
	}
	if json.Unmarshal(document, &d) != nil || string(d.Index) == "null" {
		return nil
	}
	return d.Index
}

// memberTileID is the ID a member's tile has in a review of several pull
// requests, within a tile ID's length.
func memberTileID(number int, id string) string {
	return cutID("tl_pr"+strconv.Itoa(number)+"_"+strings.TrimPrefix(id, "tl_"), 63)
}
