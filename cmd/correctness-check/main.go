// Command correctness-check reconciles E1 client logs, the live final auction
// state, and DynamoDB audit items produced by the SQS worker.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	awsdynamodb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
	"github.com/kubh200/cs6650-final-project-auction-platform/internal/evaluation"
)

type auditItem struct {
	SK          string `dynamodbav:"SK"`
	EventID     string `dynamodbav:"event_id"`
	EventType   string `dynamodbav:"event_type"`
	Type        string `dynamodbav:"type"`
	AuctionID   string `dynamodbav:"auction_id"`
	BidderID    string `dynamodbav:"bidder_id"`
	AmountCents int64  `dynamodbav:"amount_cents"`
}

func main() {
	resultsDir := flag.String("results-dir", "", "E1 run directory containing manifest.json and client-operations.jsonl")
	baseURL := flag.String("base-url", "", "override API base URL from manifest")
	tableName := flag.String("table", os.Getenv("AUCTIONS_TABLE"), "DynamoDB table containing audit records")
	region := flag.String("region", envOrDefault("AWS_REGION", "us-west-2"), "AWS region")
	skipAudit := flag.Bool("skip-audit", false, "check client responses and final state without DynamoDB audit records")
	auditTimeout := flag.Duration("audit-timeout", 30*time.Second, "maximum wait for SQS worker audit records")
	flag.Parse()

	if *resultsDir == "" {
		fatalf("-results-dir is required")
	}
	var manifest evaluation.Manifest
	if err := evaluation.ReadJSON(filepath.Join(*resultsDir, "manifest.json"), &manifest); err != nil {
		fatalf("read manifest: %v", err)
	}
	records, err := evaluation.ReadJSONL(filepath.Join(*resultsDir, "client-operations.jsonl"))
	if err != nil {
		fatalf("read client operations: %v", err)
	}
	if *baseURL == "" {
		*baseURL = manifest.BaseURL
	}

	final, err := getFinalAuction(*baseURL, manifest.AuctionID)
	if err != nil {
		fatalf("read final auction: %v", err)
	}

	var audits []evaluation.AuditRecord
	if !*skipAudit {
		if *tableName == "" {
			fatalf("-table or AUCTIONS_TABLE is required unless -skip-audit is used")
		}
		cfg, err := awsconfig.LoadDefaultConfig(context.Background(), awsconfig.WithRegion(*region))
		if err != nil {
			fatalf("load AWS configuration: %v", err)
		}
		audits, err = waitForAudits(context.Background(), awsdynamodb.NewFromConfig(cfg), *tableName, manifest.AuctionID, expectedEventCount(records), *auditTimeout)
		if err != nil {
			fatalf("read audit records: %v", err)
		}
	}

	report := evaluation.Check(records, final, audits, !*skipAudit)
	reportPath := filepath.Join(*resultsDir, "correctness-report.json")
	if err := evaluation.WriteJSON(reportPath, report); err != nil {
		fatalf("write report: %v", err)
	}
	encoded, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(encoded))
	if !report.Passed {
		os.Exit(1)
	}
}

func getFinalAuction(baseURL, auctionID string) (domain.Auction, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Get(baseURL + "/auctions/" + auctionID)
	if err != nil {
		return domain.Auction{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return domain.Auction{}, err
	}
	if response.StatusCode != http.StatusOK {
		return domain.Auction{}, fmt.Errorf("status=%d body=%s", response.StatusCode, body)
	}
	var auction domain.Auction
	if err := json.Unmarshal(body, &auction); err != nil {
		return domain.Auction{}, err
	}
	return auction, nil
}

func waitForAudits(ctx context.Context, client *awsdynamodb.Client, tableName, auctionID string, expected int, timeout time.Duration) ([]evaluation.AuditRecord, error) {
	deadline := time.Now().Add(timeout)
	for {
		records, err := queryAudits(ctx, client, tableName, auctionID)
		if err != nil {
			return nil, err
		}
		if len(records) >= expected || !time.Now().Before(deadline) {
			return records, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}

func queryAudits(ctx context.Context, client *awsdynamodb.Client, tableName, auctionID string) ([]evaluation.AuditRecord, error) {
	input := &awsdynamodb.QueryInput{
		TableName:              aws.String(tableName),
		ConsistentRead:         aws.Bool(true),
		KeyConditionExpression: aws.String("PK = :pk"),
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":pk": &types.AttributeValueMemberS{Value: "AUCTION#" + auctionID},
		},
	}
	var records []evaluation.AuditRecord
	for {
		output, err := client.Query(ctx, input)
		if err != nil {
			return nil, err
		}
		for _, item := range output.Items {
			var stored auditItem
			if err := attributevalue.UnmarshalMap(item, &stored); err != nil {
				return nil, fmt.Errorf("decode audit item: %w", err)
			}
			// META is the auction state. Audit workers may use the proposal's
			// BID# prefix or the generalized EVENT# prefix; event_id is the
			// stable reconciliation key in either representation.
			if stored.SK == "META" || stored.EventID == "" {
				continue
			}
			eventType := stored.EventType
			if eventType == "" {
				eventType = stored.Type
			}
			records = append(records, evaluation.AuditRecord{
				EventID:     stored.EventID,
				EventType:   eventType,
				AuctionID:   stored.AuctionID,
				BidderID:    stored.BidderID,
				AmountCents: stored.AmountCents,
			})
		}
		if len(output.LastEvaluatedKey) == 0 {
			break
		}
		input.ExclusiveStartKey = output.LastEvaluatedKey
	}
	return records, nil
}

func expectedEventCount(records []evaluation.OperationRecord) int {
	events := make(map[string]struct{})
	for _, record := range records {
		if record.EventID != "" && record.HTTPStatus >= 200 && record.HTTPStatus < 300 {
			events[record.EventID] = struct{}{}
		}
	}
	return len(events)
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func fatalf(format string, arguments ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", arguments...)
	os.Exit(1)
}
