package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/glossarytest"
)

func TestTheBatchToolListsATermTheWriterDefined(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")

	text, isErr := call(t, cs, "batch", nil)
	assert.False(t, isErr, text)
	assert.Contains(t, text, "Terms defined:\n- Digest (Common): A content hash.\n")
}

// onAdasBatch commits files changed by edit on Ada's Batch on origin, as a Maintainer may by hand.
func onAdasBatch(t *testing.T, origin, file string, edit func(string) string) {
	t.Helper()
	dir := maintainer(t, origin)
	glossarytest.Git(t, dir, "checkout", "--quiet", "-b", adas, "origin/"+adas)
	text, err := os.ReadFile(filepath.Join(dir, file))
	require.NoError(t, err)
	commitFiles(t, dir, "By hand", map[string]string{file: edit(string(text))})
}

func TestTheBatchToolListsEachTermDefinedRevisedAndRemovedADRRecordedAndStatementChangedOnce(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")
	text, isErr := call(t, cs, "revise_term", map[string]any{"context": "Common", "name": "Repository",
		"definition": "A registry path that holds Images.", "avoid": []string{"repo"}})
	require.False(t, isErr, text)
	text, isErr = call(t, cs, "remove_term", map[string]any{"context": "Common", "name": "Image Ref"})
	require.False(t, isErr, text)
	text, isErr = call(t, cs, "record_adr", map[string]any{"title": "Pin every Tag", "text": "We pin."})
	require.False(t, isErr, text)
	onAdasBatch(t, origin, "GLOSSARY.md", func(text string) string {
		return strings.Replace(text, "- A **Tag** moves between **Images** and a **Ghost**.",
			"- A **Tag** moves between **Images**.", 1)
	})
	repo.Refresh()

	text, isErr = call(t, cs, "batch", nil)
	assert.False(t, isErr, text)
	assert.True(t, strings.HasPrefix(text, "The Batch "+adas+", open."), text)
	for _, want := range []string{
		"\nTerms defined:\n- Digest (Common): A content hash.\n",
		"\nTerms revised:\n- Repository (Common)\n" +
			"  definition before: A path in a registry that holds Images under a Label.\n" +
			"  definition after: A registry path that holds Images.\n" +
			"  avoid before: repo (short), path\n" +
			"  avoid after: repo\n",
		"\nTerms removed:\n- Image Ref (Common): A reference to an Image by Tag.\n",
		"\nADRs recorded:\n- Pin every Tag (docs/adr/0002-pin-every-tag.md)\n",
		"\nStatements changed:\n- GLOSSARY.md, Relationships\n" +
			"  before: A Tag moves between Images and a Ghost.\n" +
			"  after: A Tag moves between Images.\n",
	} {
		assert.Equal(t, 1, strings.Count(text, want), "%q in\n%s", want, text)
	}
	for _, name := range []string{"Digest", "Repository", "Image Ref", "Pin every Tag", "GLOSSARY.md, "} {
		assert.Equal(t, 1, strings.Count(text, "- "+name), "%s once in\n%s", name, text)
	}
}

func TestTheBatchToolListsOnlyTheFindingsTheBatchIntroducesNotThoseTheDefaultBranchHas(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")
	dir := maintainer(t, origin)
	stacks, err := os.ReadFile(filepath.Join(dir, "internal/stacks/GLOSSARY.md"))
	require.NoError(t, err)
	commitFiles(t, dir, "Mirror", map[string]string{"internal/stacks/GLOSSARY.md": string(stacks) + "\n**Mirror**:\nA copy.\n"})
	repo.Refresh()

	text, _ := call(t, cs, "batch", nil)
	_, findings, ok := strings.Cut(text, "\nFindings the Batch introduces:\n")
	require.True(t, ok, text)
	assert.Regexp(t, `^GLOSSARY.md:\d+: orphan: Digest: no references in or out\n$`, findings)
}

func TestASquashMergedBatchAfterOthersChangesLandedIsNoBatchNeverTheirReverse(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, everyone)
	asAda := connectVia(t, url, onBehalfOf("ada"))
	define(t, asAda, "Digest", "A content hash.")
	text, isErr := call(t, connectVia(t, url, onBehalfOf("grace")), "define_term",
		map[string]any{"context": "Workspace", "name": "Registry", "definition": "A server."})
	require.False(t, isErr, text)
	mergeStyles["squash"](t, origin, adas)
	mergeStyles["merge commit"](t, origin, graces)
	repo.Refresh()

	text, isErr = call(t, asAda, "batch", nil)
	assert.False(t, isErr)
	assert.Equal(t, "No Batch: Ada Lovelace has no Changes that the Default Branch lacks.\n", text)
}

func TestAConflictingBatchsDiffHoldsOnlyTheWritersOwnChanges(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	url, repo, _ := serveRepository(t, origin, ada)
	cs := connect(t, url)
	conflict(t, cs, origin)
	develop(t, origin)
	define(t, cs, "Registry", "A server.")
	repo.Refresh()

	text, _ := call(t, cs, "batch", nil)
	assert.True(t, strings.HasPrefix(text, "The Batch "+adas+", in conflict with the Default Branch in GLOSSARY.md."), text)
	assert.Contains(t, text, "\nTerms defined:\n- Digest (Common): A content hash.\n- Registry (Common): A server.\n")
	assert.NotContains(t, text, "Mirror")
	assert.NotContains(t, text, "Terms removed")
	assert.True(t, strings.HasSuffix(text, "\n\n"+conflictNotice+"\n"), text)
}

func TestTheBatchToolTellsAReaderAndAWriterWithNoBatchTheyHaveNone(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), everyone)
	define(t, connectVia(t, url, onBehalfOf("ada")), "Digest", "A content hash.")
	for name, want := range map[onBehalfOf]string{
		"bob":   "No Batch: Bob Reader is a Reader, who makes no Changes.\n",
		"grace": "No Batch: Grace Hopper has no Changes that the Default Branch lacks.\n",
	} {
		text, isErr := call(t, connectVia(t, url, name), "batch", nil)
		assert.False(t, isErr)
		assert.Equal(t, want, text, name)
	}
}

func TestWhoamiCountsTheTermsAndADRsAnOpenBatchChanges(t *testing.T) {
	url, _, _ := serveOrigin(t, glossarytest.Origin(t, glossarytest.Root(t)), ada)
	cs := connect(t, url)
	define(t, cs, "Digest", "A content hash.")
	text, isErr := call(t, cs, "revise_term", map[string]any{"context": "Common", "name": "Tag", "definition": "A label."})
	require.False(t, isErr, text)
	text, isErr = call(t, cs, "record_adr", map[string]any{"title": "Pin every Tag", "text": "We pin."})
	require.False(t, isErr, text)

	text, _ = call(t, cs, "whoami", nil)
	assert.Equal(t, whoamiAda+"batch: "+adas+", open, changing 2 Terms and 1 ADR\n", text)
}
