package proc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startGroup starts a shell in its own group, as an agent is, with one
// subprocess, and returns the shell and the subprocess's pid.
func startGroup(t *testing.T) (*exec.Cmd, int) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "sleep 60 & echo $!; wait")
	Configure(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Wait() })
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	return cmd, child
}

// dead reports whether pid has exited: gone, or a zombie nobody reaped yet.
func dead(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true
	}
	fields := strings.Fields(string(stat[strings.LastIndexByte(string(stat), ')')+1:]))
	return len(fields) > 0 && (fields[0] == "Z" || fields[0] == "X")
}

func waitDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !dead(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d is still running", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// crash records cmd's group as a running daemon does and returns the file a
// crash would leave behind.
func crash(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "agent-groups.json")
	RecordGroups(path)
	t.Cleanup(func() { current.Store(nil) })
	Track(cmd)
	left := filepath.Join(dir, "left.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return left
}

func TestKillOrphansKillsTheGroupACrashLeft(t *testing.T) {
	cmd, child := startGroup(t)
	left := crash(t, cmd)
	killed, err := KillOrphans(left)
	if err != nil {
		t.Fatal(err)
	}
	if len(killed) != 1 || killed[0] != cmd.Process.Pid {
		t.Fatalf("killed %v, want [%d]", killed, cmd.Process.Pid)
	}
	waitDead(t, cmd.Process.Pid)
	waitDead(t, child)
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file is still there: %v", err)
	}
}

func TestKillOrphansKillsSubprocessesOfALeaderThatDied(t *testing.T) {
	cmd, child := startGroup(t)
	left := crash(t, cmd)
	// On Linux the leader dies with the daemon; its subprocesses do not.
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if dead(child) {
		t.Fatal("the subprocess died with its leader")
	}
	if _, err := KillOrphans(left); err != nil {
		t.Fatal(err)
	}
	waitDead(t, child)
}

func TestKillOrphansLeavesAPidAnotherProcessHas(t *testing.T) {
	cmd, child := startGroup(t)
	left := crash(t, cmd)
	// The recorded leader started at another time: the pid is reused.
	var file groupsFile
	data, _ := os.ReadFile(left)
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	file.Groups[0].Start = "1"
	data, _ = json.Marshal(file)
	if err := os.WriteFile(left, data, 0o600); err != nil {
		t.Fatal(err)
	}
	killed, err := KillOrphans(left)
	if err != nil || len(killed) != 0 {
		t.Fatalf("KillOrphans = %v, %v; want nothing killed", killed, err)
	}
	time.Sleep(100 * time.Millisecond)
	if dead(cmd.Process.Pid) || dead(child) {
		t.Fatal("a process that is not the recorded one was killed")
	}
}

func TestKillOrphansIgnoresAnotherBoot(t *testing.T) {
	cmd, child := startGroup(t)
	left := filepath.Join(t.TempDir(), "agent-groups.json")
	start, err := processStart(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"boot":"another","groups":[{"pgid":%d,"start":%q}]}`, cmd.Process.Pid, start)
	if err := os.WriteFile(left, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if killed, err := KillOrphans(left); err != nil || len(killed) != 0 {
		t.Fatalf("KillOrphans = %v, %v; want nothing killed", killed, err)
	}
	time.Sleep(100 * time.Millisecond)
	if dead(cmd.Process.Pid) || dead(child) {
		t.Fatal("a group another boot recorded was killed")
	}
}

func TestTrackForgetsAGroupThatExited(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent-groups.json")
	RecordGroups(path)
	t.Cleanup(func() { current.Store(nil) })
	first, _ := startGroup(t)
	second, _ := startGroup(t)
	untrackFirst := Track(first)
	untrackSecond := Track(second)
	untrackFirst()
	untrackFirst()
	var file groupsFile
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Groups) != 1 || file.Groups[0].PGID != second.Process.Pid {
		t.Fatalf("recorded %+v, want only %d", file.Groups, second.Process.Pid)
	}
	untrackSecond()
	data, _ = os.ReadFile(path)
	if err := json.Unmarshal(data, &file); err != nil || len(file.Groups) != 0 {
		t.Fatalf("recorded %+v (%v), want none", file.Groups, err)
	}
}

// TestCommandDiesWithItsParent runs a parent (this test binary again) that
// starts a configured command, kills the parent as a crash would, and expects
// the command to die too.
func TestCommandDiesWithItsParent(t *testing.T) {
	if os.Getenv("PROC_TEST_PARENT") == "1" {
		cmd := exec.CommandContext(context.Background(), "sleep", "60")
		Configure(cmd)
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println(cmd.Process.Pid)
		select {}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	parent := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCommandDiesWithItsParent$")
	parent.Env = append(os.Environ(), "PROC_TEST_PARENT=1")
	parent.Stderr = os.Stderr
	stdout, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	if err := parent.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = parent.Wait()
	waitDead(t, child)
}
