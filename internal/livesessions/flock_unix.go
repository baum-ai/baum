//go:build unix

package livesessions

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// probePresenceLock reports whether another process holds an exclusive flock on
// path. A read-only open with LOCK_SH|LOCK_NB contends with an active LOCK_EX
// without blocking or modifying the file.
func probePresenceLock(path string) presenceLock {
	f, err := os.Open(path)
	if err != nil {
		return presenceUnknown
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return presenceUnknown
	}
	err = unix.Flock(int(f.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
		return presenceLocked
	}
	if err != nil {
		return presenceUnknown
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return presenceUnlocked
}
