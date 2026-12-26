package client

import (
	"sync"
	"time"
)

// ProgressKind identifies the type of a ProgressEvent. It carries no JSON tags
// because events never cross the API boundary; they only feed local UI code.
type ProgressKind string

// Progress event kinds emitted by the client. See ProgressEvent for the fields
// each kind populates.
const (
	// ProgressBatchSubmitted is emitted once per accepted submission (a POST
	// answered with an analysis UUID). It never fires for a rate limit, an error
	// or a poll.
	ProgressBatchSubmitted ProgressKind = "batch_submitted"
	// ProgressBatchCompleted is emitted once per batch that finished with a
	// successful result, including a retry that succeeded after a transient
	// failure. Completed and Failed carry cumulative snapshots.
	ProgressBatchCompleted ProgressKind = "batch_completed"
	// ProgressBatchFailed is emitted once per batch that has no successful
	// result after the last round (or at the end of a single RunBatches call).
	// A retryable failure that will be retried does not emit it.
	ProgressBatchFailed ProgressKind = "batch_failed"
	// ProgressRateLimitWait is emitted after a non-quota 429 schedules a wait
	// for this batch. Wait is the interval the client will honour.
	ProgressRateLimitWait ProgressKind = "rate_limit_wait"
	// ProgressRateLimitEnd is emitted when a paced submission window releases.
	// Multiple workers may emit it for the same window; consumers must treat it
	// as idempotent and simply clear any waiting state.
	ProgressRateLimitEnd ProgressKind = "rate_limit_end"
	// ProgressRetryRound is emitted before an extra round starts, with the round
	// number, total rounds, number of pending batches and total batches.
	ProgressRetryRound ProgressKind = "retry_round"
)

// ProgressEvent is a cumulative, side-effect-free progress notification. It
// carries only counters, batch indexes, a round number and a duration: never
// file content, paths, headers, API keys or payload data.
type ProgressEvent struct {
	Kind       ProgressKind
	BatchIndex int
	Total      int
	Completed  int
	Failed     int
	Round      int
	Rounds     int
	Pending    int
	Wait       time.Duration
}

// ProgressFunc receives progress events. It may be called from several
// goroutines at once (workers and rounds), so implementations must be safe for
// concurrent use and must not block. A nil ProgressFunc is a no-op.
type ProgressFunc func(ProgressEvent)

// emit calls fn with ev when fn is non-nil. It exists so callers never need a
// nil check and so a future callback signature change stays in one place.
func (fn ProgressFunc) emit(ev ProgressEvent) {
	if fn != nil {
		fn(ev)
	}
}

// progressState tracks the cumulative completed/failed counters of one batch
// run and forwards events to the injected callback. It is safe for concurrent
// use by the workers of a run. Events are always emitted after the lock is
// released so a slow callback never blocks other workers or the gate.
//
// All counters describe one execution (one RunBatches or RunBatchesWithRetry):
// a fresh progressState is created for each run so counters never leak between
// runs or clients.
type progressState struct {
	mu         sync.Mutex
	total      int
	completedN int
	failedN    int
	fn         ProgressFunc
}

// newProgressState returns a state for a run of total batches that forwards
// events to fn. fn may be nil, in which case every method is a no-op.
func newProgressState(total int, fn ProgressFunc) *progressState {
	return &progressState{total: total, fn: fn}
}

// submitted emits ProgressBatchSubmitted for index. It is informational and
// never changes the completed or failed counters.
func (s *progressState) submitted(index int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	fn, ev := s.fn, ProgressEvent{Kind: ProgressBatchSubmitted, BatchIndex: index, Total: s.total}
	s.mu.Unlock()
	fn.emit(ev)
}

// completed increments the completed counter once and emits
// ProgressBatchCompleted with the cumulative snapshot.
func (s *progressState) completed(index int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.completedN++
	fn := s.fn
	ev := ProgressEvent{
		Kind:       ProgressBatchCompleted,
		BatchIndex: index,
		Total:      s.total,
		Completed:  s.completedN,
		Failed:     s.failedN,
	}
	s.mu.Unlock()
	fn.emit(ev)
}

// failed increments the failed counter once and emits ProgressBatchFailed with
// the cumulative snapshot.
func (s *progressState) failed(index int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.failedN++
	fn := s.fn
	ev := ProgressEvent{
		Kind:       ProgressBatchFailed,
		BatchIndex: index,
		Total:      s.total,
		Completed:  s.completedN,
		Failed:     s.failedN,
	}
	s.mu.Unlock()
	fn.emit(ev)
}

// retryRound emits ProgressRetryRound before an extra round starts. round is
// the 1-based extra round number, rounds the total number of extra rounds and
// pending the number of batches that will be retried.
func (s *progressState) retryRound(round, rounds, pending int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	fn, total := s.fn, s.total
	s.mu.Unlock()
	fn.emit(ProgressEvent{
		Kind:    ProgressRetryRound,
		Round:   round,
		Rounds:  rounds,
		Pending: pending,
		Total:   total,
	})
}

// rateLimitWait emits ProgressRateLimitWait for index with the honoured wait.
func (s *progressState) rateLimitWait(index int, wait time.Duration) {
	if s == nil {
		return
	}
	s.mu.Lock()
	fn, total := s.fn, s.total
	s.mu.Unlock()
	fn.emit(ProgressEvent{Kind: ProgressRateLimitWait, BatchIndex: index, Total: total, Wait: wait})
}

// rateLimitEnd emits ProgressRateLimitEnd for index. It is idempotent for
// consumers and may fire more than once for the same window.
func (s *progressState) rateLimitEnd(index int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	fn, total := s.fn, s.total
	s.mu.Unlock()
	fn.emit(ProgressEvent{Kind: ProgressRateLimitEnd, BatchIndex: index, Total: total})
}
