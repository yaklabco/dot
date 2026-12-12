package terminal

import (
	"context"
	"io"

	"github.com/muesli/cancelreader"
)

// InterruptibleInput makes a pending terminal read return when ctx is
// canceled. Call the returned cleanup after the last read. It releases the
// polling resources without closing the caller's input or changing TTY mode.
func InterruptibleInput(ctx context.Context, input io.Reader) (io.Reader, func()) {
	if ctx == nil || ctx.Done() == nil {
		return input, func() {}
	}
	reader, err := cancelreader.NewReader(input)
	if err != nil {
		// Regular files may not support polling and already have finite input.
		return input, func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		reader.Cancel()
		close(done)
	})
	return reader, func() {
		if !stop() {
			<-done
		}
		_ = reader.Close()
	}
}
