package streamlife

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestDefaultIdleTimeoutRenewsOnActualBytes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, pw := io.Pipe()
		body := &countingBody{Reader: pr}
		lifecycle := New(context.Background(), 30*time.Second, true)
		wrapped := lifecycle.WrapBody(body)

		go func() {
			time.Sleep(20 * time.Second)
			_, _ = pw.Write([]byte("a"))
			time.Sleep(20 * time.Second)
			_, _ = pw.Write([]byte("b"))
			_ = pw.Close()
		}()

		buf := make([]byte, 1)
		if _, err := io.ReadFull(wrapped, buf); err != nil || string(buf) != "a" {
			t.Fatalf("first read: %q, %v", buf, err)
		}
		if _, err := io.ReadFull(wrapped, buf); err != nil || string(buf) != "b" {
			t.Fatalf("second read: %q, %v", buf, err)
		}
		lifecycle.Complete()
		synctest.Wait()
		if err := lifecycle.Err(); err != nil {
			t.Fatalf("successful stream cause: %v", err)
		}
		if err := lifecycle.Context().Err(); err != nil {
			t.Fatalf("successful stream context: %v", err)
		}
		if got := body.closes.Load(); got != 1 {
			t.Fatalf("body closes: got %d, want 1", got)
		}
	})
}

func TestIdleTimeoutClosesBodyAfterSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		pr, _ := io.Pipe()
		body := &countingBody{Reader: pr}
		lifecycle := New(context.Background(), 30*time.Second, true)
		lifecycle.WrapBody(body)

		time.Sleep(30 * time.Second)
		synctest.Wait()
		if !errors.Is(lifecycle.Err(), context.DeadlineExceeded) {
			t.Fatalf("cause: got %v, want deadline", lifecycle.Err())
		}
		if !errors.Is(lifecycle.Context().Err(), context.Canceled) {
			t.Fatalf("context: got %v, want canceled", lifecycle.Context().Err())
		}
		if got := body.closes.Load(); got != 1 {
			t.Fatalf("body closes: got %d, want 1", got)
		}
	})
}

func TestCancelBeforeBodyAttachClosesBodyOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lifecycle := New(context.Background(), time.Second, true)
		lifecycle.Cancel()
		body := &countingBody{Reader: &zeroReader{}}
		wrapped := lifecycle.WrapBody(body)
		if err := wrapped.Close(); err != nil {
			t.Fatalf("wrapped close: %v", err)
		}
		if !errors.Is(lifecycle.Err(), context.Canceled) {
			t.Fatalf("cause: %v", lifecycle.Err())
		}
		if got := body.closes.Load(); got != 1 {
			t.Fatalf("body closes: got %d, want 1", got)
		}
	})
}

func TestCompleteKeepsContextSuccessful(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lifecycle := New(context.Background(), time.Second, false)
		lifecycle.Complete()
		synctest.Wait()
		if err := lifecycle.Err(); err != nil {
			t.Fatalf("cause: %v", err)
		}
		if err := lifecycle.Context().Err(); err != nil {
			t.Fatalf("context: %v", err)
		}
	})
}

type countingBody struct {
	io.Reader
	closes atomic.Int32
}

func (b *countingBody) Close() error {
	b.closes.Add(1)
	if closer, ok := b.Reader.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

type zeroReader struct{}

func (*zeroReader) Read([]byte) (int, error) { return 0, io.EOF }
