package codeintel

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestLanguageServersManifestMatchesDesktop(t *testing.T) {
	desktopPath := filepath.Join("..", "..", "desktop", "language-servers.json")
	desktop, err := os.ReadFile(desktopPath)
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("desktop/language-servers.json not present in isolated build")
	}
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace(manifestJSON), bytes.TrimSpace(desktop)) {
		t.Fatalf("oss/internal/codeintel/language-servers.json differs from oss/desktop/language-servers.json; keep them identical")
	}
	man, err := loadManifest()
	if err != nil {
		t.Fatalf("loadManifest: %v", err)
	}
	if man.Tsgo.Version == "" || man.RustAnalyzer.Version == "" || man.Ty.Version == "" || man.Gopls.Version == "" {
		t.Fatalf("manifest missing version: %+v", man)
	}
}

func makeTarGz(t *testing.T, files map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func makeGz(t *testing.T, content string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func makeZip(t *testing.T, files map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func waitServerState(t *testing.T, m *Manager, id, want string) ServerInfo {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		for _, s := range m.Servers().Servers {
			if s.ID == id && s.State == want {
				return s
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("server %s did not reach %q; servers = %+v", id, want, m.Servers().Servers)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// testInstallPlatform is the platform the install tests download for: Linux
// archives, or Windows ones on Windows, where the locator looks for .exe
// files and would not find the Linux binaries' names.
func testInstallPlatform() (goos, triple string) {
	if runtime.GOOS == "windows" {
		return "windows", "x86_64-pc-windows-msvc"
	}
	return "linux", "x86_64-unknown-linux-gnu"
}

func TestInstallTsgoRustAnalyzerTyAndRemove(t *testing.T) {
	goos, triple := testInstallPlatform()
	tsBytes, tsSum := makeTarGz(t, map[string]string{
		"package/lib/" + binaryName("tsc"): "#!/bin/sh\necho tsgo\n",
		"package/lib/lib.d.ts":             "// core\n",
		"package/lib/lib.esnext.d.ts":      "// esnext\n",
		"package/README.md":                "ignored",
	})
	var raBytes, tyBytes []byte
	var raSum, tySum string
	if goos == "windows" {
		raBytes, raSum = makeZip(t, map[string]string{"rust-analyzer.exe": "win-ra"})
		tyBytes, tySum = makeZip(t, map[string]string{"ty.exe": "win-ty"})
	} else {
		raBytes, raSum = makeGz(t, "#!/bin/sh\necho rust-analyzer\n")
		tyBytes, tySum = makeTarGz(t, map[string]string{
			"ty-" + triple + "/ty": "#!/bin/sh\necho ty\n",
		})
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tsgo.tgz":
			_, _ = w.Write(tsBytes)
		case "/rust-analyzer":
			_, _ = w.Write(raBytes)
		case "/ty":
			_, _ = w.Write(tyBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	serversDir := filepath.Join(t.TempDir(), "app-servers")
	m := New(Options{Dir: filepath.Join(t.TempDir(), "work"), ServersDir: serversDir})
	defer m.Close()
	m.locate = locator{
		serversDir: serversDir,
		lookPath:   func(string) (string, error) { return "", exec.ErrNotFound },
	}
	m.installer = &serverInstaller{
		manifest: func() (serverManifest, error) {
			return serverManifest{
				Tsgo: manifestBinary{
					Version: "7.0.2",
					Assets:  map[string]manifestAsset{triple: {URL: srv.URL + "/tsgo.tgz", SHA256: tsSum}},
				},
				RustAnalyzer: manifestBinary{
					Version: "2026-11-30",
					Assets:  map[string]manifestAsset{triple: {URL: srv.URL + "/rust-analyzer", SHA256: raSum}},
				},
				Ty: manifestBinary{
					Version: "1.2.0",
					Assets:  map[string]manifestAsset{triple: {URL: srv.URL + "/ty", SHA256: tySum}},
				},
			}, nil
		},
		client: srv.Client(),
		goos:   goos,
		goarch: "amd64",
	}

	// Initially unavailable and flagged as missing so the review page links to Settings.
	target := Target{Clone: t.TempDir(), Head: strings.Repeat("a", 40)}
	st := m.Status(target, []string{"a.ts", "b.py"})
	if len(st.Languages) != 2 || !st.Languages[0].Missing || st.Languages[0].State != StateUnavailable {
		t.Fatalf("initial status = %+v", st.Languages)
	}
	ans, err := m.Query(context.Background(), target, Query{Kind: KindHover, Path: "a.ts", Line: 1, Character: 0})
	if err != nil || ans.Unavailable == "" || !ans.Missing {
		t.Fatalf("initial hover query = %+v, err=%v; want unavailable + missing", ans, err)
	}

	// Install TypeScript, Rust, and Python into the app-specific directory.
	for _, id := range []string{TypeScript, Rust, Python} {
		if err := m.InstallServer(id); err != nil {
			t.Fatalf("InstallServer(%s): %v", id, err)
		}
		info := waitServerState(t, m, id, ServerInstalled)
		if info.Source != sourceDownloaded || !info.CanRemove {
			t.Fatalf("%s installed info = %+v", id, info)
		}
	}

	// Verify tsgo and its lib*.d.ts files were extracted into serversDir only.
	for _, name := range []string{binaryName("tsgo"), "lib.d.ts", "lib.esnext.d.ts", binaryName("rust-analyzer"), binaryName("ty")} {
		if _, err := os.Stat(filepath.Join(serversDir, name)); err != nil {
			t.Fatalf("expected %s in %s: %v", name, serversDir, err)
		}
	}
	if _, err := os.Stat(filepath.Join(serversDir, "README.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected file README.md extracted")
	}

	// Remove TypeScript and confirm both binary and lib*.d.ts files are deleted.
	if err := m.RemoveServer(TypeScript); err != nil {
		t.Fatalf("RemoveServer(typescript): %v", err)
	}
	for _, name := range []string{binaryName("tsgo"), "lib.d.ts", "lib.esnext.d.ts"} {
		if _, err := os.Stat(filepath.Join(serversDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected %s removed, err=%v", name, err)
		}
	}
	waitServerState(t, m, TypeScript, ServerNotInstalled)
}

func TestInstallRejectsBadChecksum(t *testing.T) {
	triple := "x86_64-unknown-linux-gnu"
	raBytes, _ := makeGz(t, "tampered")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(raBytes)
	}))
	defer srv.Close()

	serversDir := filepath.Join(t.TempDir(), "app-servers")
	m := New(Options{Dir: filepath.Join(t.TempDir(), "work"), ServersDir: serversDir})
	defer m.Close()
	m.locate = locator{
		serversDir: serversDir,
		lookPath:   func(string) (string, error) { return "", exec.ErrNotFound },
	}
	m.installer = &serverInstaller{
		manifest: func() (serverManifest, error) {
			return serverManifest{
				RustAnalyzer: manifestBinary{
					Version: "2026-11-30",
					Assets:  map[string]manifestAsset{triple: {URL: srv.URL + "/ra.gz", SHA256: strings.Repeat("0", 64)}},
				},
			}, nil
		},
		client: srv.Client(),
		goos:   "linux",
		goarch: "amd64",
	}

	if err := m.InstallServer(Rust); err != nil {
		t.Fatal(err)
	}
	info := waitServerState(t, m, Rust, ServerFailed)
	if !strings.Contains(info.Error, "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %q", info.Error)
	}
	if _, err := os.Stat(filepath.Join(serversDir, "rust-analyzer")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tampered binary should not be installed")
	}
}

func TestInstallGoplsVerifiesSumAndInstallsToServersDir(t *testing.T) {
	serversDir := filepath.Join(t.TempDir(), "app-servers")
	m := New(Options{Dir: filepath.Join(t.TempDir(), "work"), ServersDir: serversDir})
	defer m.Close()
	m.locate = locator{
		serversDir: serversDir,
		lookPath: func(name string) (string, error) {
			if name == "go" {
				return "/usr/bin/go", nil
			}
			return "", exec.ErrNotFound
		},
	}

	var sawGobin string
	m.installer = &serverInstaller{
		manifest: func() (serverManifest, error) {
			return serverManifest{
				Gopls: manifestGopls{
					Version:   "v0.24.0",
					Module:    "golang.org/x/tools/gopls",
					ModuleSum: "h1:expectedsum=",
					Toolchain: "go1.27.4",
				},
			}, nil
		},
		goos:   runtime.GOOS,
		goarch: runtime.GOARCH,
		goCmd: func(_ context.Context, env []string, args ...string) ([]byte, error) {
			if len(args) >= 2 && args[0] == "mod" && args[1] == "download" {
				return []byte("go: downloading go1.27.4\n{\"Sum\":\"h1:expectedsum=\"}\n"), nil
			}
			if len(args) >= 1 && args[0] == "install" {
				for _, kv := range env {
					if v, ok := strings.CutPrefix(kv, "GOBIN="); ok {
						sawGobin = v
					}
				}
				if sawGobin == "" {
					t.Error("expected GOBIN to isolate build from user directories")
				}
				if err := os.WriteFile(filepath.Join(sawGobin, binaryName("gopls")), []byte("fake-gopls"), 0o755); err != nil {
					return nil, err
				}
				return nil, nil
			}
			return nil, errors.New("unexpected go command")
		},
	}

	if err := m.InstallServer(Go); err != nil {
		t.Fatalf("InstallServer(go): %v", err)
	}
	info := waitServerState(t, m, Go, ServerInstalled)
	if info.Source != sourceDownloaded || !info.CanRemove {
		t.Fatalf("gopls installed info = %+v", info)
	}
	got, err := os.ReadFile(filepath.Join(serversDir, binaryName("gopls")))
	if err != nil || string(got) != "fake-gopls" {
		t.Fatalf("installed gopls = %q, err = %v", got, err)
	}
}

func TestInstallWindowsZip(t *testing.T) {
	triple := "x86_64-pc-windows-msvc"
	raBytes, raSum := makeZip(t, map[string]string{"rust-analyzer.exe": "win-ra"})
	tyBytes, tySum := makeZip(t, map[string]string{"ty.exe": "win-ty"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ra.zip":
			_, _ = w.Write(raBytes)
		case "/ty.zip":
			_, _ = w.Write(tyBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	serversDir := filepath.Join(t.TempDir(), "app-servers")
	m := New(Options{Dir: filepath.Join(t.TempDir(), "work"), ServersDir: serversDir})
	defer m.Close()
	m.installer = &serverInstaller{
		manifest: func() (serverManifest, error) {
			return serverManifest{
				RustAnalyzer: manifestBinary{
					Version: "2026-11-30",
					Assets:  map[string]manifestAsset{triple: {URL: srv.URL + "/ra.zip", SHA256: raSum}},
				},
				Ty: manifestBinary{
					Version: "1.2.0",
					Assets:  map[string]manifestAsset{triple: {URL: srv.URL + "/ty.zip", SHA256: tySum}},
				},
			}, nil
		},
		client: srv.Client(),
		goos:   "windows",
		goarch: "amd64",
	}

	if err := m.runInstall(context.Background(), func() serverManifest { man, _ := m.installer.manifest(); return man }(), serverByID(Rust)); err != nil {
		t.Fatal(err)
	}
	if err := m.runInstall(context.Background(), func() serverManifest { man, _ := m.installer.manifest(); return man }(), serverByID(Python)); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(serversDir, "rust-analyzer.exe")); err != nil || string(got) != "win-ra" {
		t.Fatalf("rust-analyzer.exe = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(serversDir, "ty.exe")); err != nil || string(got) != "win-ty" {
		t.Fatalf("ty.exe = %q, %v", got, err)
	}
}
