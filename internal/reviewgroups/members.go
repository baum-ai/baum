package reviewgroups

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/baum-ai/baum/bundle"
	"github.com/baum-ai/baum/review"
	"github.com/baum-ai/baum/schema"
)

// MemberReview is one member's saved review, as a group run reads it.
type MemberReview struct {
	Number int
	// Head is the member's head the group run reviews.
	Head string
	// Version and Document are the member's latest saved review.
	Version  int
	Document []byte
}

// memberContext is one entry of members.json.
type memberContext struct {
	Number        int    `json:"number"`
	Title         string `json:"title"`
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
// group run: each member's title, the head the run reviews, and its review's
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
			Number: member.Number, Title: doc.Summary.Title, Head: member.Head, ReviewVersion: member.Version,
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
// sections of two members never share one.
func MemberSectionID(number int, id string) string {
	return "sec_pr" + strconv.Itoa(number) + "_" + strings.TrimPrefix(id, "sec_")
}

// MemberSections is each member's saved review sections as a previous
// version whose section details a review of several pull requests reuses
// (agent.StagedRun.Reuse): a section of that review with a member section's
// MemberSectionID and the same hunks takes its details. Hunk IDs hash their
// content, so the same hunks are the same code; each version keeps its
// member's hunk ranges, so the run can move its line anchors to where the
// hunks are now. Only a baum.review/1 review's sections can be reused; a
// tile review's (baum.review/2) are not.
func MemberSections(members []MemberReview) ([]*bundle.PreviousVersion, error) {
	var out []*bundle.PreviousVersion
	for _, member := range members {
		var doc struct {
			Schema string `json:"schema"`
		}
		if json.Unmarshal(member.Document, &doc) != nil || doc.Schema != schema.Name {
			continue
		}
		previous, err := review.PreviousVersionOf(member.Document, member.Version)
		if err != nil {
			return nil, fmt.Errorf("the saved review of #%d: %w", member.Number, err)
		}
		for i := range previous.Sections {
			previous.Sections[i].ID = MemberSectionID(member.Number, previous.Sections[i].ID)
			previous.Sections[i].Content = byReference(previous.Sections[i].Content, member.Number)
		}
		out = append(out, previous)
	}
	return out, nil
}

// byReference is a member section's details as a unit's review reuses them:
// its summary, attention and risks, with a pointer to the member's own
// review for the rest. Its evidence and blocks stay in that review, so a
// unit's review is not the sum of its members'.
func byReference(content json.RawMessage, number int) json.RawMessage {
	var section map[string]any
	if json.Unmarshal(content, &section) != nil {
		return content
	}
	// The IDs of what stays in the member's review: evidence items and what
	// the blocks hold (behaviour steps, decisions), which the attention may
	// cite.
	var left []string
	var collect func(any)
	collect = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			if id, ok := node["id"].(string); ok {
				left = append(left, id)
			}
			for _, child := range node {
				collect(child)
			}
		case []any:
			for _, child := range node {
				collect(child)
			}
		}
	}
	for _, key := range []string{"evidence", "blocks"} {
		if _, ok := section[key]; ok {
			collect(section[key])
			section[key] = []any{}
		}
	}
	if attention, ok := section["attention"].(map[string]any); ok {
		if refs, ok := attention["refs"].([]any); ok {
			kept := []any{}
			for _, ref := range refs {
				if id, _ := ref.(string); !slices.Contains(left, id) {
					kept = append(kept, ref)
				}
			}
			attention["refs"] = kept
			// An attention with nothing to point at cannot stand.
			if len(kept) == 0 {
				section["attention"] = nil
			}
		}
	}
	if summary, ok := section["summary"].(map[string]any); ok {
		if text, ok := summary["text"].(string); ok {
			summary["text"] = strings.TrimSpace(text) + fmt.Sprintf(" Details are in #%d's review.", number)
		}
	}
	encoded, err := json.Marshal(section)
	if err != nil {
		return content
	}
	return encoded
}
