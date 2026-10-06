package fixtures

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Queue and DLQ names match the fan-out registry in api/asyncapi.yaml.
const (
	SNSTopicName           = "iam-user-events"
	AuditQueueName         = "user-audit-q"
	AuditDLQName           = "user-audit-q-dlq"
	AuthZQueueName         = "user-authz-q"
	AuthZDLQName           = "user-authz-q-dlq"
	WorkflowQueueName      = "user-wf-q"
	WorkflowDLQName        = "user-wf-q-dlq"
	DelegationCascadeQueue = "delegation-cascade-q" // GAP-DEL-3: UserStatusChanged{new_status:disabled} → DLG-D26
	DelegationCascadeDLQ   = "delegation-cascade-q-dlq"
)

// FlociSNSSQS holds a running floci container pre-configured with the
// iam-user-events SNS topic and the four fan-out SQS queues from the AsyncAPI spec,
// each with its DLQ and SNS subscription filter policy:
//
//	user-audit-q        — all event types (no filter)
//	user-authz-q        — UserUpdated, UserAvailabilityChanged, UserDeleted
//	user-wf-q           — UserAvailabilityChanged, UserDeleted
//	delegation-cascade-q — UserStatusChanged (GAP-DEL-3 / DLG-D26)
//
// Use NewFlociSNSSQS to construct; the container is terminated on t.Cleanup.
type FlociSNSSQS struct {
	Container   testcontainers.Container
	EndpointURL string
	Region      string
	SNSClient   *sns.Client
	SQSClient   *sqs.Client
	// TopicARN is the ARN of the pre-created iam-user-events SNS topic.
	TopicARN string
	// AuditQueueURL is the URL of user-audit-q (subscribed to all event types).
	AuditQueueURL string
	// AuthZQueueURL is the URL of user-authz-q (UserUpdated, UserAvailabilityChanged, UserDeleted).
	AuthZQueueURL string
	// WorkflowQueueURL is the URL of user-wf-q (UserAvailabilityChanged, UserDeleted).
	WorkflowQueueURL string
	// DelegationCascadeQueueURL is the URL of delegation-cascade-q (UserStatusChanged only).
	// Used by iam-delegation's cascade consumer (DLG-D26) to end active delegations
	// when a delegate's account is disabled.
	DelegationCascadeQueueURL string
}

// NewFlociSNSSQS starts a floci container with SNS+SQS enabled,
// creates the iam-user-events topic and the three fan-out queues with their DLQs,
// and subscribes each queue to the topic with RawMessageDelivery=true and the
// correct SNS filter policy from api/asyncapi.yaml.
func NewFlociSNSSQS(ctx context.Context, t *testing.T) *FlociSNSSQS {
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
		t.Fatalf("NewFlociSNSSQS: start container: %v", err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("NewFlociSNSSQS: host: %v", err)
	}
	mappedPort, err := container.MappedPort(ctx, "4566")
	if err != nil {
		t.Fatalf("NewFlociSNSSQS: port: %v", err)
	}
	endpointURL := fmt.Sprintf("http://%s:%s", host, mappedPort.Port())

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("ap-south-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
	)
	if err != nil {
		t.Fatalf("NewFlociSNSSQS: aws config: %v", err)
	}

	snsClient := sns.NewFromConfig(awsCfg, func(o *sns.Options) {
		o.BaseEndpoint = aws.String(endpointURL)
	})
	sqsClient := sqs.NewFromConfig(awsCfg, func(o *sqs.Options) {
		o.BaseEndpoint = aws.String(endpointURL)
	})

	// Create SNS topic.
	topicOut, err := snsClient.CreateTopic(ctx, &sns.CreateTopicInput{
		Name: aws.String(SNSTopicName),
	})
	if err != nil {
		t.Fatalf("NewFlociSNSSQS: CreateTopic: %v", err)
	}
	topicARN := aws.ToString(topicOut.TopicArn)

	ls := &FlociSNSSQS{
		Container:   container,
		EndpointURL: endpointURL,
		Region:      "ap-south-1",
		SNSClient:   snsClient,
		SQSClient:   sqsClient,
		TopicARN:    topicARN,
	}

	// Create each queue+DLQ pair and subscribe to the topic.
	type queueSpec struct {
		name        string
		dlqName     string
		filterTypes []string // nil = no filter (all events)
		dest        *string
	}
	specs := []queueSpec{
		{AuditQueueName, AuditDLQName, nil, &ls.AuditQueueURL},
		{AuthZQueueName, AuthZDLQName, []string{"UserUpdated", "UserAvailabilityChanged", "UserDeleted"}, &ls.AuthZQueueURL},
		{WorkflowQueueName, WorkflowDLQName, []string{"UserAvailabilityChanged", "UserDeleted"}, &ls.WorkflowQueueURL},
		// GAP-DEL-3: delegation-cascade-q receives the status transitions so
		// the delegation service can end active delegations when a delegate
		// is disabled (DLG-D26). Both types during the UserStatusChanged
		// cutover — mirrors scripts/init-floci.sh.
		{DelegationCascadeQueue, DelegationCascadeDLQ, []string{"UserUpdated", "UserStatusChanged"}, &ls.DelegationCascadeQueueURL},
	}
	for _, spec := range specs {
		*spec.dest = createQueueWithDLQAndSubscribe(ctx, t, snsClient, sqsClient, topicARN, spec.name, spec.dlqName, spec.filterTypes)
	}

	return ls
}

