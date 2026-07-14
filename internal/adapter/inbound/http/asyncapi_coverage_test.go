package http

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Covers the os.ReadFile error branch of readAsyncSpec.
func TestReadAsyncSpec_ReadError(t *testing.T) {
	t.Parallel()
	_, err := readAsyncSpec(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read AsyncAPI spec")
}

// Covers the yaml.Unmarshal error branch of readAsyncSpec.
func TestReadAsyncSpec_ParseError(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "bad.yaml")
	// A tab inside a mapping is invalid YAML.
	require.NoError(t, os.WriteFile(path, []byte("\t\tnot: valid\n"), 0o600))

	_, err := readAsyncSpec(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse AsyncAPI spec")
}

// Covers the happy-path return of readAsyncSpec — read + parse both succeed.
func TestReadAsyncSpec_HappyPath(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "ok.yaml")
	require.NoError(t, os.WriteFile(path, []byte("asyncapi: '3.0.0'\ninfo:\n  title: t\n  version: v\n"), 0o600))

	s, err := readAsyncSpec(path)
	require.NoError(t, err)
	require.NotNil(t, s)
	assert.Equal(t, "3.0.0", s.AsyncAPI)
	assert.Equal(t, "t", s.Info.Title)
}
