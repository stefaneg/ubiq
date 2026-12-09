package server

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/batch"
	"github.com/stefaneg/ubiq/internal/glossarytest"
)

// serveLimited stands the Server up over a clone of origin, as serveOrigin does for Ada, with the Batch Limit limit,
// and returns its URL.
func serveLimited(t *testing.T, origin string, limit int) string {
	t.Helper()
	log := &logBuffer{}
	root := filepath.Join(t.TempDir(), "clone")
	repo, err := batch.Open(root, origin, bot, log)
	require.NoError(t, err)
	return serveWith(t, Options{Root: root, People: ada, Writers: writers, Batches: repo, BatchLimit: limit}, log)
}

// overLimit is the refusal of a Change that would take Ada's Batch past the Batch Limit limit.
func overLimit(limit int) string {
	return fmt.Sprintf("The Batch %s would change more Terms and ADRs than this Server's Batch Limit of %d, so "+
		"the Change did not land; the Batch takes Changes again once a Maintainer merges it.", adas, limit)
}

func TestAChangeThatWouldTakeTheBatchPastTheLimitIsRefusedAndNothingLands(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	cs := connect(t, serveLimited(t, origin, 2))
	define(t, cs, "Digest", "A content hash.")
	call(t, cs, "record_adr", map[string]any{"title": "Pin Images by digest", "text": "Every Tag moves."})
	head := onOrigin(t, origin, "%H", adas)

	for tool, args := range map[string]map[string]any{
		"define_term": {"context": "Common", "name": "Registry", "definition": "A server."},
		"revise_term": {"context": "Common", "name": "Unit of Work", "definition": "A job."},
		"remove_term": {"context": "Common", "name": "Unit of Work"},
		"record_adr":  {"title": "Tag nothing", "text": "Tags move."},
	} {
		text, isErr := call(t, cs, tool, args)
		assert.True(t, isErr, tool)
		assert.Equal(t, overLimit(2), text, tool)
	}
	assert.Equal(t, head, onOrigin(t, origin, "%H", adas), "nothing lands")
}

func TestAtTheLimitRevisingATermTheBatchAlreadyChangesLands(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	cs := connect(t, serveLimited(t, origin, 1))
	define(t, cs, "Digest", "A content hash.")

	text, isErr := call(t, cs, "revise_term", map[string]any{"context": "Common", "name": "Digest",
		"definition": "A hash of an image's content."})
	assert.False(t, isErr, text)
}

func TestAfterAMaintainerMergesTheBatchAtTheLimitItTakesChangesAgain(t *testing.T) {
	for style, merge := range mergeStyles {
		t.Run(style, func(t *testing.T) {
			origin := glossarytest.Origin(t, glossarytest.Root(t))
			cs := connect(t, serveLimited(t, origin, 1))
			define(t, cs, "Digest", "A content hash.")
			merge(t, origin, adas)

			define(t, cs, "Registry", "A server.")
		})
	}
}

func TestTheLimitHoldsForANewServerOnTheSameOrigin(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	define(t, connect(t, serveLimited(t, origin, 1)), "Digest", "A content hash.")

	text, isErr := call(t, connect(t, serveLimited(t, origin, 1)), "define_term",
		map[string]any{"context": "Common", "name": "Registry", "definition": "A server."})
	assert.True(t, isErr)
	assert.Equal(t, overLimit(1), text)
}

func TestAboveALoweredLimitAChangeThatDoesNotRaiseTheCountLands(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	cs := connect(t, serveLimited(t, origin, 2))
	define(t, cs, "Digest", "A content hash.")
	define(t, cs, "Registry", "A server.")
	cs = connect(t, serveLimited(t, origin, 1))

	text, isErr := call(t, cs, "revise_term", map[string]any{"context": "Common", "name": "Digest",
		"definition": "A hash of an image's content."})
	assert.False(t, isErr, text)
	text, isErr = call(t, cs, "record_adr", map[string]any{"title": "Pin Images by digest", "text": "Tags move."})
	assert.True(t, isErr)
	assert.Equal(t, overLimit(1), text)
}
