// Package batch is the Batch repository: the clone of origin the Server owns, and the views it serves by key, one on
// the Default Branch and one on each Person's Batch, where that Person's Changes land. It shells out to the host's
// git, treats the clone as a cache of origin, and gives each view its own git worktree and lock, which serialises
// Changes and that reads share; see docs/server.md and docs/adr/0010-each-persons-changes-land-on-their-own-batch.md.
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
	"strings"
	"sync"
	"unicode"

	"github.com/stefaneg/ubiq/internal/prose"
)

// prefix names every Batch: ubiq/<email>.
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

	shared      sync.Mutex // one git operation at a time that writes the clone's shared refs or worktree list
	mu          sync.Mutex // guards views and defaultName
	views       map[Key]*View
	defaultName string // the Default Branch's name, as askDefaultBranch last learned it from origin
}

// Key names a view: DefaultBranch, or a Person's Batch, a branch the view keeps checked out with the Default Branch
// merged in.
type Key string

// DefaultBranch is the key of the view on the Default Branch alone, the clone's own working tree. No Change lands
// there.
const DefaultBranch Key = ""

// KeyFor is the key of the Batch of the Person whose email is email, ubiq/<email>: the email lowercased and otherwise
// as it is, so that two emails never share a Batch. The error says why the Person has no Batch, as the end of a
// sentence about them: their identity carries no email, the email holds a character other than a letter, a digit, or
// one of . @ + _ and -, or git refuses the name it makes as a branch name.
func KeyFor(email string) (Key, error) {
	if email == "" {
		return DefaultBranch, errors.New("identity carries no email")
	}
	for _, r := range email {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(".@+_-", r) {
			return DefaultBranch, fmt.Errorf("email %s holds a character other than a letter, a digit, or one of "+
				". @ + _ and -", email)
		}
	}
	k := Key(prefix + strings.ToLower(email))
	if err := exec.Command("git", "check-ref-format", "refs/heads/"+string(k)).Run(); err != nil {
		return DefaultBranch, fmt.Errorf("email %s makes %s, which git refuses as a branch name", email, string(k))
	}
	return k, nil
}

// String names the view k keys in a sentence: the Default Branch, or the Batch and its branch.
func (k Key) String() string {
	if k == DefaultBranch {
		return "the Default Branch"
	}
	return "the Batch " + string(k)
}

// View is one git worktree of the clone, kept on what its key names, with its own lock: a Change or Refresh holds
// its view alone, and reads of other views go on. A fetch or push holds the clone's shared refs too, and a Change or
// Refresh fetches before it takes the view's lock, so that reads of the view do not wait on another view's push.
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
	Batch  Key
	Commit string
}

// Open clones origin into root when root holds no repository and reuses the clone otherwise, refusing a clone of
// another origin, then prepares the view on the Default Branch so that reads see it. A view that cannot be prepared is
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
	r.views = map[Key]*View{DefaultBranch: {repo: r, key: DefaultBranch, root: root}}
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
// directory, or reused from an earlier start. The view on DefaultBranch is the clone's own working tree.
func (r *Repository) View(key Key) (*View, error) {
	r.mu.Lock()
	if v, ok := r.views[key]; ok {
		r.mu.Unlock()
		return v, nil
	}
	v := &View{repo: r, key: key, root: filepath.Join(r.root, ".git", "views", url.PathEscape(string(key)))}
	// Nobody reads a view before it is made, so it is locked while it waits for the clone's shared refs.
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
	err := r.fetch()
	if err == nil {
		err = v.prepare()
	}
	v.note(err)
	return v, nil
}

// OnOrigin tells whether origin has the branch key names, as the clone last fetched or pushed it. Origin always has
// the Default Branch.
func (r *Repository) OnOrigin(key Key) bool {
	if key == DefaultBranch {
		return true
	}
	_, err := run(r.root, nil, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+string(key))
	return err == nil
}

// addWorktree makes dir a git worktree of the clone, unless it is one already.
func (r *Repository) addWorktree(dir string) error {
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return nil
	}
	r.shared.Lock()
	defer r.shared.Unlock()
	if _, err := run(r.root, nil, "worktree", "prune"); err != nil {
		return err
	}
	_, err := run(r.root, nil, "worktree", "add", "--quiet", "--detach", dir)
	return err
}

