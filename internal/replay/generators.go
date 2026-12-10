package replay

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/baum-ai/baum/internal/generate"
)

// GeneratorConfig is what the command line offers a generator: Reuse and
// PromptOverrides, plus Options for a generator's own
// (--generator-option key=value). A generator refuses what it does not use.
type GeneratorConfig struct {
	Reuse bool
	// PromptOverrides are replacement prompts by id (--prompt-override).
	PromptOverrides map[string]string
	Options         map[string]string
	// MCP, when set, gives the review's agents baum's MCP server
	// (DaemonMCP, --daemon-mcp); generators without an MCP hook ignore it.
	MCP generate.ReviewMCP
}

var (
	generatorsMu sync.Mutex
	generators   = map[string]func(GeneratorConfig) (Generator, error){}
)

// RegisterGenerator makes a generator available to `replay --generator <name>`.
// Call it at initialisation; it panics when the name is taken.
func RegisterGenerator(name string, build func(GeneratorConfig) (Generator, error)) {
	generatorsMu.Lock()
	defer generatorsMu.Unlock()
	if _, ok := generators[name]; ok {
		panic("replay: generator " + name + " registered twice")
	}
	generators[name] = build
}

// UnregisterGenerator removes a generator, for tests that register their own.
func UnregisterGenerator(name string) {
	generatorsMu.Lock()
	defer generatorsMu.Unlock()
	delete(generators, name)
}

// GeneratorNames lists the registered generators.
func GeneratorNames() []string {
	generatorsMu.Lock()
	defer generatorsMu.Unlock()
	return slices.Sorted(maps.Keys(generators))
}

// NewGenerator builds the generator registered under name.
func NewGenerator(name string, c GeneratorConfig) (Generator, error) {
	generatorsMu.Lock()
	build, ok := generators[name]
	generatorsMu.Unlock()
	if !ok {
		return nil, fmt.Errorf("unknown generator %q; use one of %v", name, GeneratorNames())
	}
	return build(c)
}
