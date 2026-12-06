package batch

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Standing is where a Person's Batch stands against the Default Branch.
type Standing int

const (
	// NoBatch is no Batch: origin has no branch for it, or merging it into the Default Branch changes nothing, as after
	// a squash merge or once every Change is reverted.
	NoBatch Standing = iota
	// OpenBatch is a Batch that would change the Default Branch when merged.
	OpenBatch
	// ConflictingBatch is a Batch that does not merge cleanly into the Default Branch.
	ConflictingBatch
)

// State is a Batch's Standing and, while it conflicts, the files that conflict.
type State struct {
	Standing Standing
	Files    []string
	// Base and Head are the trees the Batch's diff compares, as object ids in the clone, empty when there is no
	// Batch. While the Batch is open they are the Default Branch and its merge with the Batch; while it conflicts,
	// the commit the Batch last took in from the Default Branch and the Batch, so the diff holds only its own Changes.
	Base, Head string
}

// State is the state of the Batch key names, from the refs the clone last fetched or pushed, never from a View's
// worktree: it merges the Default Branch and the Batch without checking anything out and compares the result with the
// Default Branch. The key DefaultBranch has no Batch.
func (r *Repository) State(key Key) (State, error) {
	if key == DefaultBranch || !r.OnOrigin(key) {
		return State{}, nil
	}
	main, err := r.mainBranch()
	if err != nil {
		return State{}, err
	}
	merged, files, err := r.mergeTree("origin/"+main, "origin/"+string(key))
	if err != nil {
		return State{}, err
	}
	if files != nil {
		base, err := run(r.root, nil, "merge-base", "origin/"+main, "origin/"+string(key))
		if err != nil {
			return State{}, err
		}
		head, err := run(r.root, nil, "rev-parse", "origin/"+string(key))
		if err != nil {
			return State{}, err
		}
		return State{Standing: ConflictingBatch, Files: files, Base: base, Head: head}, nil
	}
	tree, err := run(r.root, nil, "rev-parse", "origin/"+main+"^{tree}")
	if err != nil {
		return State{}, err
	}
	if tree == merged {
		return State{}, nil
	}
	return State{Standing: OpenBatch, Base: tree, Head: merged}, nil
}

// mergeTree merges the commits a and b without touching any worktree and answers the merged tree, or, when they
// conflict, the files that conflict.
func (r *Repository) mergeTree(a, b string) (tree string, conflicts []string, err error) {
	args := []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", a, b}
	cmd := exec.Command("git", args...)
	cmd.Dir = r.root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err = cmd.Run()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var exit *exec.ExitError
	switch {
	case err == nil:
		return lines[0], nil, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return "", lines[1:], nil
	}
	return "", nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()+" "+err.Error()))
}

// mainBranch is the Default Branch's name as a View last learned it from origin, asked of origin when no View has.
func (r *Repository) mainBranch() (string, error) {
	r.mu.Lock()
	main, v := r.main, r.views[DefaultBranch]
	r.mu.Unlock()
	if main != "" {
		return main, nil
	}
	return v.defaultBranch()
}
