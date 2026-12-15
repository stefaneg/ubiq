package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/batch"
	"github.com/stefaneg/ubiq/internal/glossarytest"
	"github.com/stefaneg/ubiq/internal/person"
)

// people resolves each request to the Person its X-Person header names, as the proxy's assertion would, and a request
// that names none to a Person with nothing known, no Role included.
type people map[string]person.Person

func (ps people) Resolve(h http.Header) (person.Person, error) { return ps[h.Get("X-Person")], nil }

// everyone is Ada and Grace, Writers, and Bob, a Reader.
var everyone = people{"ada": ada.p, "grace": grace, "bob": bob.p}

// grace is a second Writer, with her own Batch.
var grace = person.Person{Name: "Grace Hopper", Email: "Grace.Hopper@example.com", Role: person.Writer}

const graces = "ubiq/grace.hopper@example.com"

// onBehalfOf sends every request on behalf of the Person named, or of no Person when it is empty, through a proxy's
// Host.
type onBehalfOf string

func (name onBehalfOf) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if name != "" {
		r.Header.Set("X-Person", string(name))
	}
	return hostRewriter{"mcp.glossary.example.com"}.RoundTrip(r)
}

// lookedUp is what lookup answers cs for word.
func lookedUp(t *testing.T, cs *mcp.ClientSession, word string) string {
	t.Helper()
	text, isErr := call(t, cs, "lookup", map[string]any{"words": []string{word}})
	require.False(t, isErr, text)
	return text
}

// maintainer clones origin for a Maintainer to work in by hand and returns the clone, on the default branch.
func maintainer(t *testing.T, origin string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "maintainer")
	glossarytest.Git(t, "", "clone", "--quiet", origin, dir)
	glossarytest.Git(t, dir, "config", "user.name", "Maintainer")
	glossarytest.Git(t, dir, "config", "user.email", "maintainer@example.com")
	return dir
}

// commitFiles commits files in the Maintainer's clone dir on the branch checked out there and pushes it.
func commitFiles(t *testing.T, dir, subject string, files map[string]string) {
	t.Helper()
	glossarytest.WriteTree(t, dir, files)
	glossarytest.Git(t, dir, "add", "--all")
	glossarytest.Git(t, dir, "commit", "--quiet", "-m", subject)
	glossarytest.Git(t, dir, "push", "--quiet", "origin", "HEAD")
}

// develop is a developer's commit on the default branch, pushed, touching no glossary.
func develop(t *testing.T, origin string) {
	t.Helper()
	dir := maintainer(t, origin)
	notes := "notes after " + glossarytest.Git(t, dir, "rev-parse", "HEAD") + "\n"
	commitFiles(t, dir, "Notes", map[string]string{"NOTES.md": notes})
}

// ancestor tells whether commit a is b or one of b's ancestors on origin.
func ancestor(origin, a, b string) bool {
	return exec.Command("git", "--git-dir", origin, "merge-base", "--is-ancestor", a, b).Run() == nil
}

func TestAWritersChangeShowsInTheirNextReadsAndNoOneElses(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, everyone)
	asAda := connectVia(t, url, onBehalfOf("ada"))
	define(t, asAda, "Digest", "A content hash.")

	assert.Contains(t, lookedUp(t, asAda, "Digest"), "A content hash.")
	text, _ := call(t, asAda, "check", map[string]any{"text": "pin the Digest"})
	assert.Contains(t, text, "Digest (Common)")
	text, _ = call(t, asAda, "health", nil)
	assert.Contains(t, text, ": orphan: Digest:")
	for _, other := range []onBehalfOf{"grace", "bob", ""} {
		cs := connectVia(t, url, other)
		assert.NotContains(t, lookedUp(t, cs, "Digest"), "A content hash.", other)
		text, _ := call(t, cs, "check", map[string]any{"text": "pin the Digest"})
		assert.NotContains(t, text, "Digest (Common)", other)
		text, _ = call(t, cs, "health", nil)
		assert.NotContains(t, text, ": orphan: Digest:", other)
	}
}

