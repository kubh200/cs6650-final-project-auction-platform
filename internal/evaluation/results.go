package evaluation

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

type OperationRecord struct {
	RunID       string          `json:"run_id"`
	Scenario    string          `json:"scenario"`
	Operation   string          `json:"operation"`
	AuctionID   string          `json:"auction_id"`
	BidderID    string          `json:"bidder_id,omitempty"`
	AmountCents int64           `json:"amount_cents,omitempty"`
	StartedAt   time.Time       `json:"started_at"`
	CompletedAt time.Time       `json:"completed_at"`
	HTTPStatus  int             `json:"http_status"`
	EventID     string          `json:"event_id,omitempty"`
	ErrorCode   string          `json:"error_code,omitempty"`
	Error       string          `json:"error,omitempty"`
	Auction     *domain.Auction `json:"auction,omitempty"`
}

type Manifest struct {
	RunID         string    `json:"run_id"`
	Scenario      string    `json:"scenario"`
	BaseURL       string    `json:"base_url"`
	AuctionID     string    `json:"auction_id"`
	Clients       int       `json:"clients"`
	BidsPerClient int       `json:"bids_per_client"`
	StartedAt     time.Time `json:"started_at"`
}

func WriteJSON(path string, value any) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func ReadJSON(path string, destination any) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	return json.NewDecoder(file).Decode(destination)
}

func WriteJSONL(path string, records []OperationRecord) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			return err
		}
	}
	return nil
}

func ReadJSONL(path string) ([]OperationRecord, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var records []OperationRecord
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for line := 1; scanner.Scan(); line++ {
		var record OperationRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			return nil, fmt.Errorf("decode line %d: %w", line, err)
		}
		records = append(records, record)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return records, nil
}
