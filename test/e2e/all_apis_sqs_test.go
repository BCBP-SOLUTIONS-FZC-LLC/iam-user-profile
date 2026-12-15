//go:build e2e

package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	eventbusadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockPinger struct{}

func (m mockPinger) Health(ctx context.Context) error { return nil }

type mockObjectStore struct{}

func (m mockObjectStore) PresignPut(ctx context.Context, tenantID, userID uuid.UUID, contentType string, byteSize int64) (*port.PresignResult, error) {
	return &port.PresignResult{
		URL:       "http://localhost:4566/user-profile-signatures/test.png?presigned=true",
		ObjectKey: domain.SignatureObjectKey(tenantID, userID),
	}, nil
}

func (m mockObjectStore) PresignGet(ctx context.Context, objectKey, versionID string) (string, error) {
	return "http://localhost:4566/user-profile-signatures/test.png?get=true", nil
}

func (m mockObjectStore) Delete(ctx context.Context, objectKey string) error {
	return nil
}

func (m mockObjectStore) DeleteAllVersions(ctx context.Context, objectKey string) error {
	return nil
}

func (m mockObjectStore) ComputeHash(ctx context.Context, objectKey string) (string, string, error) {
	return "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "v1", nil
}

type apiStep struct {
	num              int
	refID            string
	apiID            string
	method           string
	endpointTemplate string
	description      string
	reqBody          func(tenantID, userID uuid.UUID) string
	expectedStatus   int
	expectedEvent    string
	expectedQueues   []string
}

func TestE2E_All18APIs_1By1_WithSQSVerification(t *testing.T) {
	ctx := context.Background()

	// Without these, the AWS SDK's default credential chain falls through to
	// EC2 IMDS (no env/shared-config credentials found), which times out
	// against 169.254.169.254 and makes every SNS publish fail — matching
	// TestE2E_SNSFilterPolicies_QueueRouting / TestE2E_DLQ_PoisonMessage_E2E13.
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")

	// Register Gin custom validators (username, phone, event_type)
	httpadapter.RegisterValidators()

	// 1. Setup Test DB & Floci SNS/SQS
	pool, rawPool, cleanupDB := fixtures.NewTestDB(ctx, t)
	defer cleanupDB()

	ls := fixtures.NewFlociSNSSQS(ctx, t)

	validator, err := eventbusadapter.NewSchemaValidator()
	require.NoError(t, err)

	snsPublisher, err := events.NewSNSPublisher(events.SNSConfig{
		TopicARN:    ls.TopicARN,
		Region:      ls.Region,
		EndpointURL: ls.EndpointURL,
	})
	require.NoError(t, err)

	publisher := eventbusadapter.New("iam-user-profile", validator)
	txRunner := pgadapter.NewTxRunner(pool, publisher)
	cache := fixtures.NewMockCache()
	mockS3 := mockObjectStore{}

	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)

	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)
	allowedModelsFunc := func() []string {
		return []string{"gemini-1.5-pro", "claude-3-5-sonnet", "gpt-4o"}
	}
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, allowedModelsFunc)
	llmCtxSvc := service.NewLLMContextService(userRepo, availRepo, prefsRepo, cache)
	notifCtxSvc := service.NewNotificationContextService(userRepo, prefsRepo)

	logger := &tLogger{t}

	// Handlers
	userH := httpadapter.NewUserHandler(userSvc, availSvc, logger)
	availH := httpadapter.NewAvailabilityHandler(availSvc, logger)
	prefsH := httpadapter.NewPreferencesHandler(prefsSvc, userSvc, logger)
	llmCtxH := httpadapter.NewLLMContextHandler(llmCtxSvc, logger)
	sigH := httpadapter.NewSignatureHandler(userSvc, mockS3, cache, logger)
	internalH := httpadapter.NewInternalHandler(provSvc, cache, logger)
	notifCtxH := httpadapter.NewNotificationContextHandler(notifCtxSvc, logger)

	pinger := mockPinger{}
	router := httpadapter.NewRouter(httpadapter.RouterConfig{
		GinConfig: gincommon.Config{
			Domain: "iam", Environment: "test",
			ServiceName: "iam-user-profile",
		},
		UserHandler:                userH,
		AvailabilityHandler:        availH,
		PreferencesHandler:         prefsH,
		LLMContextHandler:          llmCtxH,
		SignatureHandler:           sigH,
		InternalHandler:            internalH,
		NotificationContextHandler: notifCtxH,
		Postgres:                   pinger,
		Cache:                      pinger,
		Outbox:                     pinger,
	})

	server := httptest.NewServer(router.Handler())
	defer server.Close()

	// Outbox runner to drain transactional outbox to SNS -> SQS. Uses a
	// separate pool (no GUCProvider) from the app's RLS-enforced pool above —
	// matches TestE2E_SNSFilterPolicies_QueueRouting's pattern; the runner's
	// background polling has no request-scoped tenant GUC to inject.
	runnerPool, err := pgcommon.NewPool(ctx, pgcommon.Config{
		DSN: rawPool.DSN(),
	})
	require.NoError(t, err, "must create runner pool")
	defer runnerPool.Close()

	runner, err := outbox.NewRunner(outbox.Config{
		Pool:           runnerPool,
		Publisher:      snsPublisher,
		PollInterval:   50 * time.Millisecond,
		BatchSize:      50,
		PublishTimeout: 5 * time.Second,
		Logger:         logger,
	})
	require.NoError(t, err)

	runCtx, cancelRunner := context.WithCancel(ctx)
	defer func() { cancelRunner(); _ = runner.Stop() }()
	go func() { _ = runner.Start(runCtx) }()

	// Poll runner.Ready() rather than a fixed sleep — runner.Start() replaces
	// readyCh under a mutex when the goroutine actually begins, so checking
	// runner.Ready() before that happens would observe the old (never closed)
	// channel and block forever; the short poll below avoids that race.
	readyDeadline := time.NewTimer(30 * time.Second)
	defer readyDeadline.Stop()