func TestTwoWritersChangesLandOnTheirOwnBatchesAndNeitherSeesTheOthers(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	main := onOrigin(t, origin, "%H", "main")
	url, _, _ := serveOrigin(t, origin, everyone)
	asAda, asGrace := connectVia(t, url, onBehalfOf("ada")), connectVia(t, url, onBehalfOf("grace"))
	define(t, asAda, "Digest", "A content hash.")
	assert.Contains(t, define(t, asGrace, "Registry", "A server."), "on the Batch "+graces+".")

	assert.Equal(t, main, onOrigin(t, origin, "%P", graces), "Grace's Batch starts from the default branch")
	assert.Equal(t, "Grace Hopper|Grace.Hopper@example.com|ubiq-bot|bot@example.com|Define Term Registry",
		onOrigin(t, origin, "%an|%ae|%cn|%ce|%s", graces))
	assert.Equal(t, "Define Term Digest", onOrigin(t, origin, "%s", adas))
	assert.NotContains(t, lookedUp(t, asAda, "Registry"), "A server.")
	assert.NotContains(t, lookedUp(t, asGrace, "Digest"), "A content hash.")
	assert.Contains(t, lookedUp(t, asGrace, "Registry"), "A server.")
}

func TestTwoWritersConcurrentChangesBothLand(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, everyone)
	var wg sync.WaitGroup
	for name, term := range map[onBehalfOf]string{"ada": "Digest", "grace": "Registry"} {
		cs := connectVia(t, url, name)
		wg.Go(func() {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "define_term",
				Arguments: map[string]any{"context": "Common", "name": term, "definition": "A thing."}})
			if assert.NoError(t, err) {
				assert.False(t, res.IsError, res.Content)
			}
		})
	}
	wg.Wait()
	assert.Equal(t, "Define Term Digest", onOrigin(t, origin, "%s", adas))
	assert.Equal(t, "Define Term Registry", onOrigin(t, origin, "%s", graces))
}

func TestManyWritersConcurrentChangesAllLandWhileOthersRead(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	writers := people{"bob": bob.p}
	for i := range 6 {
		name := fmt.Sprintf("w%d", i)
		writers[name] = person.Person{Name: name, Email: name + "@example.com", Role: person.Writer}
	}
	url, _, _ := serveOrigin(t, origin, writers)
	var wg sync.WaitGroup
	for name := range writers {
		cs := connectVia(t, url, onBehalfOf(name))
		wg.Go(func() {
			for i := range 3 {
				if name == "bob" {
					lookedUp(t, cs, "Tag")
					continue
				}
				res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "define_term",
					Arguments: map[string]any{"context": "Common", "name": fmt.Sprintf("Term%d", i), "definition": "A thing."}})
				if assert.NoError(t, err) {
					assert.False(t, res.IsError, "%s: %v", name, res.Content[0].(*mcp.TextContent).Text)
				}
			}
		})
	}
	wg.Wait()
	for name := range writers {
		if name != "bob" {
			assert.Equal(t, "Define Term Term2", onOrigin(t, origin, "%s", "ubiq/"+string(name)+"@example.com"))
		}
	}
}

