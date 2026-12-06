// Package batch is the Batch repository: the clone of origin the Server owns, and the views it serves by key, among
// them the one on the open Batch every Change lands in. It shells out to the host's git, treats the clone as a cache
// of origin, and gives each view its own git worktree and lock, which serialises Changes and that reads share; see
// docs/server.md and docs/adr/0005-changes-land-in-a-numbered-batch-branch.md.
package batch

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/stefaneg/ubiq/internal/prose"
)

// prefix names every Batch: ubiq/<n>.
const prefix = "ubiq/"

// Identity is a git identity: a Person's, as a Change's author, or the Server's, as its committer.
type Identity struct {
	Name  string
	Email string
}

// Repository is the clone at a root, kept as a cache of origin, and the views it serves by key.
type Repository struct {
	root      string
	committer Identity

	log io.Writer

	fetching sync.Mutex // one fetch at a time, since every view shares the clone's refs
	mu       sync.Mutex // guards views
	views    map[Key]*View
}

// Key names a view: OpenBatch, or a branch the view keeps checked out with the default branch merged in.
type Key string

// OpenBatch is the key of the view on the open Batch, the clone's own working tree.
const OpenBatch Key = ""

// View is one git worktree of the clone, kept on what its key names, with its own lock: a Change or Refresh holds
// its view alone, and reads of other views go on.
type View struct {
	repo *Repository
	key  Key
	root string

	mu      sync.RWMutex // one Change or Refresh at a time, and no read during one
	failing string       // why the view last could not be prepared, empty when it could
}

// Commit is what one Change commits: its subject and the files, relative to the root, it changed.
type Commit struct {
	Subject string
	Paths   []string
}

// Landed is where a Change landed: the Batch and the commit's full id.
type Landed struct {
	Batch  string
	Commit string
}

// Open clones origin into root when root holds no repository and reuses the clone otherwise, refusing a clone of
// another origin, then prepares the view on the open Batch so that reads see it. A view that cannot be prepared is
// logged to log and is not fatal: the clone serves as it stands. committer commits every Change.
func Open(root, origin string, committer Identity, log io.Writer) (*Repository, error) {
	if !strings.Contains(origin, "://") {
		abs, err := filepath.Abs(origin)
		if err != nil {
			return nil, err
		}
		origin = abs
	}
	r := &Repository{root: root, committer: committer, log: log}
	r.views = map[Key]*View{OpenBatch: {repo: r, key: OpenBatch, root: root}}
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		url, err := run(root, nil, "config", "--get", "remote.origin.url")
		if err != nil || url != origin {
			return nil, fmt.Errorf("%s is a clone of %q, not of %s; give an empty -root or the clone's own origin",
				root, url, origin)
		}
	} else {
		fmt.Fprintf(log, "cloning %s into %s\n", origin, root)
		if _, err := run("", nil, "clone", "--quiet", "--", origin, root); err != nil {
			return nil, err
		}
	}
	r.Refresh()
	return r, nil
}

// View is the view for key, created and prepared on first use as a git worktree of the clone under its .git
// directory, or reused from an earlier start. The view on OpenBatch is the clone's own working tree.
func (r *Repository) View(key Key) (*View, error) {
	r.mu.Lock()
	if v, ok := r.views[key]; ok {
		r.mu.Unlock()
		return v, nil
	}
	v := &View{repo: r, key: key, root: filepath.Join(r.root, ".git", "views", url.PathEscape(string(key)))}
	v.mu.Lock()
	defer v.mu.Unlock()
	r.views[key] = v
	r.mu.Unlock()
	if err := r.addWorktree(v.root); err != nil {
		r.mu.Lock()
		delete(r.views, key)
		r.mu.Unlock()
		return nil, err
	}
	_, err := v.prepare()
	v.note(err)
	return v, nil
}

// addWorktree makes dir a git worktree of the clone, unless it is one already.
func (r *Repository) addWorktree(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return nil
	}
	if _, err := run(r.root, nil, "worktree", "prune"); err != nil {
		return err
	}
	_, err := run(r.root, nil, "worktree", "add", "--quiet", "--detach", dir)
	return err
}

// Refresh prepares every view with no Change, so that reads see what has reached origin since, the default branch's
// commits included. A view that cannot be prepared is logged, once until the reason changes, and serves as it
// stands.
func (r *Repository) Refresh() {
	r.mu.Lock()
	views := make([]*View, 0, len(r.views))
	for _, v := range r.views {
		views = append(views, v)
	}
	r.mu.Unlock()
	for _, v := range views {
		v.Refresh()
	}
}

// fetch fetches origin into the clone from dir, one fetch at a time.
func (r *Repository) fetch(dir string) error {
	r.fetching.Lock()
	defer r.fetching.Unlock()
	_, err := run(dir, nil, "fetch", "--quiet", "--prune", "origin")
	return err
}

