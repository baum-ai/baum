// Package gitevidence delegates to github.com/baum-ai/agentsessions/gitevidence.
package gitevidence

import "github.com/baum-ai/agentsessions/gitevidence"

// IsCommitCommand reports whether a shell command appears to run git commit.
func IsCommitCommand(command string) bool { return gitevidence.IsCommitCommand(command) }

// TrustsOnelineLog reports whether command ran git log in a one-line format.
func TrustsOnelineLog(command string) bool { return gitevidence.TrustsOnelineLog(command) }

// CommitSHAs returns every commit SHA reported in stdout.
func CommitSHAs(stdout string, trustOneline bool) []string {
	return gitevidence.CommitSHAs(stdout, trustOneline)
}