func TestReadsOfAWritersBatchDoNotWaitOnAnotherWritersPush(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, root, _ := serveOrigin(t, origin, everyone)
	asAda, asGrace := connectVia(t, url, onBehalfOf("ada")), connectVia(t, url, onBehalfOf("grace"))
	define(t, asGrace, "Registry", "A server.")
	// The Server's pre-push hook holds a push to Ada's Batch until the test releases it.
	dir := t.TempDir()
	pushing, release := filepath.Join(dir, "pushing"), filepath.Join(dir, "release")
	glossarytest.WriteTree(t, root, map[string]string{".git/hooks/pre-push": "#!/bin/sh\n" +
		"grep -q 'ada@' || exit 0\n" +
		"touch '" + pushing + "'\n" +
		"while [ ! -e '" + release + "' ]; do sleep 0.02; done\n"})
	require.NoError(t, os.Chmod(filepath.Join(root, ".git/hooks/pre-push"), 0o755))

	defined := make(chan string, 2)
	go func() {
		text, _ := call(t, asAda, "define_term", map[string]any{"context": "Common", "name": "Digest", "definition": "A hash."})
		defined <- text
	}()
	require.Eventually(t, func() bool { _, err := os.Stat(pushing); return err == nil }, 10*time.Second, 10*time.Millisecond)
	go func() {
		text, _ := call(t, asGrace, "define_term", map[string]any{"context": "Common", "name": "Mirror", "definition": "A copy."})
		defined <- text
	}()
	time.Sleep(300 * time.Millisecond) // Grace's Change is queued behind Ada's push by now

	looked := make(chan string, 1)
	go func() { looked <- lookedUp(t, asGrace, "Registry") }()
	select {
	case text := <-looked:
		assert.Contains(t, text, "A server.")
	case <-time.After(5 * time.Second):
		t.Error("a read of Grace's Batch waits on Ada's push")
	}
	glossarytest.WriteTree(t, dir, map[string]string{"release": ""})
	assert.Contains(t, <-defined+<-defined, "on the Batch "+adas+".")
}

func TestTheInstructionsNameTheBranchTheCallerReads(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), everyone)
	define(t, connectVia(t, url, onBehalfOf("ada")), "Digest", "A content hash.")
	assert.Contains(t, connectVia(t, url, onBehalfOf("ada")).InitializeResult().Instructions, "branch "+adas+" ")
	assert.Contains(t, connectVia(t, url, onBehalfOf("bob")).InitializeResult().Instructions, "branch main ")
	assert.Contains(t, connectVia(t, url, onBehalfOf("")).InitializeResult().Instructions, "branch main ")
}

const firstChange = " Your Batch, the branch " + adas + ", is made on your first Change, and this server reads it from then on."

func TestAWriterWithNoBatchReadsTheDefaultBranchUntilTheirFirstChange(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, ada)
	instructions := connect(t, url).InitializeResult().Instructions
	assert.Contains(t, instructions, "branch main ")
	assert.Contains(t, instructions, firstChange)

	define(t, connect(t, url), "Digest", "A content hash.")
	instructions = connect(t, url).InitializeResult().Instructions
	assert.Contains(t, instructions, "branch "+adas+" ")
	assert.NotContains(t, instructions, firstChange)
}

func TestAWriterWhoseBatchAMaintainerDeletedReadsTheDefaultBranchAfterARefresh(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	define(t, connect(t, url), "Digest", "A content hash.")
	glossarytest.Git(t, maintainer(t, origin), "push", "--quiet", "origin", "--delete", adas)

	repo.Refresh()

	cs := connect(t, url)
	assert.Contains(t, cs.InitializeResult().Instructions, "branch main ")
	assert.Contains(t, cs.InitializeResult().Instructions, firstChange)
	assert.NotContains(t, lookedUp(t, cs, "Digest"), "A content hash.")
}

// mergeStyles merge a Batch into the default branch on origin the ways a Maintainer may.
var mergeStyles = map[string]func(t *testing.T, origin, batch string){
	"fast-forward": func(t *testing.T, origin, batch string) {
		dir := maintainer(t, origin)
		glossarytest.Git(t, dir, "merge", "--quiet", "--ff-only", "origin/"+batch)
		glossarytest.Git(t, dir, "push", "--quiet", "origin", "main")
	},
	"merge commit": func(t *testing.T, origin, batch string) {
		develop(t, origin)
		dir := maintainer(t, origin)
		glossarytest.Git(t, dir, "merge", "--quiet", "--no-ff", "--no-edit", "origin/"+batch)
		glossarytest.Git(t, dir, "push", "--quiet", "origin", "main")
	},
	"squash": func(t *testing.T, origin, batch string) {
		develop(t, origin)
		dir := maintainer(t, origin)
		glossarytest.Git(t, dir, "merge", "--quiet", "--squash", "origin/"+batch)
		glossarytest.Git(t, dir, "commit", "--quiet", "-m", "Squash "+batch)
		glossarytest.Git(t, dir, "push", "--quiet", "origin", "main")
	},
	"rebase": func(t *testing.T, origin, batch string) {
		develop(t, origin)
		dir := maintainer(t, origin)
		glossarytest.Git(t, dir, "checkout", "--quiet", "-b", "rebased", "origin/"+batch)
		glossarytest.Git(t, dir, "rebase", "--quiet", "main")
		glossarytest.Git(t, dir, "push", "--quiet", "origin", "rebased:main")
	},
}

