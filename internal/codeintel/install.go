package codeintel

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/baum-ai/baum/internal/privatefs"
)

//go:embed language-servers.json
var manifestJSON []byte

const (
	installTimeout    = 5 * time.Minute
	maxDownloadBytes  = 256 << 20
	maxExtractedBytes = 256 << 20
)

// Errors returned by InstallServer and RemoveServer.
var (
	// ErrUnknownServer names a language ID that codeintel does not support.
	ErrUnknownServer = errors.New("codeintel: unknown language server")
	// ErrInstallUnsupported says a server cannot be installed on this computer
	// (no download directory, unsupported platform, or missing prerequisite).
	ErrInstallUnsupported = errors.New("codeintel: language server cannot be installed")
	// ErrServerInstalling says a server cannot be removed while it is being
	// installed.
	ErrServerInstalling = errors.New("codeintel: language server is currently installing")
)

// Server installation states reported by Servers().
const (
	ServerInstalled    = "installed"
	ServerNotInstalled = "not_installed"
	ServerInstalling   = "installing"
	ServerFailed       = "failed"
)

// ServerInfo describes one supported language server for the Settings UI.
type ServerInfo struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Binary      string `json:"binary"`
	Version     string `json:"version"`
	State       string `json:"state"`
	Source      string `json:"source,omitempty"`
	CanInstall  bool   `json:"can_install"`
	CanRemove   bool   `json:"can_remove"`
	Needs       string `json:"needs,omitempty"`
	NeedsMet    bool   `json:"needs_met"`
	NeedsDetail string `json:"needs_detail,omitempty"`
	Error       string `json:"error,omitempty"`
}

// ServersResponse is the payload of GET /api/settings/language-servers.
type ServersResponse struct {
	Available bool         `json:"available"`
	Dir       string       `json:"dir,omitempty"`
	Home      string       `json:"home,omitempty"`
	Servers   []ServerInfo `json:"servers"`
}

type manifestAsset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

type manifestBinary struct {
	Version string                   `json:"version"`
	Assets  map[string]manifestAsset `json:"assets"`
}

type manifestGopls struct {
	Version   string `json:"version"`
	Module    string `json:"module"`
	ModuleSum string `json:"moduleSum"`
	Toolchain string `json:"toolchain"`
}

type serverManifest struct {
	Tsgo         manifestBinary `json:"tsgo"`
	RustAnalyzer manifestBinary `json:"rust-analyzer"`
	Ty           manifestBinary `json:"ty"`
	Gopls        manifestGopls  `json:"gopls"`
}

var (
	parsedManifestOnce sync.Once
	parsedManifest     serverManifest
	parsedManifestErr  error
)

func loadManifest() (serverManifest, error) {
	parsedManifestOnce.Do(func() {
		parsedManifestErr = json.Unmarshal(manifestJSON, &parsedManifest)
	})
	return parsedManifest, parsedManifestErr
}

type installState struct {
	running bool
	err     string
}

type serverInstaller struct {
	manifest func() (serverManifest, error)
	client   *http.Client
	goos     string
	goarch   string
	goCmd    func(ctx context.Context, env []string, args ...string) ([]byte, error)
}

func defaultServerInstaller() *serverInstaller {
	return &serverInstaller{
		manifest: loadManifest,
		client:   &http.Client{Timeout: installTimeout},
		goos:     runtime.GOOS,
		goarch:   runtime.GOARCH,
	}
}

func platformTriple(goos, goarch string) string {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "aarch64-apple-darwin"
	case "darwin/amd64":
		return "x86_64-apple-darwin"
	case "linux/arm64":
		return "aarch64-unknown-linux-gnu"
	case "linux/amd64":
		return "x86_64-unknown-linux-gnu"
	case "windows/amd64":
		return "x86_64-pc-windows-msvc"
	default:
		return ""
	}
}

func (m *Manager) isInstalling(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.installs[id]
	return st != nil && st.running
}

func (si *serverInstaller) versionOf(man serverManifest, id string) string {
	switch id {
	case TypeScript:
		return man.Tsgo.Version
	case Go:
		return man.Gopls.Version
	case Rust:
		return man.RustAnalyzer.Version
	case Python:
		return man.Ty.Version
	default:
		return ""
	}
}

func (si *serverInstaller) assetFor(man serverManifest, id string) (manifestAsset, string, bool) {
	triple := platformTriple(si.goos, si.goarch)
	if triple == "" {
		return manifestAsset{}, "", false
	}
	var assets map[string]manifestAsset
	switch id {
	case TypeScript:
		assets = man.Tsgo.Assets
	case Rust:
		assets = man.RustAnalyzer.Assets
	case Python:
		assets = man.Ty.Assets
	default:
		return manifestAsset{}, triple, false
	}
	asset, ok := assets[triple]
	return asset, triple, ok && asset.URL != "" && asset.SHA256 != ""
}

