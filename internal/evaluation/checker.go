package evaluation

import (
	"fmt"
	"net/http"
	"sort"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

type AuditRecord struct {
	EventID     string `json:"event_id"`
	EventType   string `json:"event_type"`
	AuctionID   string `json:"auction_id"`
	BidderID    string `json:"bidder_id,omitempty"`
	AmountCents int64  `json:"amount_cents,omitempty"`
}

type CheckReport struct {
	Passed             bool     `json:"passed"`
	AuctionID          string   `json:"auction_id"`
	AcceptedBidCount   int      `json:"accepted_bid_count"`
	RejectedBidCount   int      `json:"rejected_bid_count"`
	ExpectedEventCount int      `json:"expected_event_count"`
	AuditEventCount    int      `json:"audit_event_count,omitempty"`
	AuditChecked       bool     `json:"audit_checked"`
	FinalPriceCents    int64    `json:"final_price_cents"`
	FinalWinnerID      string   `json:"final_winner_id,omitempty"`
	Errors             []string `json:"errors,omitempty"`
}

// Check reconciles client-observed 2xx responses, the strongly read final
// auction, and (when auditChecked is true) durable worker audit records.
func Check(records []OperationRecord, final domain.Auction, audits []AuditRecord, auditChecked bool) CheckReport {
	report := CheckReport{
		AuctionID:       final.ID,
		AuditChecked:    auditChecked,
		AuditEventCount: len(audits),
		FinalPriceCents: final.CurrentPriceCents,
		FinalWinnerID:   final.CurrentWinnerID,
	}

	var create *OperationRecord
	var closeVersion int64
	var accepted []OperationRecord
	expectedEvents := make(map[string]OperationRecord)
	for index := range records {
		record := records[index]
		if record.AuctionID != final.ID {
			continue
		}
		switch record.Operation {
		case "create":
			if record.HTTPStatus == http.StatusCreated && record.Auction != nil {
				copy := record
				create = &copy
			}
		case "bid":
			if record.HTTPStatus == http.StatusOK {
				report.AcceptedBidCount++
				accepted = append(accepted, record)
				if record.EventID == "" {
					report.Errors = append(report.Errors, fmt.Sprintf("accepted bid %d has no X-Event-ID", record.AmountCents))
				} else {
					expectedEvents[record.EventID] = record
				}
			} else {
				report.RejectedBidCount++
				if record.HTTPStatus != http.StatusConflict || (record.ErrorCode != "bid_too_low" && record.ErrorCode != "auction_closed") {
					report.Errors = append(report.Errors, fmt.Sprintf("bid amount=%d returned unexpected status=%d code=%q error=%q", record.AmountCents, record.HTTPStatus, record.ErrorCode, record.Error))
				}
			}
		case "close":
			if record.HTTPStatus == http.StatusOK && record.Auction != nil && record.EventID != "" {
				closeVersion = record.Auction.Version
				expectedEvents[record.EventID] = record
			}
		case "post_close_bid":
			if record.HTTPStatus != http.StatusConflict || record.ErrorCode != "auction_closed" {
				report.Errors = append(report.Errors, fmt.Sprintf("post-close bid returned status=%d code=%q", record.HTTPStatus, record.ErrorCode))
			}
		}
	}
	report.ExpectedEventCount = len(expectedEvents)

	if create == nil {
		report.Errors = append(report.Errors, "missing successful create record")
	}
	if final.Status != domain.StatusClosed {
		report.Errors = append(report.Errors, fmt.Sprintf("final status=%s, want CLOSED", final.Status))
	}
	if closeVersion == 0 {
		report.Errors = append(report.Errors, "missing successful close record with X-Event-ID")
	} else if final.Version != closeVersion {
		report.Errors = append(report.Errors, fmt.Sprintf("final version=%d, close version=%d", final.Version, closeVersion))
	}

	sort.Slice(accepted, func(i, j int) bool {
		if accepted[i].Auction == nil {
			return false
		}
		if accepted[j].Auction == nil {
			return true
		}
		return accepted[i].Auction.Version < accepted[j].Auction.Version
	})
	for index, record := range accepted {
		if record.Auction == nil {
			report.Errors = append(report.Errors, fmt.Sprintf("accepted bid %d has no auction response", record.AmountCents))
			continue
		}
		if record.Auction.CurrentPriceCents != record.AmountCents || record.Auction.CurrentWinnerID != record.BidderID {
			report.Errors = append(report.Errors, fmt.Sprintf("accepted bid response mismatch at version %d", record.Auction.Version))
		}
		if index > 0 {
			previous := accepted[index-1]
			if previous.Auction != nil && record.Auction.Version <= previous.Auction.Version {
				report.Errors = append(report.Errors, "accepted bid versions are not strictly increasing")
			}
			if previous.Auction != nil && record.AmountCents <= previous.AmountCents {
				report.Errors = append(report.Errors, "accepted bid prices are not strictly increasing by commit version")
			}
		}
		if closeVersion > 0 && record.Auction.Version >= closeVersion {
			report.Errors = append(report.Errors, fmt.Sprintf("bid version %d was accepted at or after close version %d", record.Auction.Version, closeVersion))
		}
	}

	expectedPrice := int64(0)
	expectedWinner := ""
	if create != nil {
		expectedPrice = create.Auction.CurrentPriceCents
	}
	if len(accepted) > 0 {
		latest := accepted[len(accepted)-1]
		if latest.Auction != nil {
			expectedPrice = latest.AmountCents
			expectedWinner = latest.BidderID
		}
	}
	if final.CurrentPriceCents != expectedPrice {
		report.Errors = append(report.Errors, fmt.Sprintf("final price=%d, expected=%d from accepted responses", final.CurrentPriceCents, expectedPrice))
	}
	if final.CurrentWinnerID != expectedWinner {
		report.Errors = append(report.Errors, fmt.Sprintf("final winner=%q, expected=%q", final.CurrentWinnerID, expectedWinner))
	}

	if auditChecked {
		auditByID := make(map[string]AuditRecord, len(audits))
		for _, audit := range audits {
			if _, duplicate := auditByID[audit.EventID]; duplicate {
				report.Errors = append(report.Errors, "duplicate audit event_id "+audit.EventID)
			}
			auditByID[audit.EventID] = audit
		}
		for eventID, record := range expectedEvents {
			audit, exists := auditByID[eventID]
			if !exists {
				report.Errors = append(report.Errors, "missing audit event "+eventID)
				continue
			}
			if record.Operation == "bid" {
				if audit.EventType != "BidAccepted" || audit.AmountCents != record.AmountCents || audit.BidderID != record.BidderID {
					report.Errors = append(report.Errors, "audit payload mismatch for "+eventID)
				}
			} else if record.Operation == "close" && audit.EventType != "AuctionClosed" {
				report.Errors = append(report.Errors, "close audit type mismatch for "+eventID)
			}
		}
		for eventID := range auditByID {
			if _, expected := expectedEvents[eventID]; !expected {
				report.Errors = append(report.Errors, "unexpected audit event "+eventID)
			}
		}
	}

	report.Passed = len(report.Errors) == 0
	return report
}