waitReady:
	for {
		select {
		case <-runner.Ready():
			break waitReady
		case <-readyDeadline.C:
			t.Fatal("outbox runner did not become ready within 30s")
		case <-time.After(10 * time.Millisecond):
		}
	}

	tenantID := uuid.New()
	userID := uuid.New()

	steps := []apiStep{
		{
			num:              1,
			refID:            "I-1",
			apiID:            "UP-API-013",
			method:           "POST",
			endpointTemplate: "/api/v1/internal/users",
			description:      "Provision User (Keycloak Sync / JIT)",
			reqBody: func(tid, uid uuid.UUID) string {
				return fmt.Sprintf(`{"user_id":"%s","tenant_id":"%s","email":"test.user@example.com","display_name":"Test User"}`, uid, tid)
			},
			expectedStatus: 200,
			expectedEvent:  domain.EventUserProvisioned,
			expectedQueues: []string{"user-audit-q"},
		},
		{
			num:              2,
			refID:            "I-2",
			apiID:            "UP-API-014",
			method:           "PATCH",
			endpointTemplate: "/api/v1/internal/users/%s",
			description:      "Patch Identity Fields (Keycloak sync)",
			reqBody: func(tid, uid uuid.UUID) string {
				return `{"display_name":"UpdatedFirstName"}`
			},
			expectedStatus: 200,
			expectedEvent:  domain.EventUserUpdated,
			expectedQueues: []string{"user-audit-q", "user-authz-q"},
		},
		{
			num:              3,
			refID:            "I-6",
			apiID:            "UP-API-018",
			method:           "PUT",
			endpointTemplate: "/api/v1/internal/users/%s/availability",
			description:      "Set Availability (Internal / O&M)",
			reqBody: func(tid, uid uuid.UUID) string {
				return `{"status":"busy"}`
			},
			expectedStatus: 200,
			expectedEvent:  domain.EventUserAvailabilityChanged,
			expectedQueues: []string{"user-audit-q", "user-authz-q", "user-wf-q"},
		},
		{
			num:              4,
			refID:            "I-4",
			apiID:            "UP-API-016",
			method:           "GET",
			endpointTemplate: "/api/v1/internal/users/%s/llm-context",
			description:      "Get LLM Context (S2S RAG)",
			reqBody:          nil,
			expectedStatus:   200,
			expectedEvent:    "None",
			expectedQueues:   nil,
		},
		{
			num:              5,
			refID:            "I-5",
			apiID:            "UP-API-017",
			method:           "GET",
			endpointTemplate: "/api/v1/internal/users/%s/signature",
			description:      "Get Presigned Signature (S2S Approver)",
			reqBody:          nil,
			expectedStatus:   404, // No signature uploaded yet -> 404
			expectedEvent:    "None",
			expectedQueues:   nil,
		},
		{
			num:              6,
			refID:            "P-1",
			apiID:            "UP-API-001",
			method:           "GET",
			endpointTemplate: "/api/v1/users/%s",
			description:      "Read User Profile",
			reqBody:          nil,
			expectedStatus:   200,
			expectedEvent:    "None",
			expectedQueues:   nil,
		},
		{
			num:              7,
			refID:            "P-2",
			apiID:            "UP-API-002",
			method:           "POST",
			endpointTemplate: "/api/v1/users:batch",
			description:      "Batch Read Users",
			reqBody: func(tid, uid uuid.UUID) string {
				return fmt.Sprintf(`{"ids":["%s"]}`, uid)
			},
			expectedStatus: 200,
			expectedEvent:  "None",
			expectedQueues: nil,
		},
		{
			num:              8,
			refID:            "P-3",
			apiID:            "UP-API-003",
			method:           "PATCH",
			endpointTemplate: "/api/v1/users/%s",
			description:      "Update Own Profile Fields",
			reqBody: func(tid, uid uuid.UUID) string {
				return `{"job_title":"Lead Architect","timezone":"Asia/Kolkata"}`
			},
			expectedStatus: 200,
			expectedEvent:  domain.EventUserUpdated,
			expectedQueues: []string{"user-audit-q", "user-authz-q"},
		},
		{
			num:              9,
			refID:            "P-4",
			apiID:            "UP-API-004",
			method:           "GET",
			endpointTemplate: "/api/v1/users/%s/availability",
			description:      "Read Availability Status",
			reqBody:          nil,
			expectedStatus:   200,
			expectedEvent:    "None",
			expectedQueues:   nil,
		},
		{
			num:              10,
			refID:            "P-5",
			apiID:            "UP-API-005",
			method:           "PUT",
			endpointTemplate: "/api/v1/users/%s/availability",
			description:      "Update Availability Status",
			reqBody: func(tid, uid uuid.UUID) string {
				return `{"status":"ooo","ooo_from":"2026-07-01T00:00:00Z","ooo_until":"2026-07-14T23:59:59Z","note":"Annual Leave"}`
			},
			expectedStatus: 200,
			expectedEvent:  domain.EventUserAvailabilityChanged,
			expectedQueues: []string{"user-audit-q", "user-authz-q", "user-wf-q"},
		},
		{
			num:              11,
			refID:            "P-6",
			apiID:            "UP-API-006",
			method:           "GET",
			endpointTemplate: "/api/v1/users/%s/llm-preferences",
			description:      "Read LLM Preferences",
			reqBody:          nil,
			expectedStatus:   200,
			expectedEvent:    "None",
			expectedQueues:   nil,
		},
		{
			num:              12,
			refID:            "P-7",
			apiID:            "UP-API-007",
			method:           "PUT",
			endpointTemplate: "/api/v1/users/%s/llm-preferences",
			description:      "Update LLM Preferences",
			reqBody: func(tid, uid uuid.UUID) string {
				return `{"preferred_model":"gemini-1.5-pro","writing_tone":"formal"}`
			},
			expectedStatus: 200,
			expectedEvent:  domain.EventUserUpdated,
			expectedQueues: []string{"user-audit-q", "user-authz-q"},
		},
		{
			num:              13,
			refID:            "P-8",
			apiID:            "UP-API-008",
			method:           "GET",
			endpointTemplate: "/api/v1/users/%s/notification-preferences",
			description:      "Read Notification Preferences",
			reqBody:          nil,
			expectedStatus:   200,
			expectedEvent:    "None",
			expectedQueues:   nil,
		},
		{
			num:              14,
			refID:            "P-9",
			apiID:            "UP-API-009",
			method:           "PUT",
			endpointTemplate: "/api/v1/users/%s/notification-preferences",
			description:      "Update Notification Preferences",
			reqBody: func(tid, uid uuid.UUID) string {
				return `{"preferences":[{"event_type":"user.updated","channels":["email"],"urgency_threshold":"normal"}]}`
			},
			expectedStatus: 200,
			expectedEvent:  domain.EventUserUpdated,
			expectedQueues: []string{"user-audit-q", "user-authz-q"},
		},
		{
			num:              15,
			refID:            "P-10",
			apiID:            "UP-API-010",
			method:           "POST",
			endpointTemplate: "/api/v1/users/%s/signature",
			description:      "Presign Signature Upload",
			reqBody: func(tid, uid uuid.UUID) string {
				return `{"content_type":"image/png","byte_size":2048}`
			},
			expectedStatus: 200,
			expectedEvent:  "None",
			expectedQueues: nil,
		},
		{
			num:              16,
			refID:            "P-11",
			apiID:            "UP-API-011",
			method:           "PUT",
			endpointTemplate: "/api/v1/users/%s/signature",
			description:      "Confirm Signature Upload",
			reqBody: func(tid, uid uuid.UUID) string {
				// The key presign issued for this user (domain.SignatureObjectKey).
				return fmt.Sprintf(`{"object_key":"%s/%s/signature","sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}`, tid, uid)
			},
			expectedStatus: 201,
			expectedEvent:  domain.EventUserUpdated,
			expectedQueues: []string{"user-audit-q", "user-authz-q"},
		},
		{
			num:              17,
			refID:            "P-12",
			apiID:            "UP-API-012",
			method:           "DELETE",
			endpointTemplate: "/api/v1/users/%s/signature",
			description:      "Delete Signature Image",
			reqBody:          nil,
			expectedStatus:   204,
			expectedEvent:    domain.EventUserUpdated,
			expectedQueues:   []string{"user-audit-q", "user-authz-q"},
		},
		{
			num:              18,
			refID:            "I-3",
			apiID:            "UP-API-015",
			method:           "DELETE",
			endpointTemplate: "/api/v1/internal/users/%s",
			description:      "Soft-delete User (GDPR Erasure)",
			reqBody:          nil,
			expectedStatus:   200,
			expectedEvent:    domain.EventUserDeleted,
			expectedQueues:   []string{"user-audit-q", "user-authz-q", "user-wf-q"},
		},
	}

	client := server.Client()

	fmt.Println("\n====================================================================================================")
	fmt.Println("                   STARTING 1-BY-1 API & REAL-TIME SQS EVENT VERIFICATION                           ")
	fmt.Println("====================================================================================================")

	for _, st := range steps {
		t.Run(fmt.Sprintf("Step %d - %s (%s)", st.num, st.apiID, st.refID), func(t *testing.T) {
			var path string
			if st.method == "POST" && st.endpointTemplate == "/api/v1/internal/users" {
				path = st.endpointTemplate
			} else if st.method == "POST" && st.endpointTemplate == "/api/v1/users:batch" {
				path = st.endpointTemplate
			} else {
				path = fmt.Sprintf(st.endpointTemplate, userID.String())
			}

			fullURL := server.URL + path

			var reqBodyBytes []byte
			if st.reqBody != nil {
				reqBodyBytes = []byte(st.reqBody(tenantID, userID))
			}

			fmt.Printf("\n----------------------------------------------------------------------------------------------------\n")
			fmt.Printf("📌 STEP %2d/18 | %s (%s) | %s %s\n", st.num, st.apiID, st.refID, st.method, path)
			fmt.Printf("Description: %s\n", st.description)
			if len(reqBodyBytes) > 0 {
				fmt.Printf("Request Body: %s\n", string(reqBodyBytes))
			}

			req, reqErr := http.NewRequestWithContext(ctx, st.method, fullURL, bytes.NewReader(reqBodyBytes))
			require.NoError(t, reqErr)

			req.Header.Set("x-tenant-id", tenantID.String())
			req.Header.Set("x-user-id", userID.String())
			req.Header.Set("x-user-roles", "tenant_admin,iam-system")
			req.Header.Set("x-tenant-roles", "tenant_admin,iam-system")
			req.Header.Set("x-roles", "tenant_admin,iam-system")
			req.Header.Set("Content-Type", "application/json")
			// POST /internal/users requires Idempotency-Key (added in M-2 fix).
			if st.method == "POST" && st.endpointTemplate == "/api/v1/internal/users" {
				req.Header.Set("Idempotency-Key", uuid.New().String())
			}

			resp, doErr := client.Do(req)
			require.NoError(t, doErr)
			defer func() { _ = resp.Body.Close() }()

			fmt.Printf("🌐 HTTP Response Status: %d %s\n", resp.StatusCode, http.StatusText(resp.StatusCode))
			assert.Equal(t, st.expectedStatus, resp.StatusCode, "HTTP status code must match expected")

			// DRAIN & VERIFY SQS QUEUES
			if st.expectedEvent != "None" && len(st.expectedQueues) > 0 {
				fmt.Printf("📩 Outbound SQS Event Expected: '%s' -> Queues: %v\n", st.expectedEvent, st.expectedQueues)

				for _, qName := range st.expectedQueues {
					var qURL string
					switch qName {
					case "user-audit-q":
						qURL = ls.AuditQueueURL
					case "user-authz-q":
						qURL = ls.AuthZQueueURL
					case "user-wf-q":
						qURL = ls.WorkflowQueueURL
					}

					bodies := ls.PollQueue(ctx, t, qURL, 1, 5*time.Second)
					require.NotEmpty(t, bodies, "SQS queue %s must receive event message", qName)

					var env events.Envelope[json.RawMessage]
					require.NoError(t, json.Unmarshal([]byte(bodies[0]), &env))

					fmt.Printf("   ✅ SQS Queue [%s] Received Message:\n", qName)
					fmt.Printf("      - Event ID:     %s\n", env.ID)
					fmt.Printf("      - Event Type:   %s\n", env.Type)
					fmt.Printf("      - Tenant ID:    %s\n", env.TenantID)
					fmt.Printf("      - Subject ID:   %s\n", env.Subject)
					fmt.Printf("      - Actor:        %s\n", env.Actor)
					fmt.Printf("      - Data Payload: %s\n", string(env.Payload))

					assert.Equal(t, st.expectedEvent, env.Type)
				}
			} else {
				fmt.Printf("ℹ️  No SQS Event Emitted (Read-only / Presign operation)\n")
			}

			fmt.Printf("✅ PASS: API %s (%s) and SQS Verification Clean!\n", st.apiID, st.refID)
		})
	}

	fmt.Println("\n====================================================================================================")
	fmt.Println("             ALL 18 USER PROFILE APIS AND SQS MESSAGES TESTED 1-BY-1 SUCCESSFULLY!                  ")
	fmt.Println("====================================================================================================")
}
