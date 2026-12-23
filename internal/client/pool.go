package client

import (
	"context"
	"errors"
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
// terminal state, and returns the results of the batches that completed,
// ordered by BatchIndex.
//
// Each batch runs in its own goroutine under errgroup.WithContext with
// SetLimit(Concurrency). Submit is retried through doWithRetry; Poll retries its
// own status fetches. A batch failure does not cancel the other batches: every
// batch reaches an outcome and completed results are preserved. When one or more
// batches fail, RunBatches returns the completed results (or nil if none
// completed) together with a *domain.BatchRunError carrying one BatchFailure
// per failed batch. It does not return until every goroutine has finished, so
// no goroutine outlives the call.
//
// When progress is non-nil, RunBatches sends the running count of completed
// batches after each success. The caller owns progress and must keep receiving
// until RunBatches returns; RunBatches never closes it.
func (c *Client) RunBatches(ctx context.Context, batches []domain.AnalysisBatch, meta RequestMeta, progress chan<- int) ([]domain.BatchResult, error) {
	results := make([]domain.BatchResult, len(batches))
	if len(batches) == 0 {
		return results, nil
	}

	type outcome struct {
		result  domain.BatchResult
		failure domain.BatchFailure
		cause   error
		failed  bool
	}
	outcomes := make([]outcome, len(batches))

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(effectiveConcurrency(c.opts.Concurrency))

	var progressMu sync.Mutex
	done := 0

	for i, batch := range batches {
		g.Go(func() error {
			result, uuid, err := c.runBatch(gctx, batch, meta)
			if err != nil {
				outcomes[i] = outcome{
					failure: batchFailure(batch.Index, uuid, err),
					cause:   fmt.Errorf("batch %d: %w", batch.Index, err),
					failed:  true,
				}
				return nil
			}
			outcomes[i] = outcome{result: result}

			if progress != nil {
				progressMu.Lock()
				defer progressMu.Unlock()
				done++
				select {
				case progress <- done:
				case <-gctx.Done():
					// Progress is best effort; the batch itself already completed.
				}
			}
			return nil
		})
	}

	_ = g.Wait()

	completed := make([]domain.BatchResult, 0, len(batches))
	type failureEntry struct {
		failure domain.BatchFailure
		cause   error
	}
	var failures []failureEntry
	for _, o := range outcomes {
		if o.failed {
			failures = append(failures, failureEntry{failure: o.failure, cause: o.cause})
			continue
		}
		completed = append(completed, o.result)
	}
	sort.SliceStable(completed, func(a, b int) bool {
		return completed[a].BatchIndex < completed[b].BatchIndex
	})
	if len(failures) == 0 {
		return completed, nil
	}

	sort.SliceStable(failures, func(a, b int) bool {
		return failures[a].failure.BatchIndex < failures[b].failure.BatchIndex
	})
	failureList := make([]domain.BatchFailure, 0, len(failures))
	causes := make([]error, 0, len(failures))
	for _, f := range failures {
		failureList = append(failureList, f.failure)
		causes = append(causes, f.cause)
	}
	runErr := domain.NewBatchRunError(failureList, causes)
	if len(completed) == 0 {
		return nil, runErr
	}
	return completed, runErr
}

// runBatch submits one batch and polls it to a terminal state. The returned
// result has BatchIndex set to batch.Index; uuid is the accepted analysis UUID
// when submission succeeded, so failures can still be linked to the analysis.
func (c *Client) runBatch(ctx context.Context, batch domain.AnalysisBatch, meta RequestMeta) (domain.BatchResult, string, error) {
	// The payload is serialized, size-checked and compressed once here; every
	// retry attempt reuses the same buffer.
	payload, err := c.encodePayload(batch, meta)
	if err != nil {
		return domain.BatchResult{}, "", fmt.Errorf("submit: submit analysis batch %d: %w", batch.Index, err)
	}

	var ack domain.SubmissionAck
	err = c.doWithRetry(ctx, func() error {
		var submitErr error
		ack, submitErr = c.submitPrepared(ctx, batch.Index, payload)
		return submitErr
	})
	if err != nil {
		return domain.BatchResult{}, "", fmt.Errorf("submit: %w", err)
	}

	result, err := c.Poll(ctx, ack)
	if err != nil {
		return domain.BatchResult{}, ack.AnalysisUUID, err
	}
	result.BatchIndex = batch.Index
	return result, ack.AnalysisUUID, nil
}

// batchFailure converts a batch error into the structured failure recorded in
// reports and coverage. Backend FAILED error codes (MCP_REJECTED, MCP_TIMEOUT,
// ...) are preserved verbatim.
func batchFailure(index int, uuid string, err error) domain.BatchFailure {
	return domain.BatchFailure{
		BatchIndex:   index,
		AnalysisUUID: uuid,
		Code:         batchFailureCode(err),
		Message:      err.Error(),
	}
}

func batchFailureCode(err error) string {
	var failed *domain.BatchFailedError
	if errors.As(err, &failed) {
		if failed.Code != "" {
			return failed.Code
		}
		return "FAILED"
	}
	switch {
	case errors.Is(err, domain.ErrPollTimeout):
		return "TIMEOUT"
	case errors.Is(err, domain.ErrLLMOverrideRejected):
		return "LLM_OVERRIDE_REJECTED"
	case errors.Is(err, domain.ErrBatchRejected):
		return "BATCH_REJECTED"
	case errors.Is(err, domain.ErrPayloadTooLarge):
		return "PAYLOAD_TOO_LARGE"
	case errors.Is(err, domain.ErrUnauthorized):
		return "UNAUTHORIZED"
	case errors.Is(err, domain.ErrTenantSuspended):
		return "TENANT_SUSPENDED"
	case errors.Is(err, context.DeadlineExceeded):
		return "TIMEOUT"
	case errors.Is(err, context.Canceled):
		return "CANCELED"
	default:
		return "ERROR"
	}
}