func TestAfterAMaintainerMergesTheBatchTheNextChangeFastForwardsOnTheSameBatch(t *testing.T) {
	for style, merge := range mergeStyles {
		t.Run(style, func(t *testing.T) {
			origin := glossarytest.Origin(t, glossarytest.Root(t))
			url, _, _ := serveOrigin(t, origin, ada)
			cs := connect(t, url)
			define(t, cs, "Digest", "A content hash.")
			merged := onOrigin(t, origin, "%H", adas)
			merge(t, origin, adas)

			assert.Contains(t, define(t, cs, "Registry", "A server that holds Repositories."), "on the Batch "+adas+".")
			assert.True(t, ancestor(origin, merged, adas), "the push fast-forwards the Batch")
			assert.True(t, ancestor(origin, "main", adas), "the default branch is merged in")
			assert.Equal(t, "Define Term Registry", onOrigin(t, origin, "%s", adas))
			diff := glossarytest.Git(t, "", "--git-dir", origin, "diff", "main..."+adas)
			assert.Contains(t, diff, "+**Registry**", "a new pull request shows what is new")
			assert.NotContains(t, diff, "+**Digest**", "and only that")
		})
	}
}

func TestABatchAMaintainerDeletedIsRecreatedFromTheDefaultBranchWithoutTheRejectedChanges(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")
	glossarytest.Git(t, maintainer(t, origin), "push", "--quiet", "origin", "--delete", adas)
	develop(t, origin)

	assert.Contains(t, define(t, cs, "Registry", "A server."), "on the Batch "+adas+".")
	assert.Equal(t, onOrigin(t, origin, "%H", "main"), onOrigin(t, origin, "%P", adas))
	assert.NotContains(t, lookedUp(t, cs, "Digest"), "A content hash.")
	assert.Contains(t, lookedUp(t, cs, "Registry"), "A server.")
}

// mirrored is text with the Term Mirror added after Unit of Work, where define_term puts a Term in Common.
func mirrored(text string) string {
	return strings.Replace(text, "_Avoid_: job\n", "_Avoid_: job\n\n**Mirror**:\nA copy.\n", 1)
}

// conflict lands Digest on the Batch of the Person cs is a session for and then has a developer add Mirror on the
// default branch at the same place, so that the Batch conflicts with the default branch.
func conflict(t *testing.T, cs *mcp.ClientSession, origin string) {
	t.Helper()
	define(t, cs, "Digest", "A content hash.")
	dir := maintainer(t, origin)
	text, err := os.ReadFile(filepath.Join(dir, "GLOSSARY.md"))
	require.NoError(t, err)
	commitFiles(t, dir, "Mirror", map[string]string{"GLOSSARY.md": mirrored(string(text))})
}

const conflicting = "The Batch " + adas + " conflicts with the Default Branch main in GLOSSARY.md, so Changes " +
	"land on it without main merged in until a Maintainer merges main into " + adas + " and pushes."

