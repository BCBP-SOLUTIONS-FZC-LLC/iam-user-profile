package fixtures

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// GlueRegistryName is the name of the Glue registry created in LocalStack.
const GlueRegistryName = "iam-events"

// GlueEventSchemas lists the domain event schema names that must be registered
// in the Glue registry. Order matches domain.Event* constants.
var GlueEventSchemas = []string{
	"user.provisioned",
	"user.updated",
	"user.availability.changed",
	"user.deleted",
}

// LocalStackGlue holds a running LocalStack container pre-populated with the
// iam-events Glue registry and one schema version per domain event type.
type LocalStackGlue struct {
	Container   testcontainers.Container
	EndpointURL string
	GlueClient  *glue.Client
}

// NewLocalStackGlue starts a LocalStack 3 container with the Glue service,
// creates the iam-events registry, and registers all four domain event schemas.
// The container is terminated automatically when t.Cleanup runs.
func NewLocalStackGlue(ctx context.Context, t *testing.T) *LocalStackGlue {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping e2e test — requires Docker (-short skips)")
	}

	req := testcontainers.ContainerRequest{
		Image:        "localstack/localstack:3",
		ExposedPorts: []string{"4566/tcp"},
		Env:          map[string]string{"SERVICES": "glue"},
		WaitingFor: wait.ForLog("Ready.").
			WithOccurrence(1).
			WithStartupTimeout(90 * time.Second),
	}
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		t.Fatalf("NewLocalStackGlue: start container: %v", err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("NewLocalStackGlue: host: %v", err)
	}
	mappedPort, err := container.MappedPort(ctx, "4566")
	if err != nil {
		t.Fatalf("NewLocalStackGlue: port: %v", err)
	}
	endpointURL := fmt.Sprintf("http://%s:%s", host, mappedPort.Port())

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
	)
	if err != nil {
		t.Fatalf("NewLocalStackGlue: aws config: %v", err)
	}
	glueClient := glue.NewFromConfig(awsCfg, func(o *glue.Options) {
		o.BaseEndpoint = aws.String(endpointURL)
	})

	ls := &LocalStackGlue{
		Container:   container,
		EndpointURL: endpointURL,
		GlueClient:  glueClient,
	}
	ls.createRegistryAndSchemas(ctx, t)
	return ls
}

func (ls *LocalStackGlue) createRegistryAndSchemas(ctx context.Context, t *testing.T) {
	t.Helper()

	if _, err := ls.GlueClient.CreateRegistry(ctx, &glue.CreateRegistryInput{
		RegistryName: aws.String(GlueRegistryName),
	}); err != nil {
		// Glue is a LocalStack Pro feature. Skip gracefully in community edition.
		if isLocalStackProRequired(err) {
			t.Skipf("skipping: Glue API not available in LocalStack community edition (%v)", err)
		}
		t.Fatalf("NewLocalStackGlue: CreateRegistry: %v", err)
	}

	// Minimal JSON Schema — content is irrelevant for encode/decode testing;
	// the schema version UUID embedded in the Glue header is what matters.
	const schemaDef = `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`
	for _, name := range GlueEventSchemas {
		if _, err := ls.GlueClient.CreateSchema(ctx, &glue.CreateSchemaInput{
			RegistryId: &gluetypes.RegistryId{
				RegistryName: aws.String(GlueRegistryName),
			},
			SchemaName:       aws.String(name),
			DataFormat:       gluetypes.DataFormatJson,
			Compatibility:    gluetypes.CompatibilityNone,
			SchemaDefinition: aws.String(schemaDef),
		}); err != nil {
			t.Fatalf("NewLocalStackGlue: CreateSchema %q: %v", name, err)
		}
	}
}

// SchemaVersionID returns the Glue schema version UUID for the given schema
// name. Used in tests to verify that the UUID embedded in the Glue wire-format
// header matches the version registered in the registry.
func (ls *LocalStackGlue) SchemaVersionID(ctx context.Context, t *testing.T, schemaName string) string {
	t.Helper()
	out, err := ls.GlueClient.GetSchemaVersion(ctx, &glue.GetSchemaVersionInput{
		SchemaId: &gluetypes.SchemaId{
			SchemaName:   aws.String(schemaName),
			RegistryName: aws.String(GlueRegistryName),
		},
		SchemaVersionNumber: &gluetypes.SchemaVersionNumber{
			LatestVersion: true,
		},
	})
	if err != nil {
		t.Fatalf("SchemaVersionID %q: %v", schemaName, err)
	}
	return aws.ToString(out.SchemaVersionId)
}

// isLocalStackProRequired returns true when err indicates a LocalStack Pro-only feature
// (HTTP 501 with "not yet implemented or pro feature" in the error message).
func isLocalStackProRequired(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "501") || strings.Contains(msg, "pro feature") || strings.Contains(msg, "not yet implemented")
}