func (m *Manager) canInstall(man serverManifest, s *server, needsMet bool) (bool, string) {
	if m.opts.ServersDir == "" {
		return false, "no app directory configured for downloaded language servers"
	}
	if s.id == Go {
		if !needsMet {
			return false, s.needsReason
		}
		if man.Gopls.Module == "" || man.Gopls.Version == "" || man.Gopls.ModuleSum == "" {
			return false, "gopls is not configured in the manifest"
		}
		return true, ""
	}
	if _, _, ok := m.installer.assetFor(man, s.id); !ok {
		return false, fmt.Sprintf("no prebuilt %s download for %s/%s", s.binary, m.installer.goos, m.installer.goarch)
	}
	return true, ""
}

// Servers reports every supported language server, whether it is available on
// this computer, where it comes from, and whether it can be downloaded or
// removed.
func (m *Manager) Servers() ServersResponse {
	man, _ := m.installer.manifest()
	m.mu.Lock()
	snap := make(map[string]installState, len(m.installs))
	for id, st := range m.installs {
		snap[id] = *st
	}
	m.mu.Unlock()

	list := make([]ServerInfo, 0, len(servers))
	for _, s := range servers {
		found, src := m.locate.lookupWithSource(s.binary)
		needsMet := m.locate.hasNeed(s)
		canInstall, _ := m.canInstall(man, s, needsMet)
		info := ServerInfo{
			ID:         s.id,
			Label:      s.label,
			Binary:     s.binary,
			Version:    m.installer.versionOf(man, s.id),
			Needs:      s.needs,
			NeedsMet:   needsMet,
			CanInstall: canInstall,
		}
		if !needsMet {
			info.NeedsDetail = s.needsReason
		}
		st := snap[s.id]
		switch {
		case st.running:
			info.State = ServerInstalling
		case found != "":
			info.State = ServerInstalled
			info.Source = src
			info.CanRemove = src == sourceDownloaded && m.opts.ServersDir != ""
		case st.err != "":
			info.State = ServerFailed
			info.Error = st.err
		default:
			info.State = ServerNotInstalled
		}
		list = append(list, info)
	}
	return ServersResponse{
		Available: true,
		Dir:       m.opts.ServersDir,
		Home:      m.home,
		Servers:   list,
	}
}

// InstallServer starts downloading (or for Go, building) the pinned language
// server for id into Options.ServersDir in the background. Calling it while
// an installation for id is already running is a no-op.
func (m *Manager) InstallServer(id string) error {
	s := serverByID(id)
	if s == nil {
		return ErrUnknownServer
	}
	man, err := m.installer.manifest()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInstallUnsupported, err)
	}
	needsMet := m.locate.hasNeed(s)
	if ok, reason := m.canInstall(man, s, needsMet); !ok {
		return fmt.Errorf("%w: %s", ErrInstallUnsupported, reason)
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return fmt.Errorf("%w: code intelligence has stopped", ErrInstallUnsupported)
	}
	st := m.installs[id]
	if st != nil && st.running {
		m.mu.Unlock()
		return nil
	}
	m.installs[id] = &installState{running: true}
	m.wg.Add(1)
	m.mu.Unlock()

	go func() {
		defer m.wg.Done()
		ctx, cancel := context.WithTimeout(m.life, installTimeout)
		defer cancel()
		err := m.runInstall(ctx, man, s)
		m.mu.Lock()
		if err != nil {
			m.log.Warn("language server install failed", "language", s.id, "binary", s.binary, "err", err)
			m.installs[id] = &installState{running: false, err: err.Error()}
		} else {
			m.log.Info("language server installed", "language", s.id, "binary", s.binary, "dir", m.opts.ServersDir)
			m.installs[id] = &installState{running: false}
			// Clear any previous failure state so open reviews retry right away.
			for _, w := range m.workspaces {
				if lang := w.langs[s.id]; lang != nil {
					lang.failed = ""
					lang.crashed = time.Time{}
				}
			}
		}
		m.mu.Unlock()
	}()
	return nil
}

