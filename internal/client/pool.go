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
// ordered by BatchIndex. It is RunBatchesWithRetry with no retry round.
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
// until RunBatches returns; RunBatches never closes it. Progress events from
// Options.Progress describe the same run: submitted batches, completed and
// failed batches, rate-limit waits and ends. Batches without a result after the
// single round are reported as final failures.
func (c *Client) RunBatches(ctx context.Context, batches []domain.AnalysisBatch, meta RequestMeta, progress chan<- int) ([]domain.BatchResult, error) {
	if len(batches) == 0 {
		return []domain.BatchResult{}, nil
	}
	state := newProgressState(len(batches), c.progress())
	gate := newSubmissionGate(effectiveConcurrency(c.opts.Concurrency), c.opts.Clock, c.opts.Sleeper)
	outcomes := c.runBatchesRoundOutcomes(ctx, batches, meta, progress, gate, &runProgress{}, state)

	resultsByPos := make(map[int]domain.BatchResult)
	failuresByPos := make(map[int]retryFailure)
	for k, o := range outcomes {
		if o.failed {
			failuresByPos[k] = retryFailure{failure: o.failure, cause: o.cause}
			state.failed(batches[k].Index)
			continue
		}
		resultsByPos[k] = o.result
	}
	return collectRoundResults(len(batches), resultsByPos, failuresByPos)
}

// RunBatchesWithRetry runs RunBatches and then up to retryRounds extra rounds
// for batches whose submission failed transiently and that never received an
// analysisUuid. Round 0 submits every batch. A later round submits only the
// failures marked Retryable with an empty AnalysisUUID; a batch that was
// accepted and then failed while polling is never resubmitted, so quota is not
// charged twice. A retry success replaces the earlier failure, and a retry
// failure replaces the earlier one. The submission gate and the progress count
// are shared across rounds: a Retry-After cooldown learned in one round delays
// the next, and progress is sent only on success and never decreases.
//
// retryRounds <= 0 runs a single round, which is identical to RunBatches. The
// returned error is nil or a *domain.BatchRunError with the final failures.
// Progress events follow the same run: a retryable failure that will be retried
// is not counted as failed, and only batches without a result after the final
// round emit ProgressBatchFailed.
func (c *Client) RunBatchesWithRetry(ctx context.Context, batches []domain.AnalysisBatch, meta RequestMeta, progress chan<- int, retryRounds int) ([]domain.BatchResult, error) {
	if len(batches) == 0 {
		return []domain.BatchResult{}, nil
	}
	if retryRounds < 0 {
		retryRounds = 0
	}
	state := newProgressState(len(batches), c.progress())
	gate := newSubmissionGate(effectiveConcurrency(c.opts.Concurrency), c.opts.Clock, c.opts.Sleeper)
	counter := &runProgress{}

	// Current state, keyed by batch position in the input slice.
	resultsByPos := make(map[int]domain.BatchResult)
	failuresByPos := make(map[int]retryFailure)

	pending := make([]domain.AnalysisBatch, len(batches))
	copy(pending, batches)
	positions := make([]int, len(batches))
	for i := range positions {
		positions[i] = i
	}

	for round := 0; round <= retryRounds; round++ {
		if len(pending) == 0 {
			break
		}
		if round > 0 {
			state.retryRound(round, retryRounds, len(pending))
		}
		roundOutcomes := c.runBatchesRoundOutcomes(ctx, pending, meta, progress, gate, counter, state)

		var nextPending []domain.AnalysisBatch
		var nextPositions []int
		for k, o := range roundOutcomes {
			pos := positions[k]
			if !o.failed {
				resultsByPos[pos] = o.result
				delete(failuresByPos, pos)
				continue
			}
			failuresByPos[pos] = retryFailure{failure: o.failure, cause: o.cause}
			if o.failure.Retryable && o.failure.AnalysisUUID == "" && round < retryRounds {
				nextPending = append(nextPending, pending[k])
				nextPositions = append(nextPositions, pos)
			}
		}
		pending = nextPending
		positions = nextPositions
	}

	// Every batch without a result after the final round is a final failure;
	// count each one exactly once, in BatchIndex order for deterministic output.
	failedIndexes := make([]int, 0, len(failuresByPos))
	for pos := range failuresByPos {
		failedIndexes = append(failedIndexes, failuresByPos[pos].failure.BatchIndex)
	}
	sort.Ints(failedIndexes)
	for _, idx := range failedIndexes {
		state.failed(idx)
	}

	return collectRoundResults(len(batches), resultsByPos, failuresByPos)
}

