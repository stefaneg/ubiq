package batch

import (
	"errors"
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
	name, err := r.defaultBranch()
	if err != nil {
		return State{}, err
	}
	onto, batch := "origin/"+name, "origin/"+string(key)
	merged, files, err := r.mergeTree(onto, batch)
	if err != nil {
		return State{}, err
	}
	if files != nil {
		base, err := run(r.root, nil, "merge-base", onto, batch)
		if err != nil {
			return State{}, err
		}
		head, err := run(r.root, nil, "rev-parse", batch)
		if err != nil {
			return State{}, err
		}
		return State{Standing: ConflictingBatch, Files: files, Base: base, Head: head}, nil
	}
	tree, err := run(r.root, nil, "rev-parse", onto+"^{tree}")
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
	out, err := output(r.root, nil, "merge-tree", "--write-tree", "--name-only", "--no-messages", a, b)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var exit *exec.ExitError
	switch {
	case err == nil:
		return lines[0], nil, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return "", lines[1:], nil
	}
	return "", nil, err
}
