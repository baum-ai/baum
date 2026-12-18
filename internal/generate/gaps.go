package generate

import "encoding/json"

// Gaps names the sections of a completed document published
// without their details, and reports whether it has no context. A stale
// section, carried from an earlier version, is not one: nothing writes its
// details again.
func Gaps(document []byte) ([]string, bool) {
	var doc struct {
		Summary struct {
			Context json.RawMessage `json:"context"`
		} `json:"summary"`
		Sections []struct {
			ID      string `json:"id"`
			Details string `json:"details"`
			Derived struct {
				State string `json:"state"`
			} `json:"derived"`
		} `json:"sections"`
	}
	if json.Unmarshal(document, &doc) != nil {
		return nil, false
	}
	var failed []string
	for _, section := range doc.Sections {
		if section.Details == "failed" && section.Derived.State != "stale" {
			failed = append(failed, section.ID)
		}
	}
	return failed, len(doc.Summary.Context) == 0 || string(doc.Summary.Context) == "null"
}
