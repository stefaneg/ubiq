package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/glossarytest"
)

// toggle tells whether the page's toggle for Ada's Batch reads the Default Branch alone rather than her own View, and
// requires the page to show the toggle.
func toggle(t *testing.T, page string) bool {
	t.Helper()
	b := batchOn(t, page)
	require.NotNil(t, b, "the page shows the toggle")
	assert.Equal(t, adas, b.Name)
	return b.OnDefault
}

func TestAWriterWithABatchReadsTheDefaultBranchAloneOnThePageWithOnDefault(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	define(t, connect(t, url), "Digest", "A content hash.")

	page := pageAt(t, url+"/?on=default", "")
	assert.NotContains(t, modelOn(t, page), "A content hash.", "the page shows the Default Branch alone")
	assert.Contains(t, modelOn(t, page), `"common/tag"`, "the page shows the Default Branch")
	assert.True(t, toggle(t, page), "the toggle reads the Default Branch")

	page = pageAs(t, url, "")
	assert.Contains(t, modelOn(t, page), "A content hash.", "without the parameter the page shows her own View")
	assert.False(t, toggle(t, page), "the toggle reads her own View")
}

// connectTo opens an MCP session to endpoint, a URL with its path and query, on behalf of the Person named.
func connectTo(t *testing.T, endpoint string, name onBehalfOf) *mcp.ClientSession {
	t.Helper()
	transport := &mcp.StreamableClientTransport{Endpoint: endpoint, HTTPClient: &http.Client{Transport: name},
		DisableStandaloneSSE: true}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(), transport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestMCPReadsTheWritersOwnViewWhateverThePageChose(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	define(t, connect(t, url), "Digest", "A content hash.")
	pageAt(t, url+"/?on=default", "")

	cs := connectTo(t, url+"/mcp?on=default", "")
	assert.Contains(t, lookedUp(t, cs, "Digest"), "A content hash.")
	assert.Contains(t, cs.InitializeResult().Instructions, "branch "+adas+" ")
}

func TestAReaderAndAWriterWithNoBatchSeeNoToggleAndOnDefaultChangesNothing(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, everyone)
	define(t, connectVia(t, url, onBehalfOf("ada")), "Digest", "A content hash.")
	define(t, connectVia(t, url, onBehalfOf("grace")), "Registry", "A server.")
	mergeStyles["squash"](t, origin, graces)
	repo.Refresh()

	for _, name := range []onBehalfOf{"bob", "", "grace"} {
		page := pageAs(t, url, name)
		assert.Nil(t, batchOn(t, page), "%q sees no toggle", name)
		assert.Equal(t, page, pageAt(t, url+"/?on=default", name), "?on=default changes nothing for %q", name)
	}
}

func TestAWriterWhoseBatchConflictsReadsTheDefaultBranchAloneWithOnDefault(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	conflict(t, connect(t, url), origin)
	repo.Refresh()

	page := pageAt(t, url+"/?on=default", "")
	assert.Contains(t, modelOn(t, page), "A copy.", "the page shows the Default Branch's Mirror")
	assert.NotContains(t, modelOn(t, page), "A content hash.", "and not the Batch")
	assert.True(t, toggle(t, page), "the toggle stays")
	page = pageAs(t, url, "")
	assert.NotContains(t, modelOn(t, page), "A copy.", "her own View is the Batch alone")
	assert.Contains(t, modelOn(t, page), "A content hash.", "her own View is the Batch")
}