// retryFailure is the latest failure recorded for one batch position.
type retryFailure struct {
	failure domain.BatchFailure
	cause   error
}

// runProgress counts successfully completed batches across rounds. It is safe
// for concurrent use by the workers of one round.
type runProgress struct {
	mu   sync.Mutex
	done int
}

// collectRoundResults builds the final return value: completed results ordered
// by BatchIndex, plus a BatchRunError with the remaining failures ordered by
// BatchIndex (nil when none). Only the outcome of the last state is returned.
func collectRoundResults(total int, resultsByPos map[int]domain.BatchResult, failuresByPos map[int]retryFailure) ([]domain.BatchResult, error) {
	completed := make([]domain.BatchResult, 0, total)
	for pos := 0; pos < total; pos++ {
		if r, ok := resultsByPos[pos]; ok {
			completed = append(completed, r)
		}
	}
	sort.SliceStable(completed, func(a, b int) bool {
		return completed[a].BatchIndex < completed[b].BatchIndex
	})

	if len(failuresByPos) == 0 {
		return completed, nil
	}
	positions := make([]int, 0, len(failuresByPos))
	for pos := range failuresByPos {
		positions = append(positions, pos)
	}
	sort.Slice(positions, func(a, b int) bool {
		return failuresByPos[positions[a]].failure.BatchIndex < failuresByPos[positions[b]].failure.BatchIndex
	})
	failureList := make([]domain.BatchFailure, 0, len(positions))
	causes := make([]error, 0, len(positions))
	for _, pos := range positions {
		f := failuresByPos[pos]
		failureList = append(failureList, f.failure)
		causes = append(causes, f.cause)
	}
	runErr := domain.NewBatchRunError(failureList, causes)
	if len(completed) == 0 {
		return nil, runErr
	}
	return completed, runErr
}

// runBatchesRound submits and polls batches with a shared gate and a shared
// batchOutcome is the outcome of one batch within a round.
type batchOutcome struct {
	result  domain.BatchResult
	failure domain.BatchFailure
	cause   error
	failed  bool
}

// runBatchesRoundOutcomes runs one round and returns one outcome per input
// batch, in input order. Each batch runs in its own goroutine under
// errgroup.WithContext with SetLimit(Concurrency); a failure never cancels the
// other batches. Progress is sent only on success, with the cumulative count
// held in counter; completion and failure progress events are emitted through
// state. The call does not return until every goroutine finished, so no progress
// callback runs after it returns.
func (c *Client) runBatchesRoundOutcomes(ctx context.Context, batches []domain.AnalysisBatch, meta RequestMeta, progress chan<- int, gate *submissionGate, counter *runProgress, state *progressState) []batchOutcome {
	outcomes := make([]batchOutcome, len(batches))

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(effectiveConcurrency(c.opts.Concurrency))

	for i, batch := range batches {
		g.Go(func() error {
			result, uuid, stage, err := c.runBatch(gctx, gate, batch, meta, state)
			if err != nil {
				outcomes[i] = batchOutcome{
					failure: batchFailure(batch.Index, uuid, err, stage),
					cause:   fmt.Errorf("batch %d: %w", batch.Index, err),
					failed:  true,
				}
				return nil
			}
			outcomes[i] = batchOutcome{result: result}

			if progress != nil {
				counter.mu.Lock()
				defer counter.mu.Unlock()
				counter.done++
				select {
				case progress <- counter.done:
				case <-gctx.Done():
					// Progress is best effort; the batch itself already completed.
				}
			}
			return nil
		})
	}

	_ = g.Wait()
	return outcomes
}

// Failure stages recorded on domain.BatchFailure.Stage.
const (
	stagePrepare = "prepare"
	stageSubmit  = "submit"
	stagePoll    = "poll"
)

