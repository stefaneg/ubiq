package main

import (
	"bytes"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusal runs ubiq serve with args and returns why it refused to start.
func refusal(t *testing.T, args ...string) string {
	t.Helper()
	var status bytes.Buffer
	err := run(append([]string{"serve", "-root", t.TempDir()}, args...), nil, nil, &status)
	require.Error(t, err)
	return err.Error()
}

func TestServeAcceptsEveryFlagInDevDirectModeAndListens(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
	// the address is taken, so getting as far as listening is the proof every flag passed
	msg := refusal(t, "-origin", "file:///srv/handbook.git", "-listen", taken.Addr().String(),
		"-person", "Ada Lovelace <ada@example.com>", "-ca", "ca.pem", "-writer-claim", "email",
		"-writers", "ada@example.com,bob@example.com", "-committer", "ubiq-bot <bot@example.com>",
		"-batch-limit", "50")
	assert.Contains(t, msg, "address already in use")
}

func TestServeAcceptsEveryFlagBehindAProxyAndListens(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = taken.Close() })
	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca, testCA(t), 0o600))
	msg := refusal(t, "-origin", "https://example.com/handbook.git", "-listen", taken.Addr().String(),
		"-assertion-keys", "https://authenticate.example.com/.well-known/pomerium/jwks.json", "-ca", ca,
		"-writer-claim", "email", "-writers", "ada@example.com,bob@example.com", "-committer", "ubiq-bot <bot@example.com>")
	assert.Contains(t, msg, "address already in use")
}

func TestServeRefusesACAItCannotRead(t *testing.T) {
	assert.Contains(t, refusal(t, "-origin", "https://example.com/handbook.git", "-writers", "w",
		"-assertion-keys", "https://authenticate.example.com/jwks.json", "-ca", "/nonexistent/ca.pem"),
		`ubiq serve: -ca "/nonexistent/ca.pem": `)
}

func TestServeRefusesACAWithNoCertificate(t *testing.T) {
	ca := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(ca, []byte("not a certificate"), 0o600))
	assert.Equal(t, `ubiq serve: -ca "`+ca+`": the CA holds no PEM certificate.`,
		refusal(t, "-origin", "https://example.com/handbook.git", "-writers", "w",
			"-assertion-keys", "https://authenticate.example.com/jwks.json", "-ca", ca))
}

// testCA is a PEM certificate, the one a TLS test server presents.
func testCA(t *testing.T) []byte {
	t.Helper()
	ts := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(ts.Close)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})
}

func TestServeRefusesWhenNobodyMayWrite(t *testing.T) {
	assert.Equal(t, "ubiq serve: -writers is missing, so nobody may write; name the Writer Rule's accepted values.",
		refusal(t, "-origin", "https://example.com/handbook.git", "-person", "Ada Lovelace <ada@example.com>"))
}

func TestServeRefusesWithoutAssertionKeysOrPerson(t *testing.T) {
	assert.Equal(t, "ubiq serve: give -assertion-keys behind a proxy, or -person in dev direct mode.",
		refusal(t, "-origin", "https://example.com/handbook.git", "-writers", "w"))
}

func TestServeRefusesBothAssertionKeysAndPerson(t *testing.T) {
	assert.Equal(t, "ubiq serve: give -assertion-keys or -person, not both.",
		refusal(t, "-origin", "https://example.com/handbook.git", "-writers", "w",
			"-assertion-keys", "https://authenticate.example.com/jwks.json", "-person", "Ada Lovelace <ada@example.com>"))
}

func TestServeRefusesPersonOffLoopback(t *testing.T) {
	for _, listen := range []string{"0.0.0.0:8766", ":8766", "192.0.2.1:8766", "example.com:8766"} {
		assert.Equal(t, `ubiq serve: -person is for dev direct mode on loopback, and -listen "`+listen+`" is not loopback.`,
			refusal(t, "-origin", "https://example.com/handbook.git", "-writers", "w",
				"-person", "Ada Lovelace <ada@example.com>", "-listen", listen), listen)
	}
}

func TestServeRefusesAMissingOrigin(t *testing.T) {
	assert.Equal(t, "ubiq serve: -origin is missing; give the repository's https URL.",
		refusal(t, "-writers", "w", "-person", "Ada Lovelace <ada@example.com>"))
}

func TestServeRefusesAnSSHOrigin(t *testing.T) {
	for _, origin := range []string{"git@github.com:example/handbook.git", "ssh://git@github.com/example/handbook.git"} {
		assert.Equal(t, `ubiq serve: -origin "`+origin+`" is SSH, and the push credential serves HTTPS only; give the repository's https URL.`,
			refusal(t, "-origin", origin, "-writers", "w", "-person", "Ada Lovelace <ada@example.com>"), origin)
	}
}

func TestServeRefusesAnOriginThatIsNotHTTPS(t *testing.T) {
	for _, origin := range []string{"http://example.com/handbook.git", "git://example.com/handbook.git"} {
		assert.Equal(t, `ubiq serve: -origin "`+origin+`" is not HTTPS; give the repository's https URL, or a local path in development.`,
			refusal(t, "-origin", origin, "-writers", "w", "-person", "Ada Lovelace <ada@example.com>"), origin)
	}
}

func TestServeRefusesAPersonThatIsNotNameAndEmail(t *testing.T) {
	assert.Equal(t, `ubiq serve: -person "Ada" is not "Name <email>".`,
		refusal(t, "-origin", "/srv/handbook.git", "-writers", "w", "-person", "Ada"))
}

func TestServeRefusesACommitterThatIsNotNameAndEmail(t *testing.T) {
	assert.Equal(t, `ubiq serve: -committer "bot" is not "Name <email>".`,
		refusal(t, "-origin", "/srv/handbook.git", "-writers", "w", "-person", "Ada Lovelace <ada@example.com>",
			"-committer", "bot"))
}

func TestServeRefusesAStarMixedWithOtherWriters(t *testing.T) {
	assert.Equal(t, `ubiq serve: -writers "*,ada@example.com" mixes * with other values; * stands alone, `+
		`making every Person a Writer.`,
		refusal(t, "-origin", "https://example.com/handbook.git", "-person", "Ada Lovelace <ada@example.com>",
			"-writers", "*,ada@example.com"))
}

func TestServeRefusesABatchLimitBelowOne(t *testing.T) {
	for _, limit := range []string{"0", "-3"} {
		assert.Equal(t, "ubiq serve: -batch-limit "+limit+" is below 1, so no Batch could take a Change; "+
			"give 1 or more.",
			refusal(t, "-origin", "https://example.com/handbook.git", "-person", "Ada Lovelace <ada@example.com>",
				"-writers", "*", "-batch-limit", limit))
	}
}
