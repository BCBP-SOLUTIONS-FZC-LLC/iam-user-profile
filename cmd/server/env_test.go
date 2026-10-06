package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDSNRequiresTLS(t *testing.T) {
	cases := map[string]bool{
		"postgres://u:p@db:5432/x?sslmode=require":       true,
		"postgresql://u:p@db:5432/x?sslmode=verify-full": true,
		"postgres://u:p@db:5432/x?sslmode=verify-ca":     true,
		"postgres://u:p@db:5432/x?sslmode=disable":       false,
		"postgres://u:p@db:5432/x?sslmode=prefer":        false,
		"postgres://u:p@db:5432/x":                       false, // pgx default "prefer"
		"host=db user=u dbname=x sslmode=require":        true,
		"host=db user=u dbname=x sslmode='verify-full'":  true,
		"host=db user=u dbname=x sslmode=allow":          false,
		"host=db user=u dbname=x":                        false,
	}
	for dsn, want := range cases {
		assert.Equal(t, want, dsnRequiresTLS(dsn), dsn)
	}
}

func TestValidateRequiredEnv_ProdRejectsPlaintextPostgres(t *testing.T) {
	setProdEnv(t)
	t.Setenv("SYSTEM_DATABASE_URL", "postgres://sys:p@db:5432/x?sslmode=disable")
	assert.Panics(t, func() { validateRequiredEnv("prod") })
}

func TestValidateRequiredEnv_ProdRequiresQueueURLs(t *testing.T) {
	setProdEnv(t)
	t.Setenv("DELEGATION_EVENTS_QUEUE_URL", "")
	assert.Panics(t, func() { validateRequiredEnv("prod") })
}

func TestValidateRequiredEnv_ProdPassesWhenComplete(t *testing.T) {
	setProdEnv(t)
	assert.NotPanics(t, func() { validateRequiredEnv("prod") })
}

func setProdEnv(t *testing.T) {
	t.Helper()
	for k, v := range map[string]string{
		"VALKEY_URL":                  "rediss://cache:6379",
		"S3_BUCKET":                   "b",
		"SNS_TOPIC_ARN":               "arn:aws:sns:x:1:t",
		"GLUE_REGISTRY_NAME":          "iam-events",
		"RAG_SERVICE_URL":             "https://rag",
		"SQS_QUEUE_URL":               "https://sqs/q",
		"DELEGATION_EVENTS_QUEUE_URL": "https://sqs/d",
		"DATABASE_URL":                "postgres://app:p@bouncer:6432/x?sslmode=require",
		"MIGRATION_DATABASE_URL":      "postgres://mig:p@db:5432/x?sslmode=verify-full",
		"SYSTEM_DATABASE_URL":         "postgres://sys:p@db:5432/x?sslmode=require",
		"PG_BOUNCER_MODE":             "true",
		"PG_SSLMODE":                  "",
	} {
		t.Setenv(k, v)
	}
}