func TestAChangeWhileTheBatchConflictsLandsOnTheBatchAsOriginHasItAndAResolutionMergesTheDefaultBranchAgain(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, ada)
	cs := connect(t, url)
	conflict(t, cs, origin)
	before := onOrigin(t, origin, "%H", adas)

	assert.Contains(t, define(t, cs, "Registry", "A server."), "on the Batch "+adas+".")
	assert.Equal(t, before, onOrigin(t, origin, "%P", adas), "the Change lands on the Batch as origin has it")
	assert.Equal(t, "Define Term Registry", onOrigin(t, origin, "%s", adas))
	assert.False(t, ancestor(origin, "main", adas), "the default branch is not merged in")

	// While the conflict lasts, the View is the Batch alone, Lookups and refusals included.
	assert.Contains(t, lookedUp(t, cs, "Registry"), "A server.")
	assert.Contains(t, lookedUp(t, cs, "Digest"), "A content hash.")
	assert.NotContains(t, lookedUp(t, cs, "Mirror"), "A copy.")
	assert.NotContains(t, pageAs(t, url, ""), "<<<<<<<", "no merge is left half done")
	text, isErr := call(t, cs, "define_term", map[string]any{"context": "Common", "name": "Digest", "definition": "A hash."})
	assert.True(t, isErr)
	assert.Equal(t, noticed("The Term Digest already exists in Common."), text)
	assert.Contains(t, define(t, cs, "Mirror", "A reflection."), "on the Batch "+adas+".")
	assert.Contains(t, lookedUp(t, cs, "Mirror"), "A reflection.")

	// A Maintainer resolves the conflict on the Batch, keeping the default branch's Mirror.
	dir := maintainer(t, origin)
	glossarytest.Git(t, dir, "checkout", "--quiet", "-b", adas, "origin/"+adas)
	assert.Error(t, exec.Command("git", "-C", dir, "merge", "--quiet", "origin/main").Run())
	glossarytest.Git(t, dir, "checkout", "--quiet", "--theirs", "GLOSSARY.md")
	glossarytest.Git(t, dir, "commit", "--quiet", "--all", "--no-edit")
	glossarytest.Git(t, dir, "push", "--quiet", "origin", adas)
	develop(t, origin)

	assert.Contains(t, define(t, cs, "Tracker", "A follower."), "on the Batch "+adas+".")
	assert.True(t, ancestor(origin, "main", adas), "the default branch is merged in again")
	assert.Contains(t, lookedUp(t, cs, "Mirror"), "A copy.")
}

func TestEmptyInputIsRefusedForWhatItIsEvenWhileTheBatchConflicts(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, ada)
	cs := connect(t, url)
	conflict(t, cs, origin)
	cases := []struct {
		tool    string
		args    map[string]any
		refusal string
	}{
		{"define_term", map[string]any{"context": "Common", "name": " ", "definition": "A hash."}, "The Term's name is empty."},
		{"define_term", map[string]any{"context": "Common", "name": "Digest", "definition": " "}, "The definition of Digest is empty."},
		{"revise_term", map[string]any{"context": "Common", "name": "", "definition": "A hash."}, "The Term's name is empty."},
		{"revise_term", map[string]any{"context": "Common", "name": "Tag", "definition": ""}, "The definition of Tag is empty."},
		{"remove_term", map[string]any{"context": "Common", "name": " "}, "The Term's name is empty."},
		{"record_adr", map[string]any{"title": " ", "text": "We pin."}, "The ADR's title is empty."},
		{"record_adr", map[string]any{"title": "Pin digests", "text": " "}, "The text of the ADR Pin digests is empty."},
		{"record_adr", map[string]any{"title": "?!", "text": "We pin."}, "The title ?! has no letters or digits to name the file by."},
	}
	for _, c := range cases {
		text, isErr := call(t, cs, c.tool, c.args)
		assert.True(t, isErr, c.refusal)
		assert.Equal(t, c.refusal, text)
	}
}

