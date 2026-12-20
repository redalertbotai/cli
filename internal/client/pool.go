package client

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/redalertbotai/cli/internal/domain"
)

// WorkerPool submits and polls analysis batches concurrently. The number of
// batches in flight is bounded by the client Concurrency option. It is a thin
// wrapper over Client.RunBatches kept for callers that hold a pool value.
type WorkerPool struct {
	client   *Client
	progress chan<- int
}

// NewWorkerPool returns a pool that runs its batches through c. When progress
// is non-nil, the pool sends the number of completed batches after each one
// finishes. The caller owns progress and must keep receiving until Run returns;
// the pool never closes it.
func NewWorkerPool(c *Client, progress chan<- int) *WorkerPool {
	return &WorkerPool{client: c, progress: progress}
}

// Run submits every batch with meta and returns one BatchResult per input
// batch, ordered by BatchIndex. See Client.RunBatches for the semantics.
func (p *WorkerPool) Run(ctx context.Context, batches []domain.AnalysisBatch, meta RequestMeta) ([]domain.BatchResult, error) {
	return p.client.RunBatches(ctx, batches, meta, p.progress)
}

// RunBatches submits every batch with meta, polls each accepted analysis to a
// terminal state, and returns one BatchResult per input batch, ordered by
// BatchIndex.
//
// Each batch runs in its own goroutine under errgroup.WithContext with
// SetLimit(Concurrency). Submit is retried through doWithRetry; Poll retries its
// own status fetches. The first batch that fails with a non-retryable or
// exhausted error cancels the remaining work, and RunBatches returns that error
// with the batch index attached. It does not return until every goroutine has
// finished, so no goroutine outlives the call.
//
// When progress is non-nil, RunBatches sends the running count of completed
// batches after each success. The caller owns progress and must keep receiving
// until RunBatches returns; RunBatches never closes it.
func (c *Client) RunBatches(ctx context.Context, batches []domain.AnalysisBatch, meta RequestMeta, progress chan<- int) ([]domain.BatchResult, error) {
	results := make([]domain.BatchResult, len(batches))
	if len(batches) == 0 {
		return results, nil
	}

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(effectiveConcurrency(c.opts.Concurrency))

	var progressMu sync.Mutex
	done := 0

	for i, batch := range batches {
		g.Go(func() error {
			result, err := c.runBatch(gctx, batch, meta)
			if err != nil {
				return fmt.Errorf("batch %d: %w", batch.Index, err)
			}
			results[i] = result

			if progress != nil {
				progressMu.Lock()
				defer progressMu.Unlock()
				done++
				select {
				case progress <- done:
				case <-gctx.Done():
					return fmt.Errorf("batch %d: progress: %w", batch.Index, gctx.Err())
				}
			}
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	sort.SliceStable(results, func(a, b int) bool {
		return results[a].BatchIndex < results[b].BatchIndex
	})
	return results, nil
}

// runBatch submits one batch and polls it to a terminal state. The returned
// result has BatchIndex set to batch.Index.
func (c *Client) runBatch(ctx context.Context, batch domain.AnalysisBatch, meta RequestMeta) (domain.BatchResult, error) {
	// The payload is serialized, size-checked and compressed once here; every
	// retry attempt reuses the same buffer.
	payload, err := c.encodePayload(batch, meta)
	if err != nil {
		return domain.BatchResult{}, fmt.Errorf("submit: submit analysis batch %d: %w", batch.Index, err)
	}

	var ack domain.SubmissionAck
	err = c.doWithRetry(ctx, func() error {
		var submitErr error
		ack, submitErr = c.submitPrepared(ctx, batch.Index, payload)
		return submitErr
	})
	if err != nil {
		return domain.BatchResult{}, fmt.Errorf("submit: %w", err)
	}

	result, err := c.Poll(ctx, ack)
	if err != nil {
		return domain.BatchResult{}, err
	}
	result.BatchIndex = batch.Index
	return result, nil
}
