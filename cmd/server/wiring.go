package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/glue"

	eventbusadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
)

func eventschemaByType() map[string][]byte {
	return eventschema.ByEventType
}

// buildGlueCodec returns a GlueCodec pre-fetching schemaNames from
// registryName (refreshed every 5 minutes), or platform-events' NoopCodec
// (plain JSON) when registryName is empty.
func buildGlueCodec(ctx context.Context, glueClient *glue.Client, registryName string, schemaNames []string, log port.Logger) (events.Codec, error) {
	if registryName == "" {
		return events.NoopCodec{}, nil
	}
	gc, err := eventbusadapter.NewGlueCodec(ctx, glueClient, registryName, schemaNames)
	if err != nil {
		return nil, err
	}
	gc.WithLogger(log)
	gc.StartRefresher(ctx, 5*time.Minute)
	return gc, nil
}

// buildSNSPublisher constructs the SNS publisher from platform-events
// config.LoadSNS (TopicARN / AWS_REGION / AWS_ENDPOINT_URL). An empty
// TopicARN yields a noop publisher (dev/test).
func buildSNSPublisher(codec events.Codec, log port.Logger) (events.Publisher, error) {
	snsEnv := eventcfg.LoadSNS()
	if snsEnv.TopicARN == "" {
		return noopPublisher{}, nil
	}
	return events.NewSNSPublisher(eventcfg.SNSConfigFromEnv(snsEnv, log), events.WithCodec(codec))
}

type noopPublisher struct{}

func (noopPublisher) Publish(context.Context, events.Envelope[json.RawMessage]) error { return nil }
func (noopPublisher) PublishBatch(context.Context, []events.Envelope[json.RawMessage]) error {
	return nil
}