// Refresh fetches origin once and brings every open view up to date with no Change, so that reads see what has
// reached origin since: the view on the Default Branch, and each Person's Batch with the Default Branch merged in, or
// the Default Branch alone once origin no longer has the Batch. A view that cannot be brought up to date is logged,
// once until the reason changes, and serves as it stands.
func (r *Repository) Refresh() {
	err := r.fetch()
	name := ""
	if err == nil {
		name, err = r.askDefaultBranch()
	}
	r.mu.Lock()
	views := make([]*View, 0, len(r.views))
	for _, v := range r.views {
		views = append(views, v)
	}
	r.mu.Unlock()
	for _, v := range views {
		v.holding(func() error {
			if err != nil {
				return err
			}
			return v.prepareOn(name)
		})
	}
}

// holding runs prepare holding the view alone, and notes why the view could not be prepared.
func (v *View) holding(prepare func() error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.note(prepare())
}

// fetch fetches origin into the clone, holding its shared refs.
func (r *Repository) fetch() error {
	r.shared.Lock()
	defer r.shared.Unlock()
	_, err := run(r.root, nil, "fetch", "--quiet", "--prune", "origin")
	return err
}

// Root is the clone's directory, in which State's trees can be read.
func (r *Repository) Root() string { return r.root }

// Root is the directory the view's files are checked out in.
func (v *View) Root() string { return v.root }

// Reading holds off every Change and Refresh of the view until release is called, so that a read of the view sees
// it whole: never a merge in conflict, a file a Change has written but not committed or pushed, or a checkout half
// switched. Changes to other views go on.
func (v *View) Reading() (release func()) {
	v.mu.RLock()
	return v.mu.RUnlock
}

// TookIn is the commit of the Default Branch the view last took in, as the clone last fetched it: the Default Branch
// itself once merged in, or, while the Batch conflicts with it, where the Batch last merged it. A Batch's diff is
// read from there, so it holds only the Batch's own Changes.
func (v *View) TookIn() (Treeish, error) {
	name, err := v.repo.defaultBranch()
	if err != nil {
		return "", err
	}
	base, err := v.git(nil, "merge-base", "HEAD", "origin/"+name)
	return Treeish(base), err
}

// note logs why the view could not be prepared, unless it logged the same reason last time.
func (v *View) note(err error) {
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	if reason != "" && reason != v.failing {
		fmt.Fprintf(v.repo.log, "prepare %s: %s\n", v.key, reason)
	}
	v.failing = reason
}

// Change lands one Change in the Batch the view is on: it fetches origin and checks the Batch out with the Default
// Branch merged in, or alone when that merge conflicts, runs apply on the view, and commits what apply changed,
// authored by author and committed by the Server, then pushes. When origin refuses the push because the Batch moved,
// it fetches and runs apply once more on the Batch as it now is; when origin refuses that push too, the Change is
// refused and git's reason logged. When apply fails or the push is refused, nothing lands and the view is left as the
// Batch on origin, so reads never show a Change origin does not have. The view on DefaultBranch refuses every Change.
func (v *View) Change(author Identity, apply func() (Commit, error)) (Landed, error) {
	if v.key == DefaultBranch {
		return Landed{}, errors.New("A Change lands only on a Person's Batch, never on the Default Branch.")
	}
	landed, err := v.land(author, apply)
	var rejected *rejectedPush
	if errors.As(err, &rejected) {
		landed, err = v.land(author, apply)
	}
	if errors.As(err, &rejected) {
		fmt.Fprintf(v.repo.log, "push a Change to %s: %s\n", v.key, rejected)
		return Landed{}, fmt.Errorf("Origin refused the push to %s twice, so the Change did not land.", v.key)
	}
	return landed, err
}

// rejectedPush is origin refusing a Change's push to the view's Batch.
type rejectedPush struct{ err error }

func (e *rejectedPush) Error() string { return e.err.Error() }