// RemoveServer deletes a downloaded language server from Options.ServersDir
// after stopping any running process for that language.
func (m *Manager) RemoveServer(id string) error {
	s := serverByID(id)
	if s == nil {
		return ErrUnknownServer
	}
	if m.opts.ServersDir == "" {
		return fmt.Errorf("%w: no app directory configured", ErrInstallUnsupported)
	}
	m.mu.Lock()
	if st := m.installs[id]; st != nil && st.running {
		m.mu.Unlock()
		return ErrServerInstalling
	}
	var procs []*process
	for _, w := range m.workspaces {
		if lang := w.langs[id]; lang != nil && lang.proc != nil {
			procs = append(procs, lang.proc)
			lang.proc = nil
			lang.failed = ""
		}
	}
	delete(m.installs, id)
	m.mu.Unlock()

	for _, p := range procs {
		p.stop()
	}
	for _, p := range procs {
		select {
		case <-p.exited:
		case <-time.After(stopGrace + time.Second):
			p.kill()
		}
	}

	if err := os.Remove(filepath.Join(m.opts.ServersDir, m.installer.exeName(s.binary))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.id == TypeScript {
		entries, err := os.ReadDir(m.opts.ServersDir)
		if err == nil {
			for _, e := range entries {
				if tsLibFilePattern.MatchString(e.Name()) {
					_ = os.Remove(filepath.Join(m.opts.ServersDir, e.Name()))
				}
			}
		}
	}
	return nil
}

var tsLibFilePattern = regexp.MustCompile(`^lib(?:\..*)?\.d\.ts$`)

func (si *serverInstaller) exeName(name string) string {
	if si.goos == "windows" {
		return name + ".exe"
	}
	return name
}

func (m *Manager) runInstall(ctx context.Context, man serverManifest, s *server) error {
	if err := privatefs.MkdirAll(m.opts.ServersDir); err != nil {
		return fmt.Errorf("create language servers directory: %w", err)
	}
	switch s.id {
	case TypeScript:
		return m.installTsgo(ctx, man)
	case Rust:
		return m.installRustAnalyzer(ctx, man)
	case Python:
		return m.installTy(ctx, man)
	case Go:
		return m.installGopls(ctx, man)
	default:
		return ErrUnknownServer
	}
}

func (m *Manager) fetchVerified(ctx context.Context, asset manifestAsset) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := m.installer.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}
	data, err := readReaderCapped(resp.Body, maxDownloadBytes)
	if err != nil {
		return nil, fmt.Errorf("download failed: %w", err)
	}
	sum := sha256.Sum256(data)
	actual := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actual, asset.SHA256) {
		return nil, fmt.Errorf("checksum mismatch: got %s, expected %s", actual, asset.SHA256)
	}
	return data, nil
}

func writeAtomic(dir, name string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(dir, ".install-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, filepath.Join(dir, name)); err != nil {
		return err
	}
	ok = true
	return nil
}

func (m *Manager) installTsgo(ctx context.Context, man serverManifest) error {
	asset, _, ok := m.installer.assetFor(man, TypeScript)
	if !ok {
		return ErrInstallUnsupported
	}
	data, err := m.fetchVerified(ctx, asset)
	if err != nil {
		return err
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("open typescript archive: %w", err)
	}
	defer func() { _ = gz.Close() }()

	tscPath := "package/lib/" + m.installer.exeName("tsc")
	var binBytes []byte
	libs := map[string][]byte{}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read typescript archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if name == tscPath {
			b, err := readReaderCapped(tr, maxExtractedBytes)
			if err != nil {
				return fmt.Errorf("extract %s: %w", name, err)
			}
			binBytes = b
			continue
		}
		if rest, ok := strings.CutPrefix(name, "package/lib/"); ok && tsLibFilePattern.MatchString(rest) {
			b, err := readReaderCapped(tr, maxExtractedBytes)
			if err != nil {
				return fmt.Errorf("extract %s: %w", name, err)
			}
			libs[rest] = b
		}
	}
	if len(binBytes) == 0 {
		return fmt.Errorf("typescript archive missing %s", tscPath)
	}
	if len(libs["lib.d.ts"]) == 0 {
		return errors.New("typescript archive missing lib.d.ts")
	}
	// Write all lib*.d.ts files before placing the binary so a concurrent
	// lookup never sees tsgo before its type declarations exist.
	for name, content := range libs {
		if err := writeAtomic(m.opts.ServersDir, name, content, 0o644); err != nil {
			return err
		}
	}
	return writeAtomic(m.opts.ServersDir, m.installer.exeName("tsgo"), binBytes, 0o755)
}

