package glossary_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stefaneg/ubiq/internal/glossary"
	"github.com/stefaneg/ubiq/internal/glossarytest"
)

func TestMain(m *testing.M) {
	glossarytest.Isolate()
	os.Exit(m.Run())
}

// commit commits the files under root to a new repository there and returns the commit's id.
func commit(t *testing.T, root string) string {
	t.Helper()
	glossarytest.Git(t, root, "init", "--quiet", "--initial-branch=main")
	glossarytest.Git(t, root, "add", "--all")
	glossarytest.Git(t, root, "-c", "user.name=Seed", "-c", "user.email=seed@example.com", "commit", "--quiet", "-m", "Seed")
	return glossarytest.Git(t, root, "rev-parse", "HEAD")
}

// committed commits the files under root and returns the commit's id and the Domain Model its checkout loads.
func committed(t *testing.T, root string) (string, *glossary.Model) {
	t.Helper()
	id := commit(t, root)
	want, err := glossary.Load(root)
	require.NoError(t, err)
	return id, want
}

func TestLoadTreeReadsACommitWithoutACheckout(t *testing.T) {
	root := glossarytest.Root(t)
	id, want := committed(t, root)
	glossarytest.WriteTree(t, root, map[string]string{"GLOSSARY.md": "# Changed in the checkout only\n"})
	require.NoError(t, os.RemoveAll(filepath.Join(root, "docs")))

	for name, rev := range map[string]string{"commit": id, "tree": id + "^{tree}", "branch": "main"} {
		t.Run(name, func(t *testing.T) {
			got, err := glossary.LoadTree(root, rev)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func TestLoadTreeReadsAContextsOnlyRepo(t *testing.T) {
	root := contextsOnlyRoot(t)
	id, want := committed(t, root)
	require.NoError(t, os.RemoveAll(filepath.Join(root, "src")))

	got, err := glossary.LoadTree(root, id)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestLoadTreeErrors(t *testing.T) {
	root := t.TempDir()
	glossarytest.WriteTree(t, root, map[string]string{"README.md": "# Readme\n"})

	_, err := glossary.LoadTree(root, commit(t, root))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no GLOSSARY-MAP.md or GLOSSARY.md")

	_, err = glossary.LoadTree(root, "no-such-ref")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no-such-ref")
}
