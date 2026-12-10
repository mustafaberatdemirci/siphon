package net

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestResponseBodyReadTimeout(t *testing.T) {
	for _, protocol := range []string{"HTTP/1.1", "HTTP/2.0"} {
		t.Run(protocol, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "first")
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			srv.EnableHTTP2 = protocol == "HTTP/2.0"
			srv.StartTLS()
			defer srv.Close()
			client := NewClient()
			transport := client.Transport.(*idleTransport)
			transport.TLSClientConfig = srv.Client().Transport.(*http.Transport).TLSClientConfig
			transport.readTimeout = 200 * time.Millisecond
			defer client.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.Proto != protocol {
				t.Fatalf("protocol = %s, want %s", resp.Proto, protocol)
			}
			first := make([]byte, len("first"))
			if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "first" {
				t.Fatalf("initial bytes = %q, err = %v", first, err)
			}
			if _, err := resp.Body.Read(first); !errors.Is(err, bodyIdleTimeout{}) || !IsTransient(err) {
				t.Fatalf("stalled read returned %v, want transient body timeout", err)
			}
			if err := ctx.Err(); err != nil {
				t.Fatalf("body timeout canceled the caller's context: %v", err)
			}
		})
	}
}

func TestResponseBodyTimeoutTakesPrecedenceOverEOF(t *testing.T) {
	parent, stopParent := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopParent()
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	reader, writer := io.Pipe()
	defer writer.Close()
	// A handler that exits cleanly on cancellation can signal EOF to the
	// client. Close the pipe only after cancellation to fix that ordering.
	stop := context.AfterFunc(ctx, func() { _ = writer.Close() })
	defer stop()
	body := &idleBody{ReadCloser: reader, ctx: ctx, cancel: cancel, timeout: 10 * time.Millisecond}
	defer body.Close()
	if _, err := body.Read(make([]byte, 1)); !errors.Is(err, bodyIdleTimeout{}) {
		t.Fatalf("read after the idle timer: %v, want body timeout", err)
	}
}

func TestResponseBodyCanWaitBetweenReads(t *testing.T) {
	const idle = 100 * time.Millisecond
	next := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "a")
		w.(http.Flusher).Flush()
		select {
		case <-next:
			_, _ = io.WriteString(w, "b")
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	client := NewClient()
	client.Transport.(*idleTransport).readTimeout = idle
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	first := make([]byte, 1)
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "a" {
		t.Fatalf("initial bytes = %q, err = %v", first, err)
	}
	time.Sleep(2 * idle) // Simulate time spent throttling or saving to disk.
	close(next)
	last, err := io.ReadAll(resp.Body)
	if err != nil || string(last) != "b" {
		t.Fatalf("remaining bytes = %q, err = %v", last, err)
	}
}

func TestResponseBodyHonorsCallerCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := NewClient().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	cancel()
	if _, err := resp.Body.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatalf("read after cancellation: %v", err)
	}
}

type retryableRequestError struct{ error }

func (e retryableRequestError) Unwrap() error { return e.error }
func (retryableRequestError) Retryable() bool { return true }

func TestPolicyRetriesResponseHeaderTimeout(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	client := NewClient()
	client.Transport.(*idleTransport).ResponseHeaderTimeout = 200 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := fastPolicy(3).Do(ctx, func(attempt int) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			if attempt == 0 && !errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			return retryableRequestError{err}
		}
		return resp.Body.Close()
	})
	if err != nil || calls.Load() != 2 {
		t.Fatalf("calls = %d, err = %v; want successful retry", calls.Load(), err)
	}
}