// Root is the directory the view's files are checked out in.
func (v *View) Root() string { return v.root }

// Refresh prepares the view with no Change; see Repository.Refresh.
func (v *View) Refresh() {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, err := v.prepare()
	v.note(err)
}

// Reading holds off every Change and Refresh of the view until release is called, so that a read of the view sees
// it whole: never a merge in conflict, a file a Change has written but not committed or pushed, or a checkout half
// switched. Changes to other views go on.
func (v *View) Reading() (release func()) {
	v.mu.RLock()
	return v.mu.RUnlock
}

// note logs why the view could not be prepared, unless it logged the same reason last time.
func (v *View) note(err error) {
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	if reason != "" && reason != v.failing {
		what := "the open Batch"
		if v.key != OpenBatch {
			what = "the Batch " + string(v.key)
		}
		fmt.Fprintf(v.repo.log, "prepare %s: %s\n", what, reason)
	}
	v.failing = reason
}

// Change lands one Change in the Batch the view is on: it fetches origin and checks the Batch out with the default
// branch merged in, runs apply on the view, and commits what apply changed, authored by author and committed by the
// Server, then pushes. When origin refuses the push because the Batch moved, it fetches and runs apply once more on
// the Batch as it now is; when origin refuses that push too, the Change is refused and git's reason logged. When
// apply fails or the push is refused, nothing lands and the view is left as the Batch on origin, so reads never show
// a Change origin does not have.
func (v *View) Change(author Identity, apply func() (Commit, error)) (Landed, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	landed, err := v.land(author, apply)
	var rejected *rejectedPush
	if errors.As(err, &rejected) {
		landed, err = v.land(author, apply)
	}
	if errors.As(err, &rejected) {
		fmt.Fprintf(v.repo.log, "push a Change to the Batch %s: %s\n", rejected.batch, rejected.err)
		return Landed{}, fmt.Errorf("Origin refused the push to the Batch %s twice, so the Change did not land.", rejected.batch)
	}
	return landed, err
}

// rejectedPush is origin refusing a Change's push to batch.
type rejectedPush struct {
	batch string
	err   error
}

func (e *rejectedPush) Error() string { return e.err.Error() }

// land prepares the view, runs apply and commits and pushes what it changed.
func (v *View) land(author Identity, apply func() (Commit, error)) (Landed, error) {
	batch, err := v.prepare()
	v.note(err)
	if err != nil {
		return Landed{}, err
	}
	c, err := apply()
	if err != nil {
		v.discard()
		return Landed{}, err
	}
	commit, err := v.commit(author, c)
	if err != nil {
		v.discard()
		return Landed{}, err
	}
	if _, err := v.git(nil, "push", "--quiet", "origin", "HEAD:refs/heads/"+batch); err != nil {
		_, _ = v.git(nil, "reset", "--quiet", "--hard", "HEAD^")
		return Landed{}, &rejectedPush{batch: batch, err: err}
	}
	return Landed{Batch: batch, Commit: commit}, nil
}

// prepare fetches origin and checks out what the view's key names, and returns the Batch's name: for a branch, that
// branch with the default branch merged in, created from the default branch when origin has none; for OpenBatch, the
// open Batch.
func (v *View) prepare() (string, error) {
	if err := v.repo.fetch(v.root); err != nil {
		return "", err
	}
	main, err := v.defaultBranch()
	if err != nil {
		return "", err
	}
	if v.key != OpenBatch {
		return v.follow(string(v.key), main)
	}
	return v.prepareOpen(main)
}

// prepareOpen checks out the open Batch, ubiq/<n> with the highest n on origin, or ubiq/1 from the default branch
// main when origin has none, with main merged in. A Batch that holds no Change and that main has moved past, as one
// a Maintainer opened by hand, is reset to main and reused instead; one with commits of its own but no Change keeps
// them and has main merged in. A Batch that holds a Change and then differs from main in nothing a Maintainer has
// merged, so ubiq/<n+1> opens from main. It returns the Batch's name.
func (v *View) prepareOpen(main string) (string, error) {
	refs, err := v.git(nil, "for-each-ref", "--format=%(refname:lstrip=3)", "refs/remotes/origin/"+prefix)
	if err != nil {
		return "", err
	}
	var numbers []int
	for _, ref := range strings.Fields(refs) {
		if i, err := strconv.Atoi(strings.TrimPrefix(ref, prefix)); err == nil && i > 0 {
			numbers = append(numbers, i)
		}
	}
	if len(numbers) == 0 {
		return v.checkout(prefix+"1", "origin/"+main)
	}
	n := slices.Max(numbers)
	open := prefix + strconv.Itoa(n)
	held, err := v.holdsChange(n, numbers)
	if err != nil {
		return "", err
	}
	if !held && v.ancestor("origin/"+open, "origin/"+main) {
		return v.checkout(open, "origin/"+main)
	}
	batch, err := v.follow(open, main)
	if err != nil || !held {
		return batch, err
	}
	same, err := v.sameTree("HEAD", "origin/"+main)
	if err != nil || !same {
		return batch, err
	}
	return v.checkout(prefix+strconv.Itoa(n+1), "origin/"+main)
}