func (m *Manager) installRustAnalyzer(ctx context.Context, man serverManifest) error {
	asset, _, ok := m.installer.assetFor(man, Rust)
	if !ok {
		return ErrInstallUnsupported
	}
	data, err := m.fetchVerified(ctx, asset)
	if err != nil {
		return err
	}
	if m.installer.goos == "windows" {
		binBytes, err := readZipEntry(data, "rust-analyzer.exe")
		if err != nil {
			return err
		}
		return writeAtomic(m.opts.ServersDir, "rust-analyzer.exe", binBytes, 0o755)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("decompress rust-analyzer: %w", err)
	}
	defer func() { _ = gz.Close() }()
	binBytes, err := readReaderCapped(gz, maxExtractedBytes)
	if err != nil {
		return fmt.Errorf("decompress rust-analyzer: %w", err)
	}
	return writeAtomic(m.opts.ServersDir, "rust-analyzer", binBytes, 0o755)
}

func (m *Manager) installTy(ctx context.Context, man serverManifest) error {
	asset, triple, ok := m.installer.assetFor(man, Python)
	if !ok {
		return ErrInstallUnsupported
	}
	data, err := m.fetchVerified(ctx, asset)
	if err != nil {
		return err
	}
	if m.installer.goos == "windows" {
		binBytes, err := readZipEntry(data, "ty.exe")
		if err != nil {
			return err
		}
		return writeAtomic(m.opts.ServersDir, "ty.exe", binBytes, 0o755)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("open ty archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	want := "ty-" + triple + "/ty"
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read ty archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if strings.TrimPrefix(hdr.Name, "./") == want {
			binBytes, err := readReaderCapped(tr, maxExtractedBytes)
			if err != nil {
				return fmt.Errorf("extract ty: %w", err)
			}
			return writeAtomic(m.opts.ServersDir, "ty", binBytes, 0o755)
		}
	}
	return fmt.Errorf("ty archive missing %s", want)
}

func (m *Manager) installGopls(ctx context.Context, man serverManifest) error {
	gopls := man.Gopls
	runGo := m.installer.goCmd
	if runGo == nil {
		goBin, err := m.locate.lookPath("go")
		if err != nil {
			return errors.New("Go code intelligence needs the go command")
		}
		runGo = func(ctx context.Context, extraEnv []string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, goBin, args...)
			cmd.Dir = os.TempDir()
			cmd.Env = append(os.Environ(), extraEnv...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				msg := strings.TrimSpace(string(out))
				if msg != "" {
					if idx := strings.LastIndexByte(msg, '\n'); idx >= 0 {
						msg = strings.TrimSpace(msg[idx+1:])
					}
					return out, fmt.Errorf("go %s: %s", strings.Join(args, " "), msg)
				}
				return out, fmt.Errorf("go %s: %w", strings.Join(args, " "), err)
			}
			return out, nil
		}
	}
	baseEnv := []string{
		"CGO_ENABLED=0",
		"GOWORK=off",
		"GOTOOLCHAIN=" + gopls.Toolchain,
	}
	pkg := gopls.Module + "@" + gopls.Version
	raw, err := runGo(ctx, baseEnv, "mod", "download", "-json", pkg)
	if err != nil {
		return err
	}
	var dl struct {
		Sum string `json:"Sum"`
	}
	// GOTOOLCHAIN downloads may print lines before the JSON object; decode
	// from the first '{'.
	if idx := bytes.IndexByte(raw, '{'); idx >= 0 {
		raw = raw[idx:]
	}
	if err := json.Unmarshal(raw, &dl); err != nil {
		return fmt.Errorf("parse go mod download output: %w", err)
	}
	if dl.Sum != gopls.ModuleSum {
		return fmt.Errorf("gopls checksum mismatch: got %s, expected %s", dl.Sum, gopls.ModuleSum)
	}

	work, err := os.MkdirTemp("", "baum-gopls-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()

	installEnv := append(baseEnv, "GOBIN="+work)
	if _, err := runGo(ctx, installEnv, "install", "-trimpath", pkg); err != nil {
		return err
	}
	exe := m.installer.exeName("gopls")
	built := filepath.Join(work, exe)
	binBytes, err := os.ReadFile(built)
	if err != nil {
		return fmt.Errorf("read built gopls: %w", err)
	}
	return writeAtomic(m.opts.ServersDir, exe, binBytes, 0o755)
}

func readZipEntry(data []byte, want string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open zip archive: %w", err)
	}
	for _, f := range zr.File {
		if f.Name == want {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer func() { _ = rc.Close() }()
			return readReaderCapped(rc, maxExtractedBytes)
		}
	}
	return nil, fmt.Errorf("zip archive missing %s", want)
}

func readReaderCapped(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errTooLarge
	}
	return data, nil
}
