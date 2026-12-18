package gitlocal

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Branch is a local branch of the clone, the commit it points at and when
// that was committed.
type Branch struct {
	Name      string
	Commit    string
	Committed time.Time
}

// LocalBranches lists the clone's local branches (refs/heads), the last
// committed to first; with unmerged, a commit id, only those with commits
// it lacks.
func (r *Repo) LocalBranches(ctx context.Context, unmerged string) ([]Branch, error) {
	args := []string{"for-each-ref", "--sort=-committerdate", "--format=%(objectname) %(committerdate:unix) %(refname:strip=2)"}
	if unmerged != "" {
		if !validOID(unmerged) {
			return nil, ErrInvalidInput
		}
		args = append(args, "--no-merged="+unmerged)
	}
	done, err := r.begin()
	if err != nil {
		return nil, err
	}
	defer done()
	out, err := run(ctx, runSpec{dir: r.dir, env: userEnv(), limit: 4 << 20, timeout: r.opts.CommandTimeout},
		append(args, "refs/heads")...)
	if err != nil {
		return nil, err
	}
	var branches []Branch
	for line := range strings.SplitSeq(strings.TrimRight(string(out), "\n"), "\n") {
		fields := strings.SplitN(line, " ", 3)
		if len(fields) < 3 || !validOID(fields[0]) || fields[2] == "" {
			continue
		}
		at, _ := strconv.ParseInt(fields[1], 10, 64)
		branches = append(branches, Branch{Name: fields[2], Commit: fields[0], Committed: time.Unix(at, 0)})
	}
	return branches, nil
}

// DefaultBranchName is the name of the remote's default branch as the clone
// records it (refs/remotes/<remote>/HEAD), "" when it records none.
func (r *Repo) DefaultBranchName(ctx context.Context, remote string) (string, error) {
	if !validRemoteName(remote) {
		return "", ErrInvalidInput
	}
	done, err := r.begin()
	if err != nil {
		return "", err
	}
	defer done()
	out, err := run(ctx, runSpec{dir: r.dir, env: userEnv(), limit: 8 << 10, timeout: r.opts.CommandTimeout},
		"symbolic-ref", "--quiet", "refs/remotes/"+remote+"/HEAD")
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() == 1 {
			return "", nil
		}
		return "", err
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "refs/remotes/"+remote+"/"), nil
}

// TreeDiff lists the files head's tree adds to base's and those it lacks,
// a rename as both. Nothing is fetched.
func (r *Repo) TreeDiff(ctx context.Context, base, head string) (added, deleted []string, err error) {
	if !validOID(base) || !validOID(head) {
		return nil, nil, ErrInvalidInput
	}
	done, err := r.begin()
	if err != nil {
		return nil, nil, err
	}
	defer done()
	out, err := r.read(ctx, r.opts.MaxComparisonBytes, "diff", "--no-ext-diff", "--no-textconv", "--no-renames",
		"--name-status", "-z", base, head)
	if err != nil {
		return nil, nil, err
	}
	// "<status>\0<path>\0" for each file.
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		switch fields[i] {
		case "A":
			added = append(added, fields[i+1])
		case "D":
			deleted = append(deleted, fields[i+1])
		}
	}
	return added, deleted, nil
}