// follow checks out batch as origin has it, or from the default branch main when origin has none, and merges main
// in. A merge in conflict is aborted and refuses, naming the conflicting files. It returns batch.
func (v *View) follow(batch, main string) (string, error) {
	start := "origin/" + batch
	if _, err := v.git(nil, "rev-parse", "--verify", "--quiet", "refs/remotes/"+start); err != nil {
		start = "origin/" + main
	}
	if _, err := v.checkout(batch, start); err != nil {
		return "", err
	}
	if _, err := v.git(v.repo.committer.env("COMMITTER", "AUTHOR"), "merge", "--quiet", "--no-edit", "origin/"+main); err != nil {
		files, _ := v.git(nil, "diff", "--name-only", "--diff-filter=U")
		_, _ = v.git(nil, "merge", "--abort")
		if files == "" {
			return "", fmt.Errorf("merge the default branch %s into the Batch %s: %w", main, batch, err)
		}
		return "", fmt.Errorf("The Batch %s conflicts with the default branch %s in %s, so Changes are refused until "+
			"a Maintainer merges %s into %s and pushes.", batch, main, prose.List(strings.Fields(files)), main, batch)
	}
	return batch, nil
}

// ancestor tells whether commit a is b or one of b's ancestors.
func (v *View) ancestor(a, b string) bool {
	_, err := v.git(nil, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// sameTree tells whether two commits hold the same files.
func (v *View) sameTree(a, b string) (bool, error) {
	trees, err := v.git(nil, "rev-parse", a+"^{tree}", b+"^{tree}")
	if err != nil {
		return false, err
	}
	ids := strings.Fields(trees)
	return len(ids) == 2 && ids[0] == ids[1], nil
}

// holdsChange tells whether the Batch ubiq/<n> on origin has a commit the Server committed that is its own: one no
// earlier Batch among numbers reaches, as a Batch opened by hand from the default branch after a merge would.
func (v *View) holdsChange(n int, numbers []int) (bool, error) {
	args := []string{"rev-list", "-n1", "--fixed-strings", "--committer=<" + v.repo.committer.Email + ">",
		"origin/" + prefix + strconv.Itoa(n), "--not"}
	for _, i := range numbers {
		if i < n {
			args = append(args, "origin/"+prefix+strconv.Itoa(i))
		}
	}
	out, err := v.git(nil, args...)
	return out != "", err
}

// defaultBranch is the branch origin's HEAD points at, asked of origin since a fetch does not refresh it.
func (v *View) defaultBranch() (string, error) {
	out, err := v.git(nil, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			name, _, _ := strings.Cut(ref, "\t")
			return name, nil
		}
	}
	return "", errors.New("origin's HEAD names no branch")
}

// checkout puts the view on branch, reset to start, with nothing else in its working tree.
func (v *View) checkout(branch, start string) (string, error) {
	if _, err := v.git(nil, "checkout", "--quiet", "--force", "-B", branch, start); err != nil {
		return "", err
	}
	if _, err := v.git(nil, "clean", "--quiet", "--force", "-d"); err != nil {
		return "", err
	}
	return branch, nil
}

// commit commits the paths of c as one commit by author and returns its full id.
func (v *View) commit(author Identity, c Commit) (string, error) {
	if _, err := v.git(nil, append([]string{"add", "--all", "--"}, c.Paths...)...); err != nil {
		return "", err
	}
	env := append(author.env("AUTHOR"), v.repo.committer.env("COMMITTER")...)
	if _, err := v.git(env, "commit", "--quiet", "--no-verify", "-m", c.Subject); err != nil {
		return "", err
	}
	return v.git(nil, "rev-parse", "HEAD")
}

// discard drops whatever the view's working tree holds beyond the commit checked out.
func (v *View) discard() {
	_, _ = v.git(nil, "reset", "--quiet", "--hard")
	_, _ = v.git(nil, "clean", "--quiet", "--force", "-d")
}

// env is the git environment variables that make id the given roles, AUTHOR or COMMITTER.
func (id Identity) env(roles ...string) []string {
	var env []string
	for _, role := range roles {
		env = append(env, "GIT_"+role+"_NAME="+id.Name, "GIT_"+role+"_EMAIL="+id.Email)
	}
	return env
}

// git runs git in the view's worktree with env added to the process's environment.
func (v *View) git(env []string, args ...string) (string, error) {
	return run(v.root, env, args...)
}

// run runs the host's git in dir and returns its trimmed output. git never prompts: a missing credential is an
// error, not a hang.
func run(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()+" "+err.Error()))
	}
	return strings.TrimSpace(out.String()), nil
}
