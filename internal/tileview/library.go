package tileview

import (
	"encoding/json"

	"github.com/baum-ai/baum/tiles/library"
)

// RegisterLibrary registers the frame documents of the built-in library
// types, so their tiles' frames load before any tile route served one. The
// tile routes register them again as they serve them.
func RegisterLibrary() error {
	for _, e := range library.All() {
		if _, err := frames.Add(e.Definition); err != nil {
			return err
		}
	}
	return nil
}

// reviewDefinition always retains the saved digest. A past built-in can
// also present the same data with the app's current layout. Only offer
// that frame after verifying the original against the built-in digests
// and the data against the current schema. Both use the same sandbox.
func (f *Frames) reviewDefinition(raw, data json.RawMessage, ready bool) json.RawMessage {
	served := ServedDefinition(raw)
	if !library.IsBuiltin(raw) {
		return served
	}
	var saved struct {
		Name, Digest string
		Kit          int
	}
	if ready && json.Unmarshal(raw, &saved) == nil {
		current, ok := library.Get(saved.Name)
		def := current.Definition
		if ok && saved.Digest != def.Digest && saved.Kit == def.Kit && len(validator.CheckData(current.Encoded, data)) == 0 {
			if digest, err := frames.Add(def); err == nil {
				*f = append(*f, def)
				return markBuiltin(served, digest)
			}
		}
	}
	return markBuiltin(served, "")
}