// land fetches origin, then brings the view up to date, runs apply and commits and pushes what it changed, holding
// the view.
func (v *View) land(author Identity, apply func() (Commit, error)) (Landed, error) {
	err := v.repo.fetch()
	v.mu.Lock()
	defer v.mu.Unlock()
	if err == nil {
		err = v.prepare()
	}
	v.note(err)
	var conflicting *conflict
	if err != nil && !errors.As(err, &conflicting) {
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
	if err := v.push(); err != nil {
		_, _ = v.git(nil, "reset", "--quiet", "--hard", "HEAD^")
		return Landed{}, &rejectedPush{err: err}
	}
	return Landed{Batch: v.key, Commit: commit}, nil
}

// push pushes the view's Batch to origin, holding the clone's shared refs.
func (v *View) push() error {
	v.repo.shared.Lock()
	defer v.repo.shared.Unlock()
	_, err := v.git(nil, "push", "--quiet", "origin", "HEAD:refs/heads/"+string(v.key))
	return err
}

// prepare checks out what the view's key names, as the clone last fetched it: for DefaultBranch, the Default Branch
// as origin has it; for a Person's Batch, that Batch with the Default Branch merged in, or, when the merge conflicts,
// the Batch alone as origin has it and a *conflict saying so.
func (v *View) prepare() error {
	name, err := v.repo.askDefaultBranch()
	if err != nil {
		return err
	}
	return v.prepareOn(name)
}

// prepareOn is prepare, given the Default Branch's name.
func (v *View) prepareOn(defaultName string) error {
	if v.key == DefaultBranch {
		return v.checkout(defaultName, "origin/"+defaultName)
	}
	if err := v.checkoutBatch(defaultName); err != nil {
		return err
	}
	return v.mergeDefault(defaultName)
}

// checkoutBatch checks out the view's Batch as origin has it, or from the Default Branch, named defaultName, when
// origin has none.
func (v *View) checkoutBatch(defaultName string) error {
	start := "origin/" + string(v.key)
	if _, err := v.git(nil, "rev-parse", "--verify", "--quiet", "refs/remotes/"+start); err != nil {
		start = "origin/" + defaultName
	}
	return v.checkout(string(v.key), start)
}

// conflict is a Batch the Default Branch does not merge into cleanly. The view is then the Batch alone, as origin
// has it, and a Change still lands on it; see docs/adr/0011-a-batch-in-conflict-still-takes-changes.md.
type conflict struct {
	batch       Key
	defaultName string
	files       []string
}

func (c *conflict) Error() string {
	return fmt.Sprintf("The Batch %s conflicts with the Default Branch %s in %s, so Changes land on it without %s "+
		"merged in until a Maintainer merges %s into %s and pushes.", string(c.batch), c.defaultName,
		prose.List(c.files), c.defaultName, c.defaultName, string(c.batch))
}

// mergeDefault merges the Default Branch, named defaultName, into the view's Batch. A merge in conflict is aborted,
// leaving the Batch as it was, and answers a *conflict naming the conflicting files.
func (v *View) mergeDefault(defaultName string) error {
	_, err := v.git(v.repo.committer.env("COMMITTER", "AUTHOR"), "merge", "--quiet", "--no-edit",
		"origin/"+defaultName)
	if err == nil {
		return nil
	}
	files, _ := v.git(nil, "diff", "--name-only", "--diff-filter=U")
	_, _ = v.git(nil, "merge", "--abort")
	if files == "" {
		return fmt.Errorf("merge the Default Branch %s into %s: %w", defaultName, v.key, err)
	}
	return &conflict{batch: v.key, defaultName: defaultName, files: strings.Fields(files)}
}

// defaultBranch is the Default Branch's name as askDefaultBranch last learned it, without asking origin again, or
// asked of origin when it has not yet. Reads use it; preparing a view asks origin each time.
func (r *Repository) defaultBranch() (string, error) {
	r.mu.Lock()
	name := r.defaultName
	r.mu.Unlock()
	if name != "" {
		return name, nil
	}
	return r.askDefaultBranch()
}

// askDefaultBranch is the Default Branch's name, the branch origin's HEAD points at, asked of origin since a fetch
// does not refresh it, and remembered for defaultBranch.
func (r *Repository) askDefaultBranch() (string, error) {
	out, err := run(r.root, nil, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			name, _, _ := strings.Cut(ref, "\t")
			r.mu.Lock()
			r.defaultName = name
			r.mu.Unlock()
			return name, nil
		}
	}
	return "", errors.New("origin's HEAD names no branch")
}

// checkout puts the view on branch, reset to start, with nothing else in its working tree.
func (v *View) checkout(branch, start string) error {
	if _, err := v.git(nil, "checkout", "--quiet", "--force", "-B", branch, start); err != nil {
		return err
	}
	_, err := v.git(nil, "clean", "--quiet", "--force", "-d")
	return err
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
	out, err := output(dir, env, args...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// output runs the host's git in dir, as run does, and returns all it printed, even when it fails, which a *gitError
// tells.
func output(dir string, env []string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "GIT_TERMINAL_PROMPT=0"), env...)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return out.String(), &gitError{args: args, stderr: stderr.String(), err: err}
	}
	return out.String(), nil
}

// gitError is git failing: the command, what it said on stderr, and why it failed, an *exec.ExitError when it ran.
type gitError struct {
	args   []string
	stderr string
	err    error
}

func (e *gitError) Error() string {
	return fmt.Sprintf("git %s: %s", strings.Join(e.args, " "), strings.TrimSpace(e.stderr+" "+e.err.Error()))
}

func (e *gitError) Unwrap() error { return e.err }
