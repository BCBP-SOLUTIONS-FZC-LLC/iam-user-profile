package main

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
)

type nopLogger struct{}

func (nopLogger) Debug(string, map[string]interface{}) {}
func (nopLogger) Info(string, map[string]interface{})  {}
func (nopLogger) Warn(string, map[string]interface{})  {}
func (nopLogger) Error(string, map[string]interface{}) {}

// pushMetrics replaces this job's Pushgateway group with the run's metrics.
func TestPushMetrics_PushesGroupedByCronJob(t *testing.T) {
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{
		ServiceName: "iam-user-profile", BuildVersion: "0.0.1", Domain: metrics.ObservabilityDomain, Environment: "test",
	})
	metrics.Register()
	metrics.SignatureErasureFailed.WithLabelValues("delete_replica").Inc()

	var mu sync.Mutex
	var method, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		method, path = r.Method, r.URL.Path
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	t.Setenv("PROMETHEUS_PUSHGATEWAY_URL", srv.URL)
	pushMetrics(nopLogger{})

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, http.MethodPut, method, "PUT replaces the previous run's group")
	assert.Equal(t, "/metrics/job/iam-user-profile-reconciler/cronjob/signature-erasure", path)
}

// Without PROMETHEUS_PUSHGATEWAY_URL (local runs) nothing is pushed.
func TestPushMetrics_NoURL_NoPush(t *testing.T) {
	t.Setenv("PROMETHEUS_PUSHGATEWAY_URL", "")
	pushMetrics(nopLogger{}) // must not panic or block
}
