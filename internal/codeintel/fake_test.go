package codeintel

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
)

// envFake makes the test binary a fake language server (fakeServer) instead
// of running the tests.
const envFake = "CODEINTEL_FAKE_SERVER"

func TestMain(m *testing.M) {
	if os.Getenv(envFake) == "1" {
		fakeServer()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeServer speaks just enough LSP over stdio to answer the integration
// tests with canned answers:
//
//   - initialize asks the client to create a progress token and for its
//     configuration (sections gopls and rust-analyzer), and reports the
//     position encoding CODEINTEL_FAKE_ENCODING (default utf-16);
//   - initialized begins a progress that the first didOpen ends, so the
//     server is indexing until a query arrives;
//   - definition at line 99 (0-based 98) crashes, writing "boom" to stderr;
//     otherwise it answers a LocationLink to other.go line 3 (twice) and a
//     Location in CODEINTEL_FAKE_EXTERNAL;
//   - typeDefinition answers one Location in main.go, implementation null;
//   - references answers other.go, main.go twice and CODEINTEL_FAKE_DEP;
//   - hover answers markdown naming the position it was asked about, the
//     initializationOptions and the configuration it was given, and its
//     RUSTUP_TOOLCHAIN and GOFLAGS;
//   - with CODEINTEL_FAKE_FLOOD=1, once initialized it writes progress
//     without end and never reads its input again.
func fakeServer() {
	in := bufio.NewReader(os.Stdin)
	var mu sync.Mutex
	send := func(v any) {
		body, _ := json.Marshal(v)
		mu.Lock()
		defer mu.Unlock()
		_ = writeFrame(os.Stdout, body)
	}
	fmt.Fprintln(os.Stderr, "fake server started", os.Args[1:])
	var root string
	var initOptions, configuration json.RawMessage
	opened := false
	encoding := os.Getenv("CODEINTEL_FAKE_ENCODING")
	if encoding == "" {
		encoding = "utf-16"
	}
	location := func(path string, line, start, end int) map[string]any {
		return map[string]any{"uri": pathURI(path), "range": map[string]any{
			"start": map[string]any{"line": line, "character": start}, "end": map[string]any{"line": line, "character": end}}}
	}
	for {
		body, err := readFrame(in)
		if err != nil {
			return
		}
		var msg message
		if json.Unmarshal(body, &msg) != nil {
			continue
		}
		var params struct {
			RootURI               string          `json:"rootUri"`
			InitializationOptions json.RawMessage `json:"initializationOptions"`
			Position              lspPosition     `json:"position"`
		}
		_ = json.Unmarshal(msg.Params, &params)
		reply := func(result any) {
			send(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		}
		switch msg.Method {
		case "initialize":
			root = uriPath(params.RootURI)
			initOptions = params.InitializationOptions
			send(map[string]any{"jsonrpc": "2.0", "id": "c1", "method": "window/workDoneProgress/create", "params": map[string]any{"token": "index"}})
			send(map[string]any{"jsonrpc": "2.0", "id": "c2", "method": "workspace/configuration", "params": map[string]any{"items": []any{
				map[string]any{"section": "gopls"}, map[string]any{"section": "rust-analyzer"}, map[string]any{"section": "other"}}}})
			reply(map[string]any{"capabilities": map[string]any{"positionEncoding": encoding, "definitionProvider": true, "hoverProvider": true}})
		case "initialized":
			if os.Getenv("CODEINTEL_FAKE_FLOOD") == "1" {
				// Write without end and never read again.
				go func() {
					for i := 0; ; i++ {
						kind := "begin"
						if i%2 == 1 {
							kind = "end"
						}
						send(map[string]any{"jsonrpc": "2.0", "method": "$/progress", "params": map[string]any{"token": "flood", "value": map[string]any{"kind": kind}}})
					}
				}()
				select {}
			}
			send(map[string]any{"jsonrpc": "2.0", "method": "$/progress", "params": map[string]any{"token": "index", "value": map[string]any{"kind": "begin", "title": "Indexing"}}})
		case "textDocument/didOpen":
			if !opened {
				opened = true
				send(map[string]any{"jsonrpc": "2.0", "method": "$/progress", "params": map[string]any{"token": "index", "value": map[string]any{"kind": "end"}}})
			}
		case "textDocument/definition":
			if params.Position.Line == 98 {
				fmt.Fprintln(os.Stderr, "boom: crashed on purpose")
				os.Exit(3)
			}
			other := root + string(os.PathSeparator) + "other.go"
			link := map[string]any{"targetUri": pathURI(other),
				"targetRange":          map[string]any{"start": map[string]any{"line": 2, "character": 0}, "end": map[string]any{"line": 4, "character": 1}},
				"targetSelectionRange": map[string]any{"start": map[string]any{"line": 2, "character": 5}, "end": map[string]any{"line": 2, "character": 8}}}
			reply([]any{link, link, location(os.Getenv("CODEINTEL_FAKE_EXTERNAL"), 0, 8, 11)})
		case "textDocument/typeDefinition":
			reply(location(root+string(os.PathSeparator)+"main.go", 0, 8, 12))
		case "textDocument/implementation":
			reply(nil)
		case "textDocument/references":
			main := root + string(os.PathSeparator) + "main.go"
			reply([]any{location(root+string(os.PathSeparator)+"other.go", 2, 5, 8), location(main, 3, 1, 4), location(main, 3, 1, 4), location(os.Getenv("CODEINTEL_FAKE_DEP"), 0, 0, 6)})
		case "textDocument/hover":
			reply(map[string]any{"contents": map[string]any{"kind": "markdown", "value": fmt.Sprintf("**fake** hover at %d:%d\n\ninit: %s\n\nconfig: %s\n\nenv: RUSTUP_TOOLCHAIN=%s GOFLAGS=%s",
				params.Position.Line, params.Position.Character, initOptions, configuration, os.Getenv("RUSTUP_TOOLCHAIN"), os.Getenv("GOFLAGS"))},
				"range": map[string]any{"start": params.Position, "end": map[string]any{"line": params.Position.Line, "character": params.Position.Character + 1}}})
		case "shutdown":
			reply(nil)
		case "exit":
			os.Exit(0)
		case "":
			if msg.ID != nil && strings.Contains(string(*msg.ID), "c2") {
				configuration = msg.Result
			}
		}
	}
}
