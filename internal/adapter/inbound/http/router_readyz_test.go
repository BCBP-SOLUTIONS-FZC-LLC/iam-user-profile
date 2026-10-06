package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakePinger is a minimal Pinger test double.
type fakePinger struct{ err error }

func (f fakePinger) Health(context.Context) error { return f.err }

func newTestHealthHandlers(postgres, sysPostgres, cache, outbox Pinger) *healthHandlers {
	return &healthHandlers{postgres: postgres, sysPostgres: sysPostgres, cache: cache, outbox: outbox}
}

func doReadyz(t *testing.T, h *healthHandlers) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequestWithContext(context.Background(), "GET", "/readyz", nil)

	h.readyz(c)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	return rec.Code, body
}

func TestReadyz_AllHealthy_ReturnsOK(t *testing.T) {
	h := newTestHealthHandlers(fakePinger{}, fakePinger{}, fakePinger{}, fakePinger{})

	status, body := doReadyz(t, h)

	assert.Equal(t, 200, status)
	assert.Equal(t, "ready", body["status"])
	checks, ok := body["checks"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "ok", checks["database"])
	assert.Equal(t, "ok", checks["sys_database"])
	assert.Equal(t, "ok", checks["cache"])
	assert.Equal(t, "ok", checks["outbox"])
}

// TestReadyz_SysPostgresNil_OmitsCheck covers the optional SysPostgres field:
// when unset (e.g. single-role local dev, per RouterConfig's doc comment),
// readyz must skip the check entirely rather than treating a nil Pinger as
// unhealthy.
func TestReadyz_SysPostgresNil_OmitsCheck(t *testing.T) {
	h := newTestHealthHandlers(fakePinger{}, nil, fakePinger{}, fakePinger{})

	status, body := doReadyz(t, h)

	assert.Equal(t, 200, status)
	assert.Equal(t, "ready", body["status"])
	checks, ok := body["checks"].(map[string]any)
	require.True(t, ok)
	_, present := checks["sys_database"]
	assert.False(t, present, "sys_database must be omitted when SysPostgres is nil")
}

// TestReadyz_SysPostgresDown_ReturnsNotReady covers a sysPool-specific
// failure (e.g. BYPASSRLS credentials rotated) that the app pool's own
// health check would never notice.
// The system pool serves only background sweeps: its outage is reported but
// must not take the pod out of rotation (all replicas would fail at once).
func TestReadyz_SysPostgresDown_StaysReadyDegraded(t *testing.T) {
	h := newTestHealthHandlers(fakePinger{}, fakePinger{err: errors.New("down")}, fakePinger{}, fakePinger{})

	status, body := doReadyz(t, h)

	assert.Equal(t, 200, status)
	checks, ok := body["checks"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "degraded", checks["sys_database"])
	assert.Equal(t, "ok", checks["database"], "app pool failure must be reported independently of sysPool")
}

func TestReadyz_PostgresDown_ReturnsNotReady(t *testing.T) {
	h := newTestHealthHandlers(fakePinger{err: errors.New("down")}, fakePinger{}, fakePinger{}, fakePinger{})

	status, body := doReadyz(t, h)

	assert.Equal(t, 503, status)
	checks, ok := body["checks"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "down", checks["database"])
}

// The cache is advisory (reads fall back to Postgres): a Valkey blip is
// reported but must not take every replica out of rotation.
func TestReadyz_CacheDown_StaysReadyDegraded(t *testing.T) {
	h := newTestHealthHandlers(fakePinger{}, fakePinger{}, fakePinger{err: errors.New("down")}, fakePinger{})

	status, body := doReadyz(t, h)

	assert.Equal(t, 200, status)
	checks, ok := body["checks"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "degraded", checks["cache"])
}

func TestReadyz_OutboxInitialising_ReturnsNotReady(t *testing.T) {
	h := newTestHealthHandlers(fakePinger{}, fakePinger{}, fakePinger{}, fakePinger{err: errors.New("initialising")})

	status, body := doReadyz(t, h)

	assert.Equal(t, 503, status)
	checks, ok := body["checks"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "initialising", checks["outbox"])
}
