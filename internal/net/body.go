package net

import (
	"context"
	"io"
	"net/http"
	"time"
)

// idleTransport times out only while waiting on a body read. Time spent
// throttling a transfer, saving it to disk, or processing the response does
// not count. The embedded transport still owns connection reuse and HTTP/2.
type idleTransport struct {
	*http.Transport
	readTimeout time.Duration
}

func (t *idleTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	resp, err := t.Transport.RoundTrip(req.WithContext(ctx))
	if err != nil || resp.Body == http.NoBody {
		cancel(nil)
		return resp, err
	}
	body := &idleBody{ReadCloser: resp.Body, ctx: ctx, cancel: cancel, timeout: t.readTimeout}
	if writer, ok := resp.Body.(io.Writer); ok {
		// A switched protocol owns the connection and can write to it too.
		body.timeout = 0
		resp.Body = struct {
			*idleBody
			io.Writer
		}{body, writer}
	} else {
		resp.Body = body
	}
	return resp, nil
}

type bodyIdleTimeout struct{}

func (bodyIdleTimeout) Error() string   { return "timed out waiting for HTTP response body data" }
func (bodyIdleTimeout) Timeout() bool   { return true }
func (bodyIdleTimeout) Temporary() bool { return true }

type idleBody struct {
	io.ReadCloser
	ctx     context.Context
	cancel  context.CancelCauseFunc
	timeout time.Duration
}

func (b *idleBody) Read(p []byte) (int, error) {
	if b.timeout == 0 {
		return b.ReadCloser.Read(p)
	}
	timeoutErr := bodyIdleTimeout{}
	timer := time.AfterFunc(b.timeout, func() { b.cancel(timeoutErr) })
	n, err := b.ReadCloser.Read(p)
	if !timer.Stop() {
		// A callback that has started must finish canceling before we check
		// the cause or start another read.
		<-b.ctx.Done()
	}
	// A server can finish its handler as soon as the cancellation reaches
	// it. The body can then report EOF even though the timer ended the read.
	if context.Cause(b.ctx) == timeoutErr {
		return n, timeoutErr
	}
	if err != nil {
		b.cancel(nil)
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.cancel(nil)
	return b.ReadCloser.Close()
}