func TestAConflictFoundWhenAServerFirstReadsTheBatchIsLoggedAndReadsKeepAnswering(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	first, _, _ := serveOrigin(t, origin, ada)
	conflict(t, connect(t, first), origin)

	url, _, log := serveOrigin(t, origin, ada)
	status, _ := get(t, url)
	assert.Equal(t, 200, status)
	assert.Contains(t, log.String(), conflicting+"\n")
	cs := connect(t, url)
	assert.Contains(t, lookedUp(t, cs, "Digest"), "A content hash.", "the clone serves the Batch as it stands")
	assert.Contains(t, define(t, cs, "Registry", "A server."), "on the Batch "+adas+".")
}

// serveRepository stands the Server up over a clone of origin, as serveOrigin does, and returns its URL, its Batch
// repository and what it logs.
func serveRepository(t *testing.T, origin string, r person.Resolver) (string, *batch.Repository, *logBuffer) {
	t.Helper()
	log := &logBuffer{}
	root := filepath.Join(t.TempDir(), "clone")
	repo, err := batch.Open(root, origin, bot, log)
	require.NoError(t, err)
	return serveWith(t, Options{Root: root, People: r, Writers: writers, Batches: repo}, log), repo, log
}

func TestARefreshShowsDevelopersCommitsOnTheDefaultBranchInEveryViewWithNoChange(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, everyone)
	asAda, asBob := connectVia(t, url, onBehalfOf("ada")), connectVia(t, url, onBehalfOf("bob"))
	define(t, asAda, "Digest", "A content hash.")
	dir := maintainer(t, origin)
	stacks, err := os.ReadFile(filepath.Join(dir, "internal/stacks/GLOSSARY.md"))
	require.NoError(t, err)
	commitFiles(t, dir, "Mirror", map[string]string{"internal/stacks/GLOSSARY.md": string(stacks) + "\n**Mirror**:\nA copy.\n"})

	repo.Refresh()

	assert.Contains(t, lookedUp(t, asBob, "Mirror"), "A copy.")
	assert.Contains(t, pageAs(t, url, "bob"), "A copy.")
	assert.Contains(t, lookedUp(t, asAda, "Mirror"), "A copy.", "Ada's Batch has the default branch merged in")
	assert.Contains(t, pageAs(t, url, "ada"), "A copy.")
	assert.Contains(t, lookedUp(t, asAda, "Digest"), "A content hash.", "the Batch still shows")
}

func TestAfterAMaintainerMergesTheBatchAWritersReadsShowTheMergedDefaultBranchAfterARefresh(t *testing.T) {
	for style, merge := range mergeStyles {
		t.Run(style, func(t *testing.T) {
			origin := glossarytest.Origin(t, glossarytest.Root(t))
			url, repo, _ := serveRepository(t, origin, ada)
			cs := connect(t, url)
			define(t, cs, "Digest", "A content hash.")
			merge(t, origin, adas)
			dir := maintainer(t, origin)
			stacks, err := os.ReadFile(filepath.Join(dir, "internal/stacks/GLOSSARY.md"))
			require.NoError(t, err)
			commitFiles(t, dir, "Mirror", map[string]string{"internal/stacks/GLOSSARY.md": string(stacks) + "\n**Mirror**:\nA copy.\n"})
			before := onOrigin(t, origin, "%H", adas)

			repo.Refresh()

			assert.Contains(t, lookedUp(t, cs, "Mirror"), "A copy.")
			assert.Contains(t, lookedUp(t, cs, "Digest"), "A content hash.")
			assert.Contains(t, pageAs(t, url, ""), "A copy.")
			assert.Equal(t, before, onOrigin(t, origin, "%H", adas), "a Refresh pushes nothing")
		})
	}
}

