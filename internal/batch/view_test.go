package batch_test

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/batch"
	"github.com/stefaneg/ubiq/internal/glossarytest"
)

func TestMain(m *testing.M) {
	glossarytest.Isolate()
	os.Exit(m.Run())
}

var (
	bot = batch.Identity{Name: "ubiq-bot", Email: "bot@example.com"}
	ada = batch.Identity{Name: "Ada Lovelace", Email: "ada@example.com"}
)

// acquired tells whether a read of v begins within wait.
func acquired(v *batch.View, wait time.Duration) bool {
	read := make(chan struct{})
	go func() {
		v.Reading()()
		close(read)
	}()
	select {
	case <-read:
		return true
	case <-time.After(wait):
		return false
	}
}

func TestAReadOfOneViewDoesNotWaitOnAChangeInAnother(t *testing.T) {
	origin := glossarytest.Origin(t, glossarytest.Root(t))
	repo, err := batch.Open(filepath.Join(t.TempDir(), "clone"), origin, bot, io.Discard)
	require.NoError(t, err)
	open, err := repo.View(batch.OpenBatch)
	require.NoError(t, err)
	other, err := repo.View("ubiq/other")
	require.NoError(t, err)

	applying, finish := make(chan struct{}), make(chan struct{})
	changed := make(chan struct{})
	go func() {
		defer close(changed)
		_, _ = open.Change(ada, func() (batch.Commit, error) {
			close(applying)
			<-finish
			return batch.Commit{}, errors.New("abandoned")
		})
	}()
	<-applying

	assert.True(t, acquired(other, 5*time.Second), "a read of the other view goes on")
	assert.FileExists(t, filepath.Join(other.Root(), "GLOSSARY.md"))
	assert.False(t, acquired(open, 100*time.Millisecond), "a read of the changing view waits")
	close(finish)
	<-changed
	assert.True(t, acquired(open, 5*time.Second))
}
