//go:build e2e

package e2e_test

// TO-R-03 (real names: SQS_QUEUE_URL / consumer.New; the row's
// TENANT_EVENTS_QUEUE_URL / NewTenantEventsConsumer never existed):
// LLD §12 env table — "SQS_QUEUE_URL … empty → idle consumer, so required
// outside dev". This boots the REAL server binary (cmd/server) against a
// Postgres and a Valkey container with SQS_QUEUE_URL (and
// DELEGATION_EVENTS_QUEUE_URL) empty, once per dev-like APP_ENV, and asserts
// it starts, serves /healthz and /readyz, runs no consumer (no consumer start,
// stop or DLQ-preflight activity), and shuts down cleanly. Negative control:
// APP_ENV=prod with the same env refuses to start and names SQS_QUEUE_URL.
//
// Note: with an empty URL main.go never starts the consumer goroutine
// (main.go "Only start the SQS consumer goroutine when a queue URL is
// configured"), so idleConsumer's "consumer idle" Info line is never logged —
// despite the validateRequiredEnv comment saying it is. The test therefore
// asserts the absence of consumer activity, not that log line.

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Log lines that only appear when a consumer is started or preflighted.
var consumerActivityLogs = []string{
	"SQS consumer stopped",
	"delegation events consumer stopped",
	"DLQ preflight",
	"SQS queue does not exist",
	"SQS queue URL not configured", // idleConsumer.Start — unreachable when main skips the goroutine
}

// syncBuffer collects the child process output safely across goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func freePort(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
	require.NoError(t, l.Close())
	return port
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(root, "go.mod"))
	require.NoError(t, err, "module root not found from test/e2e")
	return root
}

// bootDeps starts Postgres (roles from scripts/init-db.sql, like the local
// stack) and Valkey, and returns the env the server needs to reach them.
func bootDeps(ctx context.Context, t *testing.T, root string) []string {
	t.Helper()
	pg, err := tcpostgres.Run(ctx, "postgres:19-alpine",
		tcpostgres.WithDatabase("user_profile"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		tcpostgres.WithInitScripts(filepath.Join(root, "scripts", "init-db.sql")),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(120*time.Second)),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pg.Terminate(context.Background()) })
	pgHost, err := pg.Host(ctx)
	require.NoError(t, err)
	pgPort, err := pg.MappedPort(ctx, "5432")
	require.NoError(t, err)

	vk, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "valkey/valkey:9.2.1-alpine",
			ExposedPorts: []string{"6379/tcp"},
			WaitingFor:   wait.ForLog("Ready to accept connections"),
		},
		Started: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = vk.Terminate(context.Background()) })
	vkHost, err := vk.Host(ctx)
	require.NoError(t, err)
	vkPort, err := vk.MappedPort(ctx, "6379")
	require.NoError(t, err)

	migrator := fmt.Sprintf("postgres://user_profile_migrator:devpassword@%s:%s/user_profile?sslmode=disable", pgHost, pgPort.Port())
	return []string{
		"PG_HOST=" + pgHost, "PG_PORT=" + pgPort.Port(),
		"PG_USER=user_profile_app", "PG_PASSWORD=devpassword", "PG_DBNAME=user_profile",
		"PG_SSLMODE=disable", "PG_BOUNCER_MODE=false",
		"MIGRATION_DATABASE_URL=" + migrator, "SYSTEM_DATABASE_URL=" + migrator,
		"VALKEY_URL=" + vkHost + ":" + vkPort.Port(),
		// AWS points at a closed port: an empty GLUE_REGISTRY_NAME uses the
		// no-op codec and empty queue URLs skip every SQS probe, so a boot
		// that reached AWS would fail loudly here instead of passing silently.
		"AWS_REGION=us-east-1", "AWS_ACCESS_KEY_ID=test", "AWS_SECRET_ACCESS_KEY=test",
		"AWS_ENDPOINT_URL=http://127.0.0.1:1", "S3_BUCKET=boot-test-bucket",
		"RAG_SERVICE_URL=http://127.0.0.1:1", "OTEL_EXPORTER_OTLP_ENDPOINT=none",
		"SNS_TOPIC_ARN=", "GLUE_REGISTRY_NAME=",
		// The variables under test.
		"SQS_QUEUE_URL=", "DELEGATION_EVENTS_QUEUE_URL=",
	}
}

