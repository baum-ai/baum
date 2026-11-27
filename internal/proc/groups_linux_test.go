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

	"golang.org/x/sys/unix"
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

// readFile and writeFile read and replace the groups file at path.
func readFile(t *testing.T, path string) groupsFile {
	t.Helper()
	var file groupsFile
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

func writeFile(t *testing.T, path string, file groupsFile) {
	t.Helper()
	data, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestKillOrphansKillsSubprocessesOfALeaderThatDied: the group's leader is
// gone and its subprocess is still in the daemon's session.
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
	if session, err := unix.Getsid(child); err != nil || session != readFile(t, left).Session {
		t.Fatalf("the subprocess is in session %d (%v), want the recorded %d", session, err, readFile(t, left).Session)
	}
	killed, err := KillOrphans(left)
	if err != nil {
		t.Fatal(err)
	}
	if len(killed) != 1 || killed[0] != cmd.Process.Pid {
		t.Fatalf("killed %v, want [%d]", killed, cmd.Process.Pid)
	}
	waitDead(t, child)
}

// TestKillOrphansLeavesAGroupInAnotherSession: the recorded leader's pid went
// to a process that led its own group in its own session and exited before
// its subprocess, as the first command of a pipeline in a terminal can.
func TestKillOrphansLeavesAGroupInAnotherSession(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "sh", "-c", "sleep 60 & echo $!; wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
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
	ours, err := unix.Getsid(0)
	if err != nil {
		t.Fatal(err)
	}
	ns, err := pidNamespace()
	if err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(t.TempDir(), "agent-groups.json")
	writeFile(t, left, groupsFile{
		Boot: bootID(), Session: ours, PidNS: ns,
		Groups: []groupRecord{{PGID: cmd.Process.Pid, Start: "1"}},
	})
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	if dead(child) {
		t.Fatal("the subprocess died with its leader")
	}
	if killed, err := KillOrphans(left); err != nil || len(killed) != 0 {
		t.Fatalf("KillOrphans = %v, %v; want nothing killed", killed, err)
	}
	time.Sleep(100 * time.Millisecond)
	if dead(child) {
		t.Fatal("a group in another session was killed")
	}
}

func TestKillOrphansIgnoresAnotherPidNamespace(t *testing.T) {
	cmd, child := startGroup(t)
	left := crash(t, cmd)
	file := readFile(t, left)
	file.PidNS = "pid:[1]"
	writeFile(t, left, file)
	if killed, err := KillOrphans(left); err != nil || len(killed) != 0 {
		t.Fatalf("KillOrphans = %v, %v; want nothing killed", killed, err)
	}
	time.Sleep(100 * time.Millisecond)
	if dead(cmd.Process.Pid) || dead(child) {
		t.Fatal("a group another pid namespace recorded was killed")
	}
}

// TestKillOrphansKillsTheRestAfterAFailure: a group that cannot be signalled
// does not leave the others running.
func TestKillOrphansKillsTheRestAfterAFailure(t *testing.T) {
	first, firstChild := startGroup(t)
	second, secondChild := startGroup(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "agent-groups.json")
	RecordGroups(path)
	t.Cleanup(func() { current.Store(nil) })
	Track(first)
	Track(second)
	refused := min(first.Process.Pid, second.Process.Pid)
	kill := killGroup
	killGroup = func(pgid int) error {
		if pgid == refused {
			return syscall.EPERM
		}
		return kill(pgid)
	}
	t.Cleanup(func() { killGroup = kill })
	killed, err := KillOrphans(path)
	if !errors.Is(err, syscall.EPERM) {
		t.Fatalf("KillOrphans error = %v, want EPERM", err)
	}
	other, otherChild, refusedChild := second, secondChild, firstChild
	if refused == second.Process.Pid {
		other, otherChild, refusedChild = first, firstChild, secondChild
	}
	if len(killed) != 1 || killed[0] != other.Process.Pid {
		t.Fatalf("killed %v, want [%d]", killed, other.Process.Pid)
	}
	waitDead(t, otherChild)
	if dead(refusedChild) {
		t.Fatal("the refused group was killed")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the file is still there: %v", err)
	}
}

func TestKillOrphansLeavesAPidAnotherProcessHas(t *testing.T) {
	cmd, child := startGroup(t)
	left := crash(t, cmd)
	// The recorded leader started at another time: the pid is reused.
	file := readFile(t, left)
	file.Groups[0].Start = "1"
	writeFile(t, left, file)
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
	left := crash(t, cmd)
	file := readFile(t, left)
	file.Boot = "another"
	writeFile(t, left, file)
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
