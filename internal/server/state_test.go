package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/glossarytest"
)

// whoamiAda is what whoami answers Ada before any Batch line.
const whoamiAda = "name: Ada Lovelace\nemail: ada@example.com\nrole: Writer\n"

func TestWhoamiReportsABatchWithAnUnmergedChangeAsOpen(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")

	text, isErr := call(t, cs, "whoami", nil)
	assert.False(t, isErr)
	assert.Equal(t, whoamiAda+"batch: "+adas+", open, changing 1 Term and 0 ADRs\n", text)
}

func TestWhoamiGivesAWriterWithNoBatchNoBatchLine(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	text, _ := call(t, connect(t, url), "whoami", nil)
	assert.Equal(t, whoamiAda, text)
}

func TestWhoamiForAReaderIsUnchanged(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), everyone)
	define(t, connectVia(t, url, onBehalfOf("ada")), "Digest", "A content hash.")
	text, _ := call(t, connectVia(t, url, onBehalfOf("bob")), "whoami", nil)
	assert.Equal(t, "name: Bob Reader\nemail: bob@example.com\nrole: Reader\n", text)
}

func TestASquashMergedBatchStillOnOriginIsNoBatchAfterARefresh(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")
	mergeStyles["squash"](t, origin, adas)

	repo.Refresh()

	assert.Contains(t, glossarytest.Git(t, "", "--git-dir", origin, "branch"), adas, "the branch is still on origin")
	text, _ := call(t, cs, "whoami", nil)
	assert.Equal(t, whoamiAda, text)
}

func TestABatchWhoseChangesAreAllRevertedIsNoBatch(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")
	define(t, cs, "Registry", "A server.")
	dir := maintainer(t, origin)
	glossarytest.Git(t, dir, "checkout", "--quiet", "-b", adas, "origin/"+adas)
	glossarytest.Git(t, dir, "revert", "--no-edit", "HEAD", "HEAD^")
	glossarytest.Git(t, dir, "push", "--quiet", "origin", adas)

	repo.Refresh()

	text, _ := call(t, cs, "whoami", nil)
	assert.Equal(t, whoamiAda, text)
}

func TestWhoamiAndThePageReadTheBatchsStateOncePerRequest(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")
	// git traces every command it runs, the Server's included, to traced.
	traced := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", traced)
	merges := func(request func()) int {
		t.Helper()
		require.NoError(t, os.WriteFile(traced, nil, 0o644))
		request()
		text, err := os.ReadFile(traced)
		require.NoError(t, err)
		return strings.Count(string(text), "git merge-tree ")
	}

	assert.Equal(t, 1, merges(func() { call(t, cs, "whoami", nil) }), "whoami")
	assert.Equal(t, 1, merges(func() { pageAs(t, url, "") }), "the page")
}

// noticed is text as it ends while the Batch conflicts.
func noticed(text string) string { return text + "\n\n" + conflictNotice + "\n" }

func TestWhoamiReportsAConflictingBatchNamingTheFilesThatConflict(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	cs := connect(t, url)
	conflict(t, cs, origin)

	repo.Refresh()

	text, isErr := call(t, cs, "whoami", nil)
	assert.False(t, isErr)
	assert.Equal(t, noticed(whoamiAda+"batch: "+adas+", in conflict with the Default Branch in GLOSSARY.md"), text)
}

// everyTool calls each MCP tool once, the writes with an empty name so that none lands, and answers each result.
func everyTool(t *testing.T, cs *mcp.ClientSession) map[string]string {
	t.Helper()
	calls := map[string]map[string]any{
		"lookup":      {"words": []string{"Tag"}},
		"check":       {"text": "pin the Tag"},
		"health":      nil,
		"whoami":      nil,
		"batch":       nil,
		"define_term": {"context": "Common", "name": " ", "definition": "A hash."},
		"revise_term": {"context": "Common", "name": " ", "definition": "A hash."},
		"remove_term": {"context": "Common", "name": " "},
		"record_adr":  {"title": " ", "text": "We pin."},
	}
	tools, err := cs.ListTools(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, tools.Tools, len(calls), "every tool is called")
	results := map[string]string{}
	for tool, args := range calls {
		results[tool], _ = call(t, cs, tool, args)
	}
	return results
}

func TestEveryToolsResultEndsWithTheConflictNoticeWhileTheBatchConflictsAndNoOneElses(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, everyone)
	conflict(t, connectVia(t, url, onBehalfOf("ada")), origin)
	define(t, connectVia(t, url, onBehalfOf("grace")), "Registry", "A server.")
	repo.Refresh()

	for tool, text := range everyTool(t, connectVia(t, url, onBehalfOf("ada"))) {
		assert.True(t, strings.HasSuffix(text, "\n\n"+conflictNotice+"\n"), "%s: %q", tool, text)
		assert.Equal(t, 1, strings.Count(text, conflictNotice), tool)
	}
	for _, other := range []onBehalfOf{"grace", "bob", ""} {
		for tool, text := range everyTool(t, connectVia(t, url, other)) {
			assert.NotContains(t, text, conflictNotice, "%s %s", other, tool)
		}
	}
}