func TestOneRefreshAsksOriginTheSameHoweverManyViewsAreOpen(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	log := &logBuffer{}
	root := filepath.Join(t.TempDir(), "clone")
	repo, err := batch.Open(root, origin, bot, log)
	require.NoError(t, err)
	url := serveWith(t, Options{Root: root, People: everyone, Writers: writers, Batches: repo}, log)
	// The clone reaches origin through a git-upload-pack that counts each time it is asked.
	dir := t.TempDir()
	counted, asked := filepath.Join(dir, "upload-pack"), filepath.Join(dir, "asked")
	glossarytest.WriteTree(t, dir, map[string]string{"upload-pack": "#!/bin/sh\necho >> '" + asked + "'\nexec git-upload-pack \"$@\"\n"})
	require.NoError(t, os.Chmod(counted, 0o755))
	glossarytest.Git(t, root, "config", "remote.origin.uploadpack", counted)
	times := func() int {
		repo.Refresh()
		text, err := os.ReadFile(asked)
		require.NoError(t, err)
		require.NoError(t, os.Remove(asked))
		return strings.Count(string(text), "\n")
	}
	alone := times()
	require.Positive(t, alone)
	define(t, connectVia(t, url, onBehalfOf("ada")), "Digest", "A content hash.")
	define(t, connectVia(t, url, onBehalfOf("grace")), "Registry", "A server.")
	require.NoError(t, os.Remove(asked))

	assert.Equal(t, alone, times(), "a Refresh of three Views asks origin as often as a Refresh of one")
}

func TestAViewThatCannotBeBroughtUpToDateIsLoggedOnceUntilTheReasonChangesAndServesAsItStands(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, log := serveRepository(t, origin, ada)
	cs := connect(t, url)
	conflict(t, cs, origin)

	for range 2 {
		repo.Refresh()
	}

	assert.Equal(t, 1, strings.Count(log.String(), conflicting))
	assert.Contains(t, lookedUp(t, cs, "Digest"), "A content hash.", "the View serves the Batch as it stands")
	assert.NotContains(t, lookedUp(t, cs, "Mirror"), "A copy.")
	assert.NotContains(t, pageAs(t, url, ""), "<<<<<<<", "no merge is left half done")
}

func TestAWriterWithNoEmailIsRefusedAndReadsTheDefaultBranch(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	nemo := resolver{p: person.Person{Name: "Nemo", Role: person.Writer}}
	url, _, _ := serveOrigin(t, origin, nemo)
	cs := connect(t, url)

	text, isErr := call(t, cs, "define_term", map[string]any{"context": "Common", "name": "Digest", "definition": "A hash."})
	assert.True(t, isErr)
	assert.Equal(t, "Nemo's identity carries no email, so there is no Batch for their Changes to land on.", text)
	assert.NotContains(t, glossarytest.Git(t, "", "--git-dir", origin, "branch"), "ubiq/")
	assert.Contains(t, lookedUp(t, cs, "Tag"), "Tag (Common › Image References)")
	assert.Contains(t, cs.InitializeResult().Instructions, "branch main ")
}

func TestWritersWhoseEmailsDifferOnlyInPunctuationHaveTheirOwnBatches(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, people{
		"dot":    {Name: "Dot", Email: "A.B@x.com", Role: person.Writer},
		"hyphen": {Name: "Hyphen", Email: "a-b@x.com", Role: person.Writer},
	})
	dot, hyphen := connectVia(t, url, onBehalfOf("dot")), connectVia(t, url, onBehalfOf("hyphen"))

	assert.Contains(t, define(t, dot, "Digest", "A content hash."), "on the Batch ubiq/a.b@x.com.")
	assert.Contains(t, define(t, hyphen, "Registry", "A server."), "on the Batch ubiq/a-b@x.com.")
	assert.NotContains(t, lookedUp(t, dot, "Registry"), "A server.")
	assert.NotContains(t, lookedUp(t, hyphen, "Digest"), "A content hash.")
}

