package cli

import (
	"io"
	"sync"
)

// clearLine is the ANSI sequence that returns the cursor to the start of the
// current line and erases it. It is emitted only on a TTY.
const clearLine = "\r\x1b[2K"

// consoleWriter coordinates stderr output between an optional single-line
// progress indicator and normal log writes. On a TTY it keeps the progress
// line from being concatenated with log output by clearing and redrawing it
// around every write. On a non-TTY it never emits carriage returns or ANSI
// escapes and prints only complete, deduplicated lines.
//
// All methods are safe for concurrent use. Write failures are treated as best
// effort so a broken presentation stream never aborts a scan.
type consoleWriter struct {
	mu        sync.Mutex
	w         io.Writer
	tty       bool
	line      string // active progress line
	active    bool
	lastPlain string // last line emitted in non-TTY mode
}

// newConsoleWriter returns a consoleWriter writing to w. A nil w is replaced
// by io.Discard so the writer never panics.
func newConsoleWriter(w io.Writer, tty bool) *consoleWriter {
	if w == nil {
		w = io.Discard
	}
	return &consoleWriter{w: w, tty: tty}
}

// Write implements io.Writer for normal log and diagnostic output. On a TTY
// with an active progress line it clears the line, writes p and redraws the
// progress line, so the log stays on its own line. Otherwise it writes p
// directly. Write always reports len(p) so a presentation failure never
// surfaces as a scan error.
func (c *consoleWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.tty && c.active {
		_, _ = io.WriteString(c.w, clearLine)
		_, _ = c.w.Write(p)
		// Redraw the active line without an extra newline.
		_, _ = io.WriteString(c.w, c.line)
		return len(p), nil
	}
	_, _ = c.w.Write(p)
	return len(p), nil
}

// ShowProgress renders a progress line. When final is true the line is
// terminated with a newline and the writer deactivates the progress line.
func (c *consoleWriter) ShowProgress(line string, final bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.tty {
		c.showProgressTTY(line, final)
		return
	}
	c.showProgressPlain(line, final)
}

// ClearProgress erases the active progress line on a TTY and resets the
// deduplication state on a non-TTY. It never emits a carriage return on a
// non-TTY stream.
func (c *consoleWriter) ClearProgress() {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.tty {
		if c.active {
			_, _ = io.WriteString(c.w, clearLine)
			c.active = false
			c.line = ""
		}
		return
	}
	c.lastPlain = ""
}

// showProgressTTY writes a single-line, carriage-returned progress indicator.
// The caller holds c.mu.
func (c *consoleWriter) showProgressTTY(line string, final bool) {
	if final {
		if c.active {
			_, _ = io.WriteString(c.w, clearLine)
		}
		_, _ = io.WriteString(c.w, line+"\n")
		c.active = false
		c.line = ""
		return
	}
	_, _ = io.WriteString(c.w, clearLine)
	_, _ = io.WriteString(c.w, line)
	c.line = line
	c.active = true
}

// showProgressPlain emits only complete lines and suppresses repeats. The
// caller holds c.mu.
func (c *consoleWriter) showProgressPlain(line string, final bool) {
	if final {
		if line != "" {
			_, _ = io.WriteString(c.w, line+"\n")
		}
		c.lastPlain = line
		return
	}
	if line == c.lastPlain {
		return
	}
	_, _ = io.WriteString(c.w, line+"\n")
	c.lastPlain = line
}
