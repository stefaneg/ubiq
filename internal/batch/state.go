package batch

import (
	"errors"
	"os/exec"
	"strings"

	"github.com/stefaneg/ubiq/internal/prose"
)

// State is a Batch's state: none, open or in conflict with the Default Branch, the files that conflict while it
// does, and the trees its diff compares.
type State struct {
	standing standing
	Files    []string // the files that conflict, none unless the Batch conflicts
	// Base and Head are the trees the Batch's diff compares, empty when there is no Batch. While the Batch is open
	// they are the Default Branch and its merge with the Batch; while it conflicts, the commit the Batch last took in
	// from the Default Branch and the Batch, so the diff holds only its own Changes.
	Base, Head Treeish
}

// standing is where a Batch stands against the Default Branch.
type standing int

const (
	// none is no Batch: origin has no branch for it, or merging it into the Default Branch changes nothing, as after
	// a squash merge or once every Change is reverted.
	none standing = iota
	// open is a Batch that would change the Default Branch when merged.
	open
	// conflicting is a Batch that does not merge cleanly into the Default Branch.
	conflicting
)

// Treeish names a tree in the clone by object id, a commit's or a tree's, that a Domain Model can be read from.
type Treeish string

// None tells whether there is no Batch.
func (s State) None() bool { return s.standing == none }

// Open tells whether the Batch would change the Default Branch when merged, and merges cleanly.
func (s State) Open() bool { return s.standing == open }

// Conflicting tells whether the Batch does not merge cleanly into the Default Branch.
func (s State) Conflicting() bool { return s.standing == conflicting }

// String words the state as whoami tells it of a Batch: open, or in conflict with the Default Branch in its files.
func (s State) String() string {
	switch s.standing {
	case open:
		return "open"
	case conflicting:
		return "in conflict with the Default Branch in " + prose.List(s.Files)
	}
	return "no Batch"
}

// ConflictNote is what the Writer whose Batch conflicts is told of it, naming the files, as the page's yellow dot
// tells it; empty unless the Batch conflicts.
func (s State) ConflictNote() string {
	if !s.Conflicting() {
		return ""
	}
	return "Your Batch conflicts with the Default Branch in " + prose.List(s.Files) + "; you're reading it " +
		"without the latest Default Branch. A Maintainer resolves the conflict when merging."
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
		return State{standing: conflicting, Files: files, Base: Treeish(base), Head: Treeish(head)}, nil
	}
	tree, err := run(r.root, nil, "rev-parse", onto+"^{tree}")
	if err != nil {
		return State{}, err
	}
	if tree == merged {
		return State{}, nil
	}
	return State{standing: open, Base: Treeish(tree), Head: Treeish(merged)}, nil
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