func buildServer(t *testing.T, root string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "iam-user-profile-server")
	cmd := exec.CommandContext(context.Background(), "go", "build", "-o", bin, "./cmd/server")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "go build ./cmd/server: %s", out)
	return bin
}

func startServer(t *testing.T, bin string, env []string) (*exec.Cmd, *syncBuffer, string) {
	t.Helper()
	appPort := freePort(t)
	out := &syncBuffer{}
	// The process is stopped explicitly (SIGTERM / Kill), not by a context.
	cmd := exec.CommandContext(context.Background(), bin)
	cmd.Dir = t.TempDir() // no .env or other files from the repo
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"),
		"APP_PORT=" + appPort, "METRICS_PORT=" + freePort(t),
	}, env...)
	cmd.Stdout, cmd.Stderr = out, out
	require.NoError(t, cmd.Start())
	return cmd, out, appPort
}

func waitHTTP200(url string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
		if err != nil {
			return false
		}
		if resp, err := client.Do(req); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return true
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func waitExit(cmd *exec.Cmd, timeout time.Duration) (exited bool, err error) {
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
		return true, err
	case <-time.After(timeout):
		_ = cmd.Process.Kill()
		<-done //nolint:errcheck // the channel carries cmd.Wait's error for a process we just killed
		return false, nil
	}
}

func TestE2E_TORR03_EmptySQSQueueURL_DevLikeEnvsBootIdle_ProdRefuses(t *testing.T) {
	ctx := context.Background()
	root := moduleRoot(t)
	bin := buildServer(t, root)
	deps := bootDeps(ctx, t, root)

	for _, appEnv := range []string{"dev", "local", "test"} {
		t.Run("APP_ENV="+appEnv, func(t *testing.T) {
			cmd, out, port := startServer(t, bin, append([]string{"APP_ENV=" + appEnv}, deps...))
			t.Cleanup(func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_, _ = waitExit(cmd, 5*time.Second)
				}
			})

			base := "http://127.0.0.1:" + port
			require.True(t, waitHTTP200(base+"/healthz", 90*time.Second),
				"server did not serve /healthz with SQS_QUEUE_URL empty; output:\n%s", out.String())
			assert.True(t, waitHTTP200(base+"/readyz", 30*time.Second),
				"server not ready with SQS_QUEUE_URL empty; output:\n%s", out.String())

			// Idle: no consumer is started, so nothing polls or preflights SQS.
			time.Sleep(3 * time.Second) // give any background start a chance to log
			for _, line := range consumerActivityLogs {
				assert.NotContains(t, out.String(), line, "no consumer activity with an empty queue URL")
			}
			assert.Nil(t, cmd.ProcessState, "process must still be running")
			assert.NotContains(t, out.String(), "panic", "no panic during startup")

			// Clean shutdown on SIGTERM.
			require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
			exited, err := waitExit(cmd, 60*time.Second)
			require.True(t, exited, "server did not stop within 60s of SIGTERM")
			assert.NoError(t, err, "clean exit after SIGTERM; output tail:\n%s", tail(out.String(), 2000))
		})
	}

	// Negative control: outside dev the same configuration must not boot.
	t.Run("APP_ENV=prod refuses", func(t *testing.T) {
		cmd, out, _ := startServer(t, bin, append([]string{"APP_ENV=prod"}, deps...))
		exited, err := waitExit(cmd, 60*time.Second)
		require.True(t, exited, "prod with an empty SQS_QUEUE_URL must exit at startup")
		require.Error(t, err, "prod must exit non-zero")
		assert.Contains(t, out.String(), "SQS_QUEUE_URL: TenantOffboarded queue",
			"the startup failure names SQS_QUEUE_URL")
	})
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
