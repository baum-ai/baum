package schema

import (
	"encoding/json"
	"testing"
)

// The path, graph and decision tiles have closed data shapes.
func TestReview2PathGraphDecision(t *testing.T) {
	good := map[string]string{
		"path": `{"steps":[{"title":"Check the arrival"},{"title":"Save with its origin","more":"Version and origin together.","tone":"new"}],
			"exits":[{"after":1,"label":"Invalid input","outcome":"error before any lock","tone":"bad"}],
			"skips":[],"band":{"from":1,"to":2,"label":"Under one writer lock"}}`,
		"graph": `{"nodes":[{"title":"Stopped"},{"title":"Made again","note":"one new record sent"}],
			"edges":[{"from":0,"to":1,"label":"after 22 to 26 h","tone":"new"},{"from":1,"to":0,"dashed":true}]}`,
		"decision": `{"subject":"When a chip is clicked and…","rows":[{"when":"it names a directory","then":"Opens on GitHub","tone":"muted"},
			{"when":"otherwise","then":"Column shows the file","then_note":"whole file at the head","tone":"new"}]}`,
	}
	bad := map[string]string{
		"path":     `{"steps":[{"title":"Only one"}]}`,
		"graph":    `{"nodes":[{"title":"A"},{"title":"B"}],"edges":[]}`,
		"decision": `{"rows":[{"when":"always","then":"Yes"}],"lanes":[]}`,
	}
	tile := func(doc map[string]any, i int) map[string]any { return doc["tiles"].([]any)[i].(map[string]any) }
	for typ, data := range good {
		for name, raw := range map[string]string{"good": data, "bad": bad[typ]} {
			doc := review2Example(t)
			var decoded map[string]any
			if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
				t.Fatalf("%s %s: %v", typ, name, err)
			}
			tile(doc, 2)["type"], tile(doc, 2)["data"] = typ, decoded
			encoded, _ := json.Marshal(doc)
			err := ValidateReview2(encoded)
			if name == "good" && err != nil {
				t.Errorf("a %s tile must validate: %v", typ, err)
			}
			if name == "bad" && err == nil {
				t.Errorf("a %s tile out of shape validated", typ)
			}
		}
	}
}
