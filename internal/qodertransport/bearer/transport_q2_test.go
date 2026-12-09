package bearer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestStream_DefaultTimeoutIsReadIdleAndKeepsUsageTail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &pipeRoundTripper{run: func(_ context.Context, w io.Writer) {
			time.Sleep(20 * time.Second)
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"first\"}}]}\n\n")
			time.Sleep(20 * time.Second)
			_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		}}
		client := &http.Client{Transport: transport}
		tr, err := NewTransport(Config{HTTPClient: client, Token: "tok", Timeout: 0})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.Stream(context.Background(), StreamRequest{
			Model: "model", Messages: []Message{{Role: "user", Content: "hi"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var types []SSEEventType
		var usage *Usage
		for {
			event, parseErr := resp.Parser.ParseContext(resp.Context)
			if parseErr != nil {
				if errors.Is(parseErr, io.EOF) {
					break
				}
				t.Fatalf("parse: %v", parseErr)
			}
			types = append(types, event.Type)
			if event.Usage != nil {
				usage = event.Usage
			}
		}
		if !containsEvent(types, SSETextDelta) || !containsEvent(types, SSEUsage) || !containsEvent(types, SSETerminal) {
			t.Fatalf("events: %v", types)
		}
		if usage == nil || usage.TotalTokens != 3 {
			t.Fatalf("usage tail: %+v", usage)
		}
		if resp.Context.Err() != nil {
			t.Fatalf("successful stream context: %v", resp.Context.Err())
		}
		if got := transport.closes.Load(); got != 1 {
			t.Fatalf("body closes: got %d, want 1", got)
		}
	})
}

func TestStream_DefaultTimeoutStopsAfterHeadersWithoutData(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &pipeRoundTripper{run: func(ctx context.Context, _ io.Writer) { <-ctx.Done() }}
		tr, err := NewTransport(Config{HTTPClient: &http.Client{Transport: transport}, Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.Stream(context.Background(), StreamRequest{Model: "model", Messages: []Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = resp.Parser.ParseContext(resp.Context)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("parse: got %v, want deadline after idle timeout", err)
		}
		if !errors.Is(resp.lifecycle.Err(), context.DeadlineExceeded) {
			t.Fatalf("cause: %v", resp.lifecycle.Err())
		}
		if got := transport.closes.Load(); got != 1 {
			t.Fatalf("body closes: got %d, want 1", got)
		}
	})
}

func TestStream_DefaultTimeoutStopsAfterPartialOutputSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &pipeRoundTripper{run: func(ctx context.Context, w io.Writer) {
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
			<-ctx.Done()
		}}
		tr, err := NewTransport(Config{HTTPClient: &http.Client{Transport: transport}, Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.Stream(context.Background(), StreamRequest{Model: "model", Messages: []Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		if event, err := resp.Parser.ParseContext(resp.Context); err != nil || event.Type != SSETextDelta {
			t.Fatalf("partial event: %v, %v", event, err)
		}
		_, err = resp.Parser.ParseContext(resp.Context)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("parse: got %v, want deadline after idle timeout", err)
		}
		if !errors.Is(resp.lifecycle.Err(), context.DeadlineExceeded) {
			t.Fatalf("cause: %v", resp.lifecycle.Err())
		}
	})
}

func TestStream_CallerCancelClosesBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &pipeRoundTripper{run: func(ctx context.Context, _ io.Writer) { <-ctx.Done() }}
		ctx, cancel := context.WithCancel(context.Background())
		tr, err := NewTransport(Config{HTTPClient: &http.Client{Transport: transport}, Token: "tok"})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.Stream(ctx, StreamRequest{Model: "model", Messages: []Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		_, err = resp.Parser.ParseContext(resp.Context)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("parse: got %v, want cancellation", err)
		}
		if !errors.Is(resp.lifecycle.Err(), context.Canceled) {
			t.Fatalf("cause: %v", resp.lifecycle.Err())
		}
		if got := transport.closes.Load(); got != 1 {
			t.Fatalf("body closes: got %d, want 1", got)
		}
	})
}

func TestStream_ExplicitTimeoutCoversWholeOperation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &pipeRoundTripper{run: func(ctx context.Context, _ io.Writer) { <-ctx.Done() }}
		tr, err := NewTransport(Config{HTTPClient: &http.Client{Transport: transport}, Token: "tok", Timeout: 30 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		resp, err := tr.Stream(context.Background(), StreamRequest{Model: "model", Messages: []Message{{Role: "user", Content: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = resp.Parser.ParseContext(resp.Context)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("parse: got %v, want deadline after idle timeout", err)
		}
		if !errors.Is(resp.lifecycle.Err(), context.DeadlineExceeded) {
			t.Fatalf("cause: %v", resp.lifecycle.Err())
		}
	})
}

func TestStream_DoErrorPreservesOriginalError(t *testing.T) {
	want := errors.New("dial failed")
	tr, err := NewTransport(Config{
		HTTPClient: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, want
		})},
		Token: "tok",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tr.Stream(context.Background(), StreamRequest{
		Model: "model", Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if !errors.Is(err, want) {
		t.Fatalf("error: got %v, want %v", err, want)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("original Do error became cancellation: %v", err)
	}
}

func containsEvent(events []SSEEventType, want SSEEventType) bool {
	for _, event := range events {
		if event == want {
			return true
		}
	}
	return false
}

type pipeRoundTripper struct {
	run    func(context.Context, io.Writer)
	closes atomic.Int32
}

func (t *pipeRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	pr, pw := io.Pipe()
	go func() {
		t.run(req.Context(), pw)
		_ = pw.Close()
	}()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       &countingCloseReader{Reader: pr, closes: &t.closes},
	}, nil
}

type countingCloseReader struct {
	io.Reader
	closes *atomic.Int32
}

func (r *countingCloseReader) Close() error {
	r.closes.Add(1)
	if closer, ok := r.Reader.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