// runBatch submits one batch and polls it to a terminal state. The returned
// result has BatchIndex set to batch.Index; uuid is the accepted analysis UUID
// when submission succeeded, so failures can still be linked to the analysis.
// stage names the step that failed ("prepare", "submit" or "poll") and is empty
// on success. state receives submitted and completed events for this batch.
func (c *Client) runBatch(ctx context.Context, gate *submissionGate, batch domain.AnalysisBatch, meta RequestMeta, state *progressState) (domain.BatchResult, string, string, error) {
	// The payload is serialized, size-checked and compressed once here; every
	// attempt reuses the same buffer.
	payload, err := c.encodePayload(batch, meta)
	if err != nil {
		return domain.BatchResult{}, "", stagePrepare, fmt.Errorf("submit: submit analysis batch %d: %w", batch.Index, err)
	}

	ack, err := c.submitWithGate(ctx, gate, batch.Index, payload, state)
	if err != nil {
		return domain.BatchResult{}, "", stageSubmit, fmt.Errorf("submit: %w", err)
	}

	result, err := c.Poll(ctx, ack)
	if err != nil {
		return domain.BatchResult{}, ack.AnalysisUUID, stagePoll, err
	}
	result.BatchIndex = batch.Index
	state.completed(batch.Index)
	return result, ack.AnalysisUUID, "", nil
}

// submitWithGate sends one prepared payload through the shared submission gate.
// Each attempt acquires a slot (waiting out any shared pacing window inside the
// gate), sends the request and releases the slot. HTTP 429 never consumes
// MaxRetries: a non-quota 429 is charged to this batch's own MaxRateWait budget
// and switches the gate into single-flight pacing; the actual sleep happens in
// the next acquire, never here. Quota exhaustion and an exhausted own budget are
// terminal. Transport and 5xx failures keep the doWithRetry policy per attempt.
//
// The budget is created once per call, so every retry round starts with a fresh
// per-batch budget while the pacing/cooldown stays on the shared gate.
//
// Progress events are emitted here: ProgressBatchSubmitted once the POST is
// accepted, ProgressRateLimitEnd when a paced window releases, and
// ProgressRateLimitWait when a non-quota 429 schedules a wait for this batch.
func (c *Client) submitWithGate(ctx context.Context, gate *submissionGate, batchIndex int, p encodedPayload, state *progressState) (domain.SubmissionAck, error) {
	budget := rateBudget{max: c.opts.MaxRateWait}
	for {
		if err := gate.acquire(ctx); err != nil {
			return domain.SubmissionAck{}, fmt.Errorf("submit analysis batch %d: %w", batchIndex, err)
		}
		if gate.pacingActive() {
			state.rateLimitEnd(batchIndex)
		}
		var ack domain.SubmissionAck
		err := c.doWithRetry(ctx, func() error {
			var submitErr error
			ack, submitErr = c.submitPrepared(ctx, batchIndex, p)
			return submitErr
		})
		if err == nil {
			gate.release()
			state.submitted(batchIndex)
			return ack, nil
		}

		var rl *rateLimitError
		if !errors.As(err, &rl) || rl.quota {
			gate.release()
			return domain.SubmissionAck{}, err
		}
		wait := rateLimitWait(rl)
		if !budget.afford(wait) {
			gate.release()
			return domain.SubmissionAck{}, fmt.Errorf("submit analysis batch %d: %w", batchIndex, domain.ErrRateLimited)
		}
		budget.spend(wait)
		// Enter pacing before freeing the slot so a worker already waiting on the
		// gate observes the window instead of submitting during the cooldown.
		gate.onRateLimited(wait)
		gate.release()
		state.rateLimitWait(batchIndex, wait)
		c.logger().Debug("rate limited; retrying submission",
			"batch", batchIndex,
			"rate_limited", true,
			"rate_limit_wait_ms", wait.Milliseconds(),
			"rate_limit_limit", rl.limit,
			"code", rl.code,
		)
	}
}

// batchFailure converts a batch error into the structured failure recorded in
// reports and coverage. Backend FAILED error codes (MCP_REJECTED, MCP_TIMEOUT,
// ...) are preserved verbatim. stage is "prepare", "submit" or "poll". Retryable
// is true only for a submission failure without an analysisUuid whose error is
// transient (see isRetryableSubmissionError).
func batchFailure(index int, uuid string, err error, stage string) domain.BatchFailure {
	return domain.BatchFailure{
		BatchIndex:   index,
		AnalysisUUID: uuid,
		Code:         batchFailureCode(err),
		Message:      err.Error(),
		Stage:        stage,
		Retryable:    stage == stageSubmit && uuid == "" && isRetryableSubmissionError(err),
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
	case errors.Is(err, domain.ErrQuotaExceeded):
		return "QUOTA_EXCEEDED"
	case errors.Is(err, domain.ErrRateLimited):
		return "RATE_LIMITED"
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
