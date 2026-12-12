package livesessions

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/baum-ai/agentsessions/antigravitytranscript"

	"github.com/baum-ai/baum/internal/focus"
	"github.com/baum-ai/baum/internal/hookevents"
)

type presenceLock int

const (
	presenceUnknown presenceLock = iota
	presenceLocked
	presenceUnlocked
)

// AntigravityProcesses tells the tracker whether an Antigravity (agy CLI)
// session is still open or has closed, since Antigravity sends no SessionEnd
// hook.
//
// Primary signal: agy holds an exclusive flock on
// <appDir>/presence/<conversation-id>.lock while a conversation is open, and
// releases it when the user exits, switches conversations, or the process
// crashes. Fallback signal (when no presence lock file exists): checks whether
// the Antigravity ancestor process captured in Terminal.Processes still runs
// with the same PID and start time.
type AntigravityProcesses struct {
	// Home holds ~/.gemini; empty is the user's home and also honors
	// ANTIGRAVITY_APP_DATA_DIR.
	Home string

	// Tests replace the presence lock probe and process liveness check.
	lockState    func(path string) presenceLock
	processAlive func(hookevents.Process) (alive, known bool)
}

// Alive is a Tracker's Alive: whether an Antigravity session's presence lock is
// currently held, keeping an open idle session tracked past DropAfter.
func (a *AntigravityProcesses) Alive(agent, id string) bool {
	if agent != AgentAntigravity {
		return false
	}
	return a.presence(id) == presenceLocked
}

// Closed is a Tracker's Closed: whether an open Antigravity session has closed.
// It checks the per-conversation presence lock first and falls back to the
// captured Antigravity ancestor process when no lock file exists. Unknown
// states return false so sessions are never closed speculatively.
func (a *AntigravityProcesses) Closed(agent, id string, terminal *hookevents.Terminal) bool {
	if agent != AgentAntigravity {
		return false
	}
	switch a.presence(id) {
	case presenceLocked:
		return false
	case presenceUnlocked:
		return true
	}
	p, ok := antigravityAncestor(terminal)
	if !ok {
		return false
	}
	check := a.processAlive
	if check == nil {
		check = focus.ProcessAlive
	}
	alive, known := check(p)
	return known && !alive
}

func (a *AntigravityProcesses) presence(id string) presenceLock {
	if !safeID.MatchString(id) {
		return presenceUnknown
	}
	probe := a.lockState
	if probe == nil {
		probe = probePresenceLock
	}
	sawUnlocked := false
	for _, dir := range a.appDirs() {
		switch probe(filepath.Join(dir, "presence", id+".lock")) {
		case presenceLocked:
			return presenceLocked
		case presenceUnlocked:
			sawUnlocked = true
		}
	}
	if sawUnlocked {
		return presenceUnlocked
	}
	return presenceUnknown
}

func (a *AntigravityProcesses) appDirs() []string {
	if a.Home != "" {
		dirs := make([]string, 0, len(antigravitytranscript.AppDirNames))
		for _, name := range antigravitytranscript.AppDirNames {
			dirs = append(dirs, filepath.Join(a.Home, ".gemini", name))
		}
		return dirs
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return antigravitytranscript.DefaultAppDirs(home)
}

func antigravityAncestor(terminal *hookevents.Terminal) (hookevents.Process, bool) {
	if terminal == nil {
		return hookevents.Process{}, false
	}
	for _, p := range terminal.Processes {
		if p.PID > 1 && p.Start != "" && isAntigravityProcess(p.Name) {
			return p, true
		}
	}
	return hookevents.Process{}, false
}

func isAntigravityProcess(name string) bool {
	name = strings.ToLower(filepath.Base(name))
	return name == "agy" || name == "agy.exe" ||
		name == "antigravity" || name == "antigravity.exe" ||
		strings.HasPrefix(name, "language_server")
}
