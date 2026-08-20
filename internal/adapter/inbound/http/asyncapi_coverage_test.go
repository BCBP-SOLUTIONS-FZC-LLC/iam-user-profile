package http

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Covers the yaml.Unmarshal error branch of parseAsyncSpec. There is no
// read-error branch to cover any more — the spec comes from a compile-time
// embed (api/embed.go), not a disk read (see asyncapi.go's comment on why).
func TestParseAsyncSpec_ParseError(t *testing.T) {
	t.Parallel()
	// A tab inside a mapping is invalid YAML.
	_, err := parseAsyncSpec([]byte("\t\tnot: valid\n"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse AsyncAPI spec")
}

// Covers the happy-path return of parseAsyncSpec.
func TestParseAsyncSpec_HappyPath(t *testing.T) {
	t.Parallel()
	s, err := parseAsyncSpec([]byte("asyncapi: '3.0.0'\ninfo:\n  title: t\n  version: v\n"))
	require.NoError(t, err)
	require.NotNil(t, s)
	assert.Equal(t, "3.0.0", s.AsyncAPI)
	assert.Equal(t, "t", s.Info.Title)
}

// Exercises the actual embedded api/asyncapi.yaml end to end (via
// loadAsyncSpec, which sync.Once-wraps this same parse) — a regression test
// for the embed fix itself: if api/embed.go's go:embed directive ever stops
// resolving to a real, parseable file, this fails loudly in CI instead of
// silently 500ing only once deployed in a container.
func TestLoadAsyncSpec_RealEmbeddedSpec(t *testing.T) {
	spec, err := loadAsyncSpec()
	require.NoError(t, err)
	require.NotNil(t, spec)
	assert.NotEmpty(t, spec.Info.Title)
	assert.Contains(t, spec.Comps.Messages, "TenantOffboarded")
}
