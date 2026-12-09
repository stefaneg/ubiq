package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/diff"
	"github.com/stefaneg/ubiq/internal/glossarytest"
)

// shownBatch is the Batch a page embeds for the Person it is served to, nil when it embeds none.
type shownBatch struct {
	Name      string     `json:"name"`
	OnDefault bool       `json:"onDefault"`
	Conflict  string     `json:"conflict"`
	Diff      *diff.Diff `json:"diff"`
	Note      string     `json:"note"`
}

// dataOn is the data the page embeds for its script.
func dataOn(t *testing.T, page string) []byte {
	t.Helper()
	_, data, ok := strings.Cut(page, "<script>const DATA=")
	require.True(t, ok, "the page embeds its data")
	data, _, ok = strings.Cut(data, ";</script>")
	require.True(t, ok)
	return []byte(data)
}

// batchOn is the Batch the page embeds, read from the page's data as the page's script reads it.
func batchOn(t *testing.T, page string) *shownBatch {
	t.Helper()
	var d struct {
		Person *struct {
			Batch *shownBatch `json:"batch"`
		} `json:"person"`
	}
	require.NoError(t, json.Unmarshal(dataOn(t, page), &d))
	if d.Person == nil {
		return nil
	}
	return d.Person.Batch
}

// modelOn is the Domain Model the page shows, its data without the Person it is served to and their Batch's diff.
func modelOn(t *testing.T, page string) string {
	t.Helper()
	var d map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(dataOn(t, page), &d))
	delete(d, "person")
	model, err := json.Marshal(d)
	require.NoError(t, err)
	return string(model)
}

func TestAWriterWithAnOpenBatchSeesOnThePageTheDiffTheBatchToolReturns(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")
	text, isErr := call(t, cs, "record_adr", map[string]any{"title": "Pin every Tag", "text": "We pin."})
	require.False(t, isErr, text)

	for _, page := range []string{pageAs(t, url, ""), pageAt(t, url+"/?on=default", "")} {
		b := batchOn(t, page)
		require.NotNil(t, b, "the page shows the badge")
		assert.Equal(t, adas, b.Name)
		assert.Empty(t, b.Conflict, "no yellow dot on an open Batch")
		text, _ = call(t, cs, "batch", nil)
		_, tool, _ := strings.Cut(text, "\n")
		var shown strings.Builder
		require.NotNil(t, b.Diff)
		diff.Write(&shown, *b.Diff)
		assert.Equal(t, tool, shown.String(), "the page's diff is the batch tool's")
		assert.Contains(t, tool, "- Digest (Common): A content hash.")
	}
}

func TestThePageMarksTheWordsARevisedTermsDefinitionChanged(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	text, isErr := call(t, connect(t, url), "revise_term", map[string]any{"context": "Common", "name": "Tag",
		"definition": "A fixed label on a **Repository**. Second sentence. Third sentence."})
	require.False(t, isErr, text)

	b := batchOn(t, pageAs(t, url, ""))
	require.NotNil(t, b)
	require.NotNil(t, b.Diff)
	require.Len(t, b.Diff.Revised, 1)
	assert.Equal(t, []diff.Span{
		{Text: "A "},
		{Text: "mutable", Op: diff.Deleted},
		{Text: "fixed", Op: diff.Inserted},
		{Text: " label on a Repository. Second sentence. Third sentence."},
	}, b.Diff.Revised[0].Spans)
}

func TestAWriterWhoseBatchConflictsSeesTheYellowDotNamingTheConflictingFiles(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	conflict(t, connect(t, url), origin)
	repo.Refresh()

	for _, page := range []string{pageAs(t, url, ""), pageAt(t, url+"/?on=default", "")} {
		b := batchOn(t, page)
		require.NotNil(t, b, "the page shows the badge")
		assert.Equal(t, "Your Batch conflicts with the Default Branch in GLOSSARY.md; you're reading it without the "+
			"latest Default Branch. A Maintainer resolves the conflict when merging.", b.Conflict)
		require.NotNil(t, b.Diff)
		require.Len(t, b.Diff.Defined, 1, "the diff holds only her own Changes")
		assert.Equal(t, "Digest", b.Diff.Defined[0].Name())
	}
}

func TestThePageShowsTheBadgeToggleAndYellowDotFromTheBatchsStateWhenItsDiffCannotBeRead(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, log := serveRepository(t, origin, ada)
	conflict(t, connect(t, url), origin)
	// A Maintainer removes the Glossaries from Ada's Batch by hand, so its side of the diff has no Domain Model.
	dir := maintainer(t, origin)
	glossarytest.Git(t, dir, "checkout", "--quiet", "-b", adas, "origin/"+adas)
	glossarytest.Git(t, dir, "rm", "--quiet", "GLOSSARY.md", "GLOSSARY-MAP.md")
	glossarytest.Git(t, dir, "commit", "--quiet", "-m", "No Glossary")
	glossarytest.Git(t, dir, "push", "--quiet", "origin", adas)
	repo.Refresh()

	b := batchOn(t, pageAt(t, url+"/?on=default", ""))
	require.NotNil(t, b, "the page shows the badge and the toggle")
	assert.Equal(t, adas, b.Name)
	assert.True(t, b.OnDefault)
	assert.Equal(t, "Your Batch conflicts with the Default Branch in GLOSSARY.md; you're reading it without the "+
		"latest Default Branch. A Maintainer resolves the conflict when merging.", b.Conflict)
	assert.Nil(t, b.Diff)
	assert.Equal(t, "The Server could not read how your Batch differs from the Default Branch; its log holds the "+
		"reason.", b.Note)
	assert.Contains(t, log.String(), "read the diff of the Batch of Ada Lovelace")
}

func TestAReaderAndAWriterWithNoBatchSeeNoBadge(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, everyone)
	define(t, connectVia(t, url, onBehalfOf("grace")), "Registry", "A server.")
	mergeStyles["squash"](t, origin, graces)
	repo.Refresh()

	for _, name := range []onBehalfOf{"bob", "grace", ""} {
		assert.Nil(t, batchOn(t, pageAs(t, url, name)), "%q sees no badge", name)
	}
}
