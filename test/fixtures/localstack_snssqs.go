package fixtures

import (
	"context"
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

const (
	// SNSTopicName is the SNS topic created in LocalStack for E2E pipeline tests.
	SNSTopicName = "iam-user-events"
	// SQSQueueName is the SQS queue subscribed to SNSTopicName.
	SQSQueueName = "iam-user-events-e2e"
)

// LocalStackSNSSQS holds a running LocalStack container pre-configured with an
// SNS topic and an SQS queue subscribed to it (RawMessageDelivery=true).
// Use NewLocalStackSNSSQS to construct; the container is terminated on t.Cleanup.
type LocalStackSNSSQS struct {
	Container   testcontainers.Container
	EndpointURL string
	SNSClient   *sns.Client
	SQSClient   *sqs.Client
	// TopicARN is the ARN of the pre-created iam-user-events SNS topic.
	TopicARN string
	// QueueURL is the URL of the pre-created SQS queue subscribed to TopicARN.
	QueueURL string
}

// NewLocalStackSNSSQS starts a LocalStack 3 container with SNS+SQS enabled,
// creates the iam-user-events topic and iam-user-events-e2e queue, and subscribes
// the queue to the topic with RawMessageDelivery=true so SQS message bodies are
// the raw envelope JSON (not wrapped in an SNS notification envelope).
func NewLocalStackSNSSQS(ctx context.Context, t *testing.T) *LocalStackSNSSQS {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping e2e test — requires Docker (-short skips)")
	}

	req := testcontainers.ContainerRequest{
		Image:        "localstack/localstack:3",
		ExposedPorts: []string{"4566/tcp"},
		Env:          map[string]string{"SERVICES": "sns,sqs"},
		WaitingFor: wait.ForLog("Ready.").
			WithOccurrence(1).
			WithStartupTimeout(90 * time.Second),
	}
	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          true,
	})
	if err != nil {
		t.Fatalf("NewLocalStackSNSSQS: start container: %v", err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("NewLocalStackSNSSQS: host: %v", err)
	}
	mappedPort, err := container.MappedPort(ctx, "4566")
	if err != nil {
		t.Fatalf("NewLocalStackSNSSQS: port: %v", err)
	}
	endpointURL := fmt.Sprintf("http://%s:%s", host, mappedPort.Port())

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
	)
	if err != nil {
		t.Fatalf("NewLocalStackSNSSQS: aws config: %v", err)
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
		t.Fatalf("NewLocalStackSNSSQS: CreateTopic: %v", err)
	}
	topicARN := aws.ToString(topicOut.TopicArn)

	// Create SQS queue.
	queueOut, err := sqsClient.CreateQueue(ctx, &sqs.CreateQueueInput{
		QueueName: aws.String(SQSQueueName),
	})
	if err != nil {
		t.Fatalf("NewLocalStackSNSSQS: CreateQueue: %v", err)
	}
	queueURL := aws.ToString(queueOut.QueueUrl)

	// Resolve queue ARN from its attributes for the SNS subscription endpoint.
	attrOut, err := sqsClient.GetQueueAttributes(ctx, &sqs.GetQueueAttributesInput{
		QueueUrl:       aws.String(queueURL),
		AttributeNames: []sqstypes.QueueAttributeName{sqstypes.QueueAttributeNameQueueArn},
	})
	if err != nil {
		t.Fatalf("NewLocalStackSNSSQS: GetQueueAttributes: %v", err)
	}
	queueARN := attrOut.Attributes[string(sqstypes.QueueAttributeNameQueueArn)]

	// Subscribe the queue to the topic. RawMessageDelivery=true so SQS message
	// bodies are the envelope JSON directly, not wrapped in an SNS envelope.
	_, err = snsClient.Subscribe(ctx, &sns.SubscribeInput{
		TopicArn:   aws.String(topicARN),
		Protocol:   aws.String("sqs"),
		Endpoint:   aws.String(queueARN),
		Attributes: map[string]string{"RawMessageDelivery": "true"},
	})
	if err != nil {
		t.Fatalf("NewLocalStackSNSSQS: Subscribe: %v", err)
	}

	return &LocalStackSNSSQS{
		Container:   container,
		EndpointURL: endpointURL,
		SNSClient:   snsClient,
		SQSClient:   sqsClient,
		TopicARN:    topicARN,
		QueueURL:    queueURL,
	}
}

// DrainQueue receives and deletes all currently available messages from the SQS
// queue, returning each message body. Uses short-poll (WaitTimeSeconds=0) so it
// returns immediately when no messages are left.
func (ls *LocalStackSNSSQS) DrainQueue(ctx context.Context, t *testing.T) []string {
	t.Helper()
	var bodies []string
	for {
		out, err := ls.SQSClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl:            aws.String(ls.QueueURL),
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
				QueueUrl:      aws.String(ls.QueueURL),
				ReceiptHandle: m.ReceiptHandle,
			}); delErr != nil {
				t.Logf("DrainQueue: DeleteMessage warning: %v", delErr)
			}
		}
	}
	return bodies
}

// PollQueue polls the SQS queue until at least minCount messages arrive or
// timeout is reached. Returns the collected message bodies.
func (ls *LocalStackSNSSQS) PollQueue(ctx context.Context, t *testing.T, minCount int, timeout time.Duration) []string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var bodies []string
	for time.Now().Before(deadline) {
		bodies = append(bodies, ls.DrainQueue(ctx, t)...)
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