// createQueueWithDLQAndSubscribe creates a DLQ, then the main queue with a redrive
// policy pointing to it (maxReceiveCount=5), and subscribes the main queue to the
// SNS topic with RawMessageDelivery=true and the given filter policy.
// filterTypes nil means no filter (subscribe to all event types).
func createQueueWithDLQAndSubscribe(
	ctx context.Context, t *testing.T,
	snsClient *sns.Client, sqsClient *sqs.Client,
	topicARN, queueName, dlqName string,
	filterTypes []string,
) string {
	t.Helper()

	// Create DLQ first so we can reference its ARN in the main queue's redrive policy.
	dlqOut, err := sqsClient.CreateQueue(ctx, &sqs.CreateQueueInput{
		QueueName: aws.String(dlqName),
	})
	if err != nil {
		t.Fatalf("CreateQueue %s: %v", dlqName, err)
	}
	dlqAttr, err := sqsClient.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       dlqOut.QueueUrl,
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	if err != nil {
		t.Fatalf("GetQueueAttributes %s: %v", dlqName, err)
	}
	dlqARN := dlqAttr.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]

	redrivePolicy, _ := json.Marshal(map[string]string{
		"deadLetterTargetArn": dlqARN,
		"maxReceiveCount":     "5",
	})

	// Create main queue with redrive policy.
	queueOut, err := sqsClient.CreateQueue(ctx, &sqs.CreateQueueInput{
		QueueName: aws.String(queueName),
		Attributes: map[string]string{
			"RedrivePolicy": string(redrivePolicy),
		},
	})
	if err != nil {
		t.Fatalf("CreateQueue %s: %v", queueName, err)
	}
	queueURL := aws.ToString(queueOut.QueueUrl)

	queueAttr, err := sqsClient.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       aws.String(queueURL),
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	if err != nil {
		t.Fatalf("GetQueueAttributes %s: %v", queueName, err)
	}
	queueARN := queueAttr.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]

	// Build subscription attributes.
	subAttrs := map[string]string{"RawMessageDelivery": "true"}
	if len(filterTypes) > 0 {
		fp, _ := json.Marshal(map[string][]string{"EventType": filterTypes})
		subAttrs["FilterPolicy"] = string(fp)
	}

	_, err = snsClient.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn:   aws.String(topicARN),
		Protocol:   aws.String("sqs"),
		Endpoint:   aws.String(queueARN),
		Attributes: subAttrs,
	})
	if err != nil {
		t.Fatalf("Subscribe %s → %s: %v", queueName, SNSTopicName, err)
	}

	return queueURL
}

// DrainQueue receives and deletes all currently available messages from the given
// SQS queue URL, returning each message body. Uses short-poll (WaitTimeSeconds=0).
func (ls *FlociSNSSQS) DrainQueue(ctx context.Context, t *testing.T, queueURL string) []string {
	t.Helper()
	var bodies []string
	for {
		out, err := ls.SQSClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl:            aws.String(queueURL),
			MaxNumberOfMessages: 10,
			WaitTimeSeconds:     0,
		})
		if err != nil {
			t.Fatalf("DrainQueue: ReceiveMessage: %v", err)
		}
		if len(out.Messages) == 0 {
			break
		}
		for _, m := range out.Messages {
			bodies = append(bodies, aws.ToString(m.Body))
			if _, delErr := ls.SQSClient.DeleteMessage(ctx, &sqs.DeleteMessageInput{
				QueueUrl:      aws.String(queueURL),
				ReceiptHandle: m.ReceiptHandle,
			}); delErr != nil {
				t.Logf("DrainQueue: DeleteMessage warning: %v", delErr)
			}
		}
	}
	return bodies
}

// PollQueue polls the given SQS queue URL until at least minCount messages arrive
// or timeout is reached. Returns the collected message bodies.
func (ls *FlociSNSSQS) PollQueue(ctx context.Context, t *testing.T, queueURL string, minCount int, timeout time.Duration) []string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var bodies []string
	for time.Now().Before(deadline) {
		bodies = append(bodies, ls.DrainQueue(ctx, t, queueURL)...)
		if len(bodies) >= minCount {
			return bodies
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(bodies) < minCount {
		t.Errorf("PollQueue: got %d message(s), want at least %d after %s", len(bodies), minCount, timeout)
	}
	return bodies
}
