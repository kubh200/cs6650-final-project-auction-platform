package experiment

import (
	"context"
	"sync"
	"time"

	"github.com/kubh200/cs6650-final-project-auction-platform/internal/audit"
)

// QueryAuctions reads the audit items of many auctions with bounded
// parallelism.
func QueryAuctions(ctx context.Context, client audit.Querier, table string, auctionIDs []string) ([]audit.Item, error) {
	var (
		mu       sync.Mutex
		items    []audit.Item
		firstErr error
		wg       sync.WaitGroup
	)
	slots := make(chan struct{}, 16)
	for _, auctionID := range auctionIDs {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			found, err := audit.QueryAuction(ctx, client, table, auctionID)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			items = append(items, found...)
		}()
	}
	wg.Wait()
	return items, firstErr
}

// WaitForAudits polls until at least `expected` audit items exist across the
// auctions or the timeout passes, and returns the last read.
func WaitForAudits(ctx context.Context, client audit.Querier, table string, auctionIDs []string, expected int, timeout, poll time.Duration) ([]audit.Item, error) {
	deadline := time.Now().Add(timeout)
	for {
		items, err := QueryAuctions(ctx, client, table, auctionIDs)
		if err != nil {
			return nil, err
		}
		if len(items) >= expected || time.Now().After(deadline) {
			return items, nil
		}
		select {
		case <-ctx.Done():
			return items, ctx.Err()
		case <-time.After(poll):
		}
	}
}
