//go:build !unix

package livesessions

func probePresenceLock(string) presenceLock { return presenceUnknown }
