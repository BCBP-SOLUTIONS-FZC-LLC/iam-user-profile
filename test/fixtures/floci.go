package fixtures

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
)

// GlueRegistryName is the name of the Glue registry created in floci.
const GlueRegistryName = "iam-events"

// GlueEventSchemas lists the domain event schema names that must be registered
// in the Glue registry. Order matches domain.Event* constants.
var GlueEventSchemas = []string{
	"UserProvisioned",
	"UserUpdated",
	"UserStatusChanged",
	"UserAvailabilityChanged",
	"UserDeleted",
}

// FlociGlue holds a running floci container pre-populated with the
// iam-events Glue registry and one schema version per domain event type.
type FlociGlue struct {
	Container   testcontainers.Container
	EndpointURL string
	GlueClient  *glue.Client
}

// NewFlociGlue starts a floci container with the Glue service,
// creates the iam-events registry, and registers all five domain event schemas.
// The container is terminated automatically when t.Cleanup runs.
// Glue is included in floci's free tier — no Pro licence needed.
func NewFlociGlue(ctx context.Context, t *testing.T) *FlociGlue {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping e2e test — requires Docker (-short skips)")
	}

	req := testcontainers.ContainerRequest{
		Image:        "floci/floci:2.1.0-compat",
		ExposedPorts: []string{"4566/tcp"},
		WaitingFor: wait.ForLog("Ready.").
			WithOccurrence(1).
			WithStartupTimeout(90 * time.Second),
	}
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		t.Fatalf("NewFlociGlue: start container: %v", err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("NewFlociGlue: host: %v", err)
	}
	mappedPort, err := container.MappedPort(ctx, "4566")
	if err != nil {
		t.Fatalf("NewFlociGlue: port: %v", err)
	}
	endpointURL := fmt.Sprintf("http://%s:%s", host, mappedPort.Port())

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("ap-south-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
	)
	if err != nil {
		t.Fatalf("NewFlociGlue: aws config: %v", err)
	}
	glueClient := glue.NewFromConfig(awsCfg, func(o *glue.Options) {
		o.BaseEndpoint = aws.String(endpointURL)
	})

	ls := &FlociGlue{
		Container:   container,
		EndpointURL: endpointURL,
		GlueClient:  glueClient,
	}
	ls.createRegistryAndSchemas(ctx, t)
	return ls
}

func (ls *FlociGlue) createRegistryAndSchemas(ctx context.Context, t *testing.T) {
	t.Helper()

	if _, err := ls.GlueClient.CreateRegistry(ctx, &glue.CreateRegistryInput{
		RegistryName: aws.String(GlueRegistryName),
	}); err != nil {
		t.Fatalf("NewFlociGlue: CreateRegistry: %v", err)
	}

	// Minimal JSON Schema — content is irrelevant for encode/decode testing;
	// the schema version UUID embedded in the Glue header is what matters.
	// Register each schema's REAL embedded definition (the same file CI's
	// schema-gov register uploads) — GlueCodec resolves versions by
	// definition (GetSchemaByDefinition), so a placeholder definition would
	// never match and NewGlueCodec would fail, exactly as it should in prod.
	for _, name := range GlueEventSchemas {
		schemaDef := string(eventschema.ByEventType[name])
		if schemaDef == "" {
			t.Fatalf("NewFlociGlue: no embedded schema for %q", name)
		}
		if _, err := ls.GlueClient.CreateSchema(ctx, &glue.CreateSchemaInput{
			RegistryId: &gluetypes.RegistryId{
				RegistryName: aws.String(GlueRegistryName),
			},
			SchemaName:       aws.String(name),
			DataFormat:       gluetypes.DataFormatJson,
			Compatibility:    gluetypes.CompatibilityBackward,
			SchemaDefinition: aws.String(schemaDef),
		}); err != nil {
			t.Fatalf("NewFlociGlue: CreateSchema %q: %v", name, err)
		}
	}
}

// SchemaVersionID returns the Glue schema version UUID for the given schema
// name. Used in tests to verify that the UUID embedded in the Glue wire-format
// header matches the version registered in the registry.
func (ls *FlociGlue) SchemaVersionID(ctx context.Context, t *testing.T, schemaName string) string {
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
