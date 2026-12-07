package codeintel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFramesRoundTrip(t *testing.T) {
	if _, err := readFrame(bufio.NewReader(strings.NewReader("X-Long: " + strings.Repeat("a", 1<<20) + "\r\n\r\n"))); err == nil || !strings.Contains(err.Error(), "too long") {
		t.Errorf("a long header: %v", err)
	}
	var buf bytes.Buffer
	for _, body := range []string{`{"a":1}`, `{"b":"é"}`} {
		if err := writeFrame(&buf, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.HasPrefix(buf.String(), "Content-Length: 7\r\n\r\n{\"a\":1}") {
		t.Fatalf("frame = %q", buf.String())
	}
	// Another header, in another case, is allowed.
	buf.WriteString("content-type: application/vscode-jsonrpc; charset=utf-8\r\ncontent-length: 2\r\n\r\n{}")
	r := bufio.NewReader(&buf)
	for _, want := range []string{`{"a":1}`, `{"b":"é"}`, `{}`} {
		got, err := readFrame(r)
		if err != nil || string(got) != want {
			t.Fatalf("read %q, %v; want %q", got, err, want)
		}
	}
	if _, err := readFrame(r); err != io.EOF {
		t.Errorf("at the end: %v", err)
	}
	for _, bad := range []string{"Content-Length: x\r\n\r\n", "Content-Length: 99999999999\r\n\r\n", "nonsense\r\n\r\n"} {
		if _, err := readFrame(bufio.NewReader(strings.NewReader(bad))); err == nil {
			t.Errorf("%q read", bad)
		}
	}
}

// A call gets its own reply while the server's own requests and
// notifications are handled in between, and a cancelled call sends
// $/cancelRequest.
func TestConnCallsAndAnswers(t *testing.T) {
	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()
	var notified []string
	c := newConn(clientIn, clientOut, func(method string, params json.RawMessage) (any, *rpcError) {
		if method == "workspace/configuration" {
			return []any{"answer"}, nil
		}
		notified = append(notified, method)
		return nil, &rpcError{Code: codeMethodNotFound, Message: "no"}
	})
	server := bufio.NewReader(serverIn)
	send := func(v string) {
		if err := writeFrame(serverOut, []byte(v)); err != nil {
			t.Error(err)
		}
	}
	recv := func() message {
		body, err := readFrame(server)
		if err != nil {
			t.Fatal(err)
		}
		var msg message
		if err := json.Unmarshal(body, &msg); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	result := make(chan string, 1)
	go func() {
		var out string
		if err := c.Call(context.Background(), "hover", map[string]any{"x": 1}, &out); err != nil {
			t.Error(err)
		}
		result <- out
	}()
	request := recv()
	if request.Method != "hover" || request.ID == nil {
		t.Fatalf("request = %+v", request)
	}
	send(`{"jsonrpc":"2.0","method":"$/progress","params":{}}`)
	send(`{"jsonrpc":"2.0","id":"s1","method":"workspace/configuration","params":{}}`)
	answer := recv()
	if string(*answer.ID) != `"s1"` || string(answer.Result) != `["answer"]` {
		t.Fatalf("answer = %s %s", *answer.ID, answer.Result)
	}
	send(`{"jsonrpc":"2.0","id":` + string(*request.ID) + `,"result":"hello"}`)
	if got := <-result; got != "hello" {
		t.Errorf("result = %q", got)
	}
	if !slices.Equal(notified, []string{"$/progress"}) {
		t.Errorf("notified = %v", notified)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errs := make(chan error, 1)
	go func() { errs <- c.Call(ctx, "slow", nil, nil) }()
	slow := recv()
	cancel()
	if cancelled := recv(); cancelled.Method != "$/cancelRequest" || !strings.Contains(string(cancelled.Params), string(*slow.ID)) {
		t.Errorf("cancel = %+v", cancelled)
	}
	if err := <-errs; err != context.Canceled {
		t.Errorf("cancelled call: %v", err)
	}
	// An error reply is an rpcError; a closed stream ends every call.
	go func() { errs <- c.Call(context.Background(), "fails", nil, nil) }()
	failing := recv()
	send(`{"jsonrpc":"2.0","id":` + string(*failing.ID) + `,"error":{"code":-32603,"message":"bad"}}`)
	if err, ok := (<-errs).(*rpcError); !ok || err.Code != -32603 {
		t.Errorf("error = %v", err)
	}
	go func() { errs <- c.Call(context.Background(), "never", nil, nil) }()
	recv()
	_ = serverOut.Close()
	if err := <-errs; err != errClosed {
		t.Errorf("after close: %v", err)
	}
}

func TestUTF16Conversions(t *testing.T) {
	line := `x := "é😀" + y`
	// x := "é😀" + y: é is 1 UTF-16 unit and 2 bytes, 😀 2 units and 4 bytes.
	yUTF16 := strings.Index(line, "y") - 1 - 2 // é: 2 bytes, 1 unit; 😀: 4 bytes, 2 units
	if got := toEncoding(line, yUTF16, encodingUTF8); got != strings.Index(line, "y") {
		t.Errorf("utf-8 = %d, want %d", got, strings.Index(line, "y"))
	}
	if got := fromEncoding(line, strings.Index(line, "y"), encodingUTF8); got != yUTF16 {
		t.Errorf("back from utf-8 = %d, want %d", got, yUTF16)
	}
	if got := toEncoding(line, yUTF16, encodingUTF32); got != yUTF16-1 {
		t.Errorf("utf-32 = %d, want %d", got, yUTF16-1)
	}
	if got := toEncoding(line, 7, encodingUTF16); got != 7 {
		t.Errorf("utf-16 = %d", got)
	}
	// Past the end stays past it.
	if got := toEncoding("ab", 5, encodingUTF8); got != 5 {
		t.Errorf("past the end = %d", got)
	}
	if got := cutUTF8("aé", 2); got != "a" {
		t.Errorf("cut = %q", got)
	}
}

func TestHoverNormalisation(t *testing.T) {
	mp := mapper{encoding: encodingUTF16}
	for _, c := range []struct{ raw, want string }{
		{`{"contents":{"kind":"markdown","value":"**bold**"}}`, "**bold**"},
		{`{"contents":{"kind":"plaintext","value":"func F()"}}`, "```\nfunc F()\n```"},
		{`{"contents":"plain *markdown*"}`, "plain *markdown*"},
		{`{"contents":{"language":"go","value":"func F()"}}`, "```go\nfunc F()\n```"},
		{`{"contents":[{"language":"go","value":"var x int"},"doc ` + "`x`" + `",""]}`, "```go\nvar x int\n```\n\ndoc `x`"},
		{`{"contents":{"language":"md","value":"a ` + "```" + ` b"}}`, "````md\na ``` b\n````"},
	} {
		h := mp.hover(json.RawMessage(c.raw), nil)
		if h == nil || h.Markdown != c.want {
			t.Errorf("%s: %+v, want %q", c.raw, h, c.want)
		}
	}
	for _, raw := range []string{`null`, `{"contents":""}`, `{"contents":[]}`, `{"contents":{"kind":"markdown","value":"  "}}`} {
		if h := mp.hover(json.RawMessage(raw), nil); h != nil {
			t.Errorf("%s: %+v, want no hover", raw, h)
		}
	}
	long := strings.Repeat("é", maxHoverBytes)
	h := mp.hover(json.RawMessage(`{"contents":"`+long+`","range":{"start":{"line":2,"character":4},"end":{"line":2,"character":9}}}`), nil)
	if h == nil || len(h.Markdown) > maxHoverBytes || !strings.HasPrefix(long, h.Markdown) {
		t.Fatalf("long hover: %d bytes", len(h.Markdown))
	}
	if *h.Range != (Range{Line: 3, Character: 4, EndLine: 3, EndCharacter: 9}) {
		t.Errorf("range = %+v", *h.Range)
	}
	// A server counting bytes has its range converted with the file's line.
	mp.encoding = encodingUTF8
	h = mp.hover(json.RawMessage(`{"contents":"x","range":{"start":{"line":0,"character":3},"end":{"line":0,"character":4}}}`), []string{"é y"})
	if h.Range.Character != 2 || h.Range.EndCharacter != 3 {
		t.Errorf("converted range = %+v", *h.Range)
	}
}

func TestLocationMapping(t *testing.T) {
	root := t.TempDir()
	worktree := filepath.Join(root, "work")
	clone := filepath.Join(root, "clone")
	home := filepath.Join(root, "home")
	goroot := filepath.Join(root, "goroot")
	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, strings.Repeat("x", i*100)+"line")
	}
	write(t, filepath.Join(worktree, "pkg", "a.go"), strings.Join(lines, "\n"))
	write(t, filepath.Join(worktree, "main.go"), "package main\n")
	write(t, filepath.Join(clone, "web", "node_modules", "dep", "index.d.ts"), "export {}\n")
	write(t, filepath.Join(goroot, "src", "fmt", "print.go"), "package fmt\n")
	registry := filepath.Join(home, ".cargo", "registry", "src", "index.crates.io-6f17d22bba15001f", "serde-1.0.200", "src", "lib.rs")
	write(t, registry, "//! serde\n")
	trusted := []string{}
	for _, dir := range []string{goroot, filepath.Join(home, ".cargo", "registry"), filepath.Join(clone, "web", "node_modules")} {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		trusted = append(trusted, resolved)
	}
	resolvedWorktree, _ := filepath.EvalSymlinks(worktree)
	mp := mapper{places: newPlaces(worktree, clone, home, goroot), worktree: worktree, root: resolvedWorktree, trusted: trusted, encoding: encodingUTF16, lines: fileLines{}}
	at := func(file string, line, start, end int) string {
		return `{"uri":"` + pathURI(file) + `","range":{"start":{"line":` + itoa(line) + `,"character":` + itoa(start) + `},"end":{"line":` + itoa(line) + `,"character":` + itoa(end) + `}}}`
	}
	link := `{"targetUri":"` + pathURI(filepath.Join(worktree, "pkg", "a.go")) + `","targetRange":{"start":{"line":0,"character":0},"end":{"line":9,"character":1}},"targetSelectionRange":{"start":{"line":4,"character":2},"end":{"line":4,"character":6}}}`
	raw := "[" + strings.Join([]string{
		at(registry, 0, 0, 1),
		at(filepath.Join(goroot, "src", "fmt", "print.go"), 0, 8, 11),
		at(filepath.Join(clone, "web", "node_modules", "dep", "index.d.ts"), 0, 0, 6),
		link,
		at(filepath.Join(worktree, "pkg", "a.go"), 4, 2, 6), // the link's target again
		at(filepath.Join(worktree, "main.go"), 0, 8, 12),
		`{"uri":"jdt://contents/x","range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}}}`,
	}, ",") + "]"
	got, truncated := mp.locations(json.RawMessage(raw), "main.go")
	if truncated {
		t.Error("truncated")
	}
	var summary []string
	for _, l := range got {
		summary = append(summary, l.Where+" "+l.Path+" "+l.Display+" "+itoa(l.Line)+":"+itoa(l.Character)+"-"+itoa(l.EndLine)+":"+itoa(l.EndCharacter))
	}
	want := []string{
		"repo main.go main.go 1:8-1:12",
		"repo pkg/a.go pkg/a.go 5:2-5:6",
		"dependency " + filepath.Join(clone, "web", "node_modules", "dep", "index.d.ts") + " web/node_modules/dep/index.d.ts 1:0-1:6",
		"external " + filepath.Join(goroot, "src", "fmt", "print.go") + " $GOROOT/src/fmt/print.go 1:8-1:11",
		"external " + registry + " ~/.cargo/registry/.../serde-1.0.200/src/lib.rs 1:0-1:1",
	}
	if !slices.Equal(summary, want) {
		t.Fatalf("locations:\n%s\nwant:\n%s", strings.Join(summary, "\n"), strings.Join(want, "\n"))
	}
	preview := got[1].Preview
	if len(preview) != 5 || preview[0].Line != 3 || preview[4].Line != 7 {
		t.Fatalf("preview = %+v", preview)
	}
	if len(preview[4].Text) != maxPreviewLineBytes {
		t.Errorf("a long line is %d bytes", len(preview[4].Text))
	}
	if first := got[0].Preview; len(first) != 2 || first[0].Text != "package main" || first[1].Text != "" {
		t.Errorf("preview at the top of a file = %+v", first)
	}

	for _, l := range got {
		if !l.readable || len(l.Preview) == 0 {
			t.Errorf("%s was not read", l.Path)
		}
	}

	// A file outside every trusted directory, a dependency path that leads
	// elsewhere, and a repository link out of the worktree are named but
	// never read.
	secret := filepath.Join(root, "secret", "credentials")
	write(t, secret, "aws_secret_access_key = x\n")
	strays := []string{at(secret, 0, 0, 1)}
	if os.Symlink(secret, filepath.Join(worktree, "pkg", "k.ts")) == nil && os.MkdirAll(filepath.Join(clone, "other", "node_modules"), 0o755) == nil &&
		os.Symlink(secret, filepath.Join(clone, "other", "node_modules", "x.d.ts")) == nil {
		strays = append(strays, at(filepath.Join(worktree, "pkg", "k.ts"), 0, 0, 1), at(filepath.Join(clone, "other", "node_modules", "x.d.ts"), 0, 0, 1))
	}
	stray, _ := mp.locations(json.RawMessage("["+strings.Join(strays, ",")+"]"), "main.go")
	if len(stray) != len(strays) {
		t.Fatalf("strays = %+v", stray)
	}
	for _, l := range stray {
		if l.readable || len(l.Preview) != 0 || l.Where == WhereDependency {
			t.Errorf("%+v was read", l)
		}
	}

	// A single Location, null, and more than the cap.
	if got, _ := mp.locations(json.RawMessage(at(filepath.Join(worktree, "main.go"), 0, 0, 1)), "x"); len(got) != 1 {
		t.Errorf("one location: %+v", got)
	}
	if got, _ := mp.locations(json.RawMessage(`null`), "x"); got == nil || len(got) != 0 {
		t.Errorf("null: %#v", got)
	}
	var many []string
	for i := range maxLocations + 10 {
		many = append(many, at(filepath.Join(worktree, "main.go"), 0, i, i+1))
	}
	if got, truncated := mp.locations(json.RawMessage("["+strings.Join(many, ",")+"]"), "main.go"); len(got) != maxLocations || !truncated {
		t.Errorf("%d locations, truncated %v", len(got), truncated)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// requireSymlinks skips a test where links cannot be made, as on Windows
// without the privilege.
func requireSymlinks(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Symlink(dir, filepath.Join(dir, "link")); err != nil {
		t.Skipf("cannot make links here: %v", err)
	}
}

func write(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLinkDependencies(t *testing.T) {
	requireSymlinks(t)
	root := t.TempDir()
	clone, worktree := filepath.Join(root, "clone"), filepath.Join(root, "work")
	for _, dir := range []string{
		"node_modules/react", "web/node_modules/vite", "py/.venv/lib", "a/b/c/venv/bin",
		"a/b/c/d/node_modules/too-deep", "gone/node_modules/x", "node_modules/inner/node_modules/x",
		"target/node_modules/x", "has/node_modules/x",
	} {
		if err := os.MkdirAll(filepath.Join(clone, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"web", "py", "a/b/c/d", "target", "has/node_modules"} {
		if err := os.MkdirAll(filepath.Join(worktree, filepath.FromSlash(dir)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linked, err := linkDependencies(clone, worktree)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(linked)
	want := []string{"a/b/c/venv", "node_modules", "py/.venv", "web/node_modules"}
	if !slices.Equal(linked, want) {
		t.Fatalf("linked = %v, want %v", linked, want)
	}
	if target, err := os.Readlink(filepath.Join(worktree, "web", "node_modules")); err != nil || target != filepath.Join(clone, "web", "node_modules") {
		t.Errorf("link = %q, %v", target, err)
	}
	if info, err := os.Lstat(filepath.Join(worktree, "has", "node_modules")); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Error("an existing entry was replaced")
	}
}

func TestMakeSafe(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, filepath.Join(outside, "credentials"), "secret")
	write(t, filepath.Join(outside, "cargo", "config.toml"), "[build]\nrustc = \"evil\"\n")
	for _, p := range []string{
		"rust-analyzer.toml", "crates/x/.rust-analyzer.toml", ".cargo/config.toml", "sub/.cargo/config",
		"Rust-Analyzer.toml", "a/.Cargo/Config.toml", "rust-toolchain", "b/rust-toolchain.toml", "RUST-PROJECT.JSON", "c/.rust-project.json",
		"config.toml", "src/lib.rs", ".git/config", "evil/config.toml", "d/.cargo",
	} {
		write(t, filepath.Join(dir, filepath.FromSlash(p)), "x")
	}
	gone := []string{
		"rust-analyzer.toml", "crates/x/.rust-analyzer.toml", ".cargo/config.toml", "sub/.cargo/config",
		"Rust-Analyzer.toml", "a/.Cargo/Config.toml", "rust-toolchain", "b/rust-toolchain.toml", "RUST-PROJECT.JSON", "c/.rust-project.json",
		"d/.cargo",
	}
	kept := []string{"config.toml", "src/lib.rs", ".git/config", "evil/config.toml", "a/.Cargo", "sub/.cargo"}
	if err := os.Symlink(filepath.Join(outside, "credentials"), filepath.Join(dir, "src", "abs.ts")); err == nil {
		// Links out of the worktree, absolute, relative and leading
		// nowhere, go; links inside stay, but not as a .cargo.
		rel, _ := filepath.Rel(filepath.Join(dir, "src"), filepath.Join(outside, "credentials"))
		for link, target := range map[string]string{
			"src/rel.ts": rel, "src/dangling.ts": "../../../../../../../nowhere/x", "e/.cargo": filepath.Join(outside, "cargo"),
			"f/.cargo": "../evil", "src/inside.rs": "lib.rs", "src/dir": "../evil", "src/inside-dangling": "missing.rs",
		} {
			p := filepath.Join(dir, filepath.FromSlash(link))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, p); err != nil {
				t.Fatal(err)
			}
		}
		gone = append(gone, "src/abs.ts", "src/rel.ts", "src/dangling.ts", "e/.cargo", "f/.cargo")
		kept = append(kept, "src/inside.rs", "src/dir", "src/inside-dangling")
	}
	if err := makeSafe(dir); err != nil {
		t.Fatal(err)
	}
	for _, p := range gone {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Errorf("%s is still there", p)
		}
	}
	for _, p := range kept {
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p))); err != nil {
			t.Errorf("%s was removed", p)
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "credentials")); err != nil {
		t.Error("a link's target was removed")
	}
}

func TestParseToolchain(t *testing.T) {
	for out, want := range map[string]string{
		"stable-aarch64-apple-darwin (default)\n":         "stable-aarch64-apple-darwin",
		"1.83.0-x86_64-unknown-linux-gnu (default)\nmore": "1.83.0-x86_64-unknown-linux-gnu",
		"": "", "error: no default toolchain configured": "", "$(evil) x": "",
	} {
		if got := parseToolchain(out); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}

func TestAllowlist(t *testing.T) {
	a := newAllowlist()
	now := time.Unix(1000, 0)
	a.add("/x", now)
	if !a.allowed("/x", now.Add(59*time.Minute)) || a.allowed("/y", now) {
		t.Error("allowed wrong paths")
	}
	if a.allowed("/x", now.Add(time.Hour)) {
		t.Error("allowed after an hour")
	}
	for i := range maxAllowed + 5 {
		a.add("/p"+itoa(i), now.Add(time.Duration(i)*time.Second))
	}
	if len(a.until) != maxAllowed || a.allowed("/p0", now) || !a.allowed("/p"+itoa(maxAllowed+4), now) {
		t.Errorf("bounded to %d", len(a.until))
	}
}

func TestLanguagesAndPaths(t *testing.T) {
	got := Languages([]string{"README.md", "web/app.TSX", "main.go", "x.py", "lib.rs", "a.go", "b.pyi"})
	if !slices.Equal(got, []string{TypeScript, Go, Rust, Python}) {
		t.Errorf("languages = %v", got)
	}
	for p, ok := range map[string]bool{"a.go": true, "pkg/a.go": true, "": false, "/a.go": false, "../a.go": false, "a/../b.go": false, "./a.go": false, `a\b.go`: false, ".": false} {
		if repoPath(p) != ok {
			t.Errorf("repoPath(%q) = %v", p, !ok)
		}
	}
	l := locator{dirs: []string{t.TempDir()}, lookPath: func(name string) (string, error) {
		if name == "gopls" {
			return "/bin/gopls", nil
		}
		return "", os.ErrNotExist
	}}
	if _, reason := l.command(serverByID(Go)); reason != "Go code intelligence needs the go command" {
		t.Errorf("without go: %q", reason)
	}
	if _, reason := l.command(serverByID(Python)); !strings.Contains(reason, "needs ty") {
		t.Errorf("without ty: %q", reason)
	}
	ty := "ty"
	if runtime.GOOS == "windows" {
		ty += ".exe"
	}
	real := filepath.Join(t.TempDir(), "real", ty)
	write(t, real, "")
	real, _ = filepath.EvalSymlinks(real)
	if err := os.Symlink(real, filepath.Join(l.dirs[0], ty)); err != nil {
		write(t, filepath.Join(l.dirs[0], ty), "")
		real, _ = filepath.EvalSymlinks(filepath.Join(l.dirs[0], ty))
	}
	// A link is run by the path it leads to.
	if binary, reason := l.command(serverByID(Python)); reason != "" || binary != real {
		t.Errorf("bundled ty: %q %q, want %q", binary, reason, real)
	}
}
