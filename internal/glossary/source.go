package glossary

import (
	"bufio"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// source is the file tree a Domain Model is read from. Paths are slash-separated and relative to its root.
type source interface {
	// read is the file's content; an error wrapping fs.ErrNotExist when it has none.
	read(rel string) ([]byte, error)
	// markdown lists the *.md files directly in dir, sorted; none when dir is missing.
	markdown(dir string) []string
	// String names the tree in errors.
	String() string
}

// readLines is the file's lines.
func readLines(src source, rel string) ([]string, error) {
	data, err := src.read(rel)
	if err != nil {
		return nil, err
	}
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out, sc.Err()
}

// dirSource is a directory on disk.
type dirSource string

func (d dirSource) read(rel string) ([]byte, error) {
	return os.ReadFile(filepath.Join(string(d), filepath.FromSlash(rel)))
}

func (d dirSource) markdown(dir string) []string {
	paths, _ := filepath.Glob(filepath.Join(string(d), filepath.FromSlash(dir), "*.md"))
	sort.Strings(paths)
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		rel, _ := filepath.Rel(string(d), p)
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

func (d dirSource) String() string { return string(d) }

// gitTree is a tree in a git repository, read without a checkout. It lists the tree once and reads each file it is
// asked for from git.
type gitTree struct {
	repo, rev string
	blobs     map[string]string // path -> blob id
}

func newGitTree(repo, rev string) (*gitTree, error) {
	out, err := git(repo, "ls-tree", "-r", "-z", "--full-tree", rev+"^{tree}")
	if err != nil {
		return nil, err
	}
	t := &gitTree{repo: repo, rev: rev, blobs: map[string]string{}}
	for listed := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		// <mode> SP <type> SP <id> TAB <path>
		meta, rel, ok := strings.Cut(listed, "\t")
		if f := strings.Fields(meta); ok && len(f) == 3 && f[1] == "blob" {
			t.blobs[rel] = f[2]
		}
	}
	return t, nil
}

func (t *gitTree) read(rel string) ([]byte, error) {
	id, ok := t.blobs[rel]
	if !ok {
		return nil, &fs.PathError{Op: "read", Path: rel, Err: fs.ErrNotExist}
	}
	return git(t.repo, "cat-file", "blob", id)
}

func (t *gitTree) markdown(dir string) []string {
	var out []string
	for rel := range t.blobs {
		if path.Dir(rel) == dir && path.Ext(rel) == ".md" {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out
}

func (t *gitTree) String() string { return t.rev + " in " + t.repo }

// git runs git in repo and returns its output.
func git(repo string, args ...string) ([]byte, error) {
	var stderr bytes.Buffer
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