func TestAWriterWhoseEmailCannotNameABranchIsRefusedSayingWhy(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	for email, why := range map[string]string{
		"a b@x.com":  "Ann's email a b@x.com holds a character other than a letter, a digit, or one of . @ + _ and -",
		"a/b@x.com":  "Ann's email a/b@x.com holds a character other than a letter, a digit, or one of . @ + _ and -",
		"a..b@x.com": "Ann's email a..b@x.com makes ubiq/a..b@x.com, which git refuses as a branch name",
		"ann@x.lock": "Ann's email ann@x.lock makes ubiq/ann@x.lock, which git refuses as a branch name",
	} {
		url, _, _ := serveOrigin(t, origin, resolver{p: person.Person{Name: "Ann", Email: email, Role: person.Writer}})
		cs := connect(t, url)
		text, isErr := call(t, cs, "define_term", map[string]any{"context": "Common", "name": "Digest", "definition": "A hash."})
		assert.True(t, isErr, email)
		assert.Equal(t, why+", so there is no Batch for their Changes to land on.", text)
		assert.Contains(t, lookedUp(t, cs, "Tag"), "Tag (Common › Image References)", "Ann reads the default branch")
	}
	assert.NotContains(t, glossarytest.Git(t, "", "--git-dir", origin, "branch"), "ubiq/")
}

func TestARequestWhoseViewCannotOpenIsRefusedWithAReason(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	first, _, _ := serveOrigin(t, origin, ada)
	define(t, connect(t, first), "Digest", "A content hash.")
	url, root, log := serveOrigin(t, origin, ada)
	// Where the second Server's clone keeps its views is taken by a file, so no view of Ada's Batch can be made.
	glossarytest.WriteTree(t, root, map[string]string{".git/views": "in the way"})
	const reason = "The Server could not open the Batch " + adas + " to read, so it refuses the request; its log holds git's reason.\n"

	status, body := get(t, url)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, reason, body)
	req, err := http.NewRequest(http.MethodPost, url+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	status, body = do(t, req)
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, reason, body)
	assert.Contains(t, log.String(), "open the Batch "+adas+" for Ada Lovelace <ada@example.com> Writer: git worktree add")
}

// pageAs is the glossary page the Server at url serves the Person named, or a request with no Person when name is
// empty.
func pageAs(t *testing.T, url string, name onBehalfOf) string {
	t.Helper()
	return pageAt(t, url+"/", name)
}

// pageAt is the page at target, a URL with its path and query, as the Server serves it to the Person named.
func pageAt(t *testing.T, target string, name onBehalfOf) string {
	t.Helper()
	res, err := (&http.Client{Transport: name}).Get(target)
	require.NoError(t, err)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, res.StatusCode, string(body))
	return string(body)
}

func TestAWritersChangeShowsOnThePageTheyLoadAndNoOneElses(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, everyone)
	define(t, connectVia(t, url, onBehalfOf("ada")), "Digest", "A content hash.")

	assert.True(t, strings.Contains(pageAs(t, url, "ada"), "A content hash."), "Ada's page shows her Change")
	for _, other := range []onBehalfOf{"grace", "bob", ""} {
		page := pageAs(t, url, other)
		assert.True(t, strings.Contains(page, `"common/tag"`), "%q's page shows the default branch", other)
		assert.False(t, strings.Contains(page, "A content hash."), "%q's page shows Ada's Change", other)
	}
}

func TestThePageAndLookupShowOnePersonTheSameTerms(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, _, _ := serveOrigin(t, origin, everyone)
	define(t, connectVia(t, url, onBehalfOf("ada")), "Digest", "A content hash.")
	define(t, connectVia(t, url, onBehalfOf("grace")), "Registry", "A server.")
	definitions := map[string]string{"Digest": "A content hash.", "Registry": "A server."}
	sees := map[onBehalfOf][]string{"ada": {"Digest"}, "grace": {"Registry"}, "bob": nil, "": nil}

	for name, seen := range sees {
		page, cs := pageAs(t, url, name), connectVia(t, url, name)
		for term, definition := range definitions {
			want := slices.Contains(seen, term)
			assert.Equal(t, want, strings.Contains(page, definition), "%q's page shows %s", name, term)
			assert.Equal(t, want, strings.Contains(lookedUp(t, cs, term), definition), "%q's lookup shows %s", name, term)
		}
	}
}
