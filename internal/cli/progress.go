package cli

import (
	"fmt"
	"io"
)

// startProgress starts a goroutine that prints "Lotes done/total" to w each
// time the pool reports a completed batch. It returns the channel to pass to
// Client.RunBatches and a stop function. The caller must call stop after
// RunBatches returns; stop closes the channel and waits for the printer, so no
// write happens after it returns. A nil w disables progress output.
func startProgress(w io.Writer, total int) (chan<- int, func()) {
	if w == nil {
		return nil, func() {}
	}
	ch := make(chan int)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for completed := range ch {
			// Progress output is best effort; a failed stderr write must not abort the scan.
			_, _ = fmt.Fprintf(w, "\rLotes %d/%d", completed, total)
		}
		if total > 0 {
			_, _ = fmt.Fprintln(w)
		}
	}()
	return ch, func() {
		close(ch)
		<-done
	}
}
