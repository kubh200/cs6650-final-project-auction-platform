package store

import (
	"context"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/domain"
)

// Store is the persistence boundary for the API. The memory implementation is
// for local development. The production implementation must use atomic
// DynamoDB conditional writes for PlaceBid and Close.
type Store interface {
	Create(context.Context, domain.Auction) (domain.Auction, error)
	Get(context.Context, string) (domain.Auction, error)
	PlaceBid(context.Context, domain.BidCommand) (domain.BidOutcome, error)
	Close(context.Context, domain.CloseCommand) (domain.CloseOutcome, error)
}

// EventPublisher is intentionally separate from Store. The first production
// version will publish to SQS after a successful conditional write. The known
// crash gap and the future outbox option are documented in docs/infra-contract.md.
type EventPublisher interface {
	Publish(context.Context, domain.Event) error
}

type NoopPublisher struct{}

func (NoopPublisher) Publish(context.Context, domain.Event) error { return nil }
