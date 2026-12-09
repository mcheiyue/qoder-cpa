package qodertransport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/bearer"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

type boundaryRoundTrip func(*http.Request) (*http.Response, error)

func (f boundaryRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type boundaryBody struct {
	*io.PipeReader
	closes atomic.Int32
}

func (b *boundaryBody) Close() error {
	b.closes.Add(1)
	return b.PipeReader.Close()
}

func openBoundaryHandle(t *testing.T, kind string, client *http.Client, timeout time.Duration) (StreamHandle, error) {
	t.Helper()
	if kind == "bearer" {
		tr, err := bearer.NewTransport(bearer.Config{HTTPClient: client, Token: "test", Timeout: timeout})
		if err != nil {
			t.Fatal(err)
		}
		response, err := tr.Stream(context.Background(), bearer.StreamRequest{Model: "test", Messages: []bearer.Message{{Role: "user", Content: "hello"}}})
		if err != nil {
			return nil, err
		}
		return &bearerHandle{response: response, handleState: handleState{id: "test", model: "test"}}, nil
	}
	fields, err := cosy.DeriveRuntimeFields(bytes.NewReader(bytes.Repeat([]byte{0x41}, 256)), cosy.RuntimeFieldInput{UID: "test", DataPolicyAgreed: true})
	if err != nil {
		t.Fatal(err)
	}
	tr, err := cosy.NewTransport(cosy.Config{HTTPClient: client, Endpoint: cosy.EndpointAPI2, Timeout: timeout})
	if err != nil {
		t.Fatal(err)
	}
	response, err := tr.Stream(context.Background(), cosy.StreamRequest{RuntimeFields: fields, RequestBody: []byte(`{}`)})
	if err != nil {
		return nil, err
	}
	return &cosyHandle{response: response, handleState: handleState{id: "test", model: "test"}}, nil
}

func TestAdapterDONEClosesHeldOpenStreamAndPreservesFinish(t *testing.T) {
	for _, kind := range []string{"cosy", "bearer"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pr, pw := io.Pipe()
				body := &boundaryBody{PipeReader: pr}
				client := &http.Client{Transport: boundaryRoundTrip(func(*http.Request) (*http.Response, error) {
					go func() {
						_, _ = io.WriteString(pw, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\ndata: [DONE]\n\n")
						// 成功消费 DONE 必须主动关闭读端，不等服务端 EOF。
						_, _ = pw.Write([]byte("must not be read"))
						_ = pw.Close()
					}()
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: body}, nil
				})}
				handle, err := openBoundaryHandle(t, kind, client, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer handle.Cancel()
				for _, want := range []string{`"content":"answer"`, `"finish_reason":"stop"`, "data: [DONE]"} {
					chunk, err := handle.ReadChunk()
					if err != nil || !strings.Contains(string(chunk), want) {
						t.Fatalf("chunk=%s err=%v, want %s", chunk, err, want)
					}
				}
				if _, err := handle.ReadChunk(); err != io.EOF {
					t.Fatalf("after DONE: %v", err)
				}
				synctest.Wait()
				if body.closes.Load() != 1 {
					t.Fatalf("body closes=%d, want 1", body.closes.Load())
				}
			})
		})
	}
}

func TestTransportSilentErrorBodyRemainsBounded(t *testing.T) {
	for _, kind := range []string{"cosy", "bearer"} {
		for _, status := range []int{http.StatusTooManyRequests, http.StatusOK} {
			t.Run(kind+http.StatusText(status), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					pr, pw := io.Pipe()
					defer pw.Close()
					body := &boundaryBody{PipeReader: pr}
					client := &http.Client{Transport: boundaryRoundTrip(func(*http.Request) (*http.Response, error) {
						return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "Retry-After": {"7"}}, Body: body}, nil
					})}
					started := time.Now()
					_, err := openBoundaryHandle(t, kind, client, time.Second)
					if err == nil || time.Since(started) != time.Second || body.closes.Load() != 1 {
						t.Fatalf("err=%v elapsed=%s closes=%d", err, time.Since(started), body.closes.Load())
					}
					if status == 429 {
						if kind == "cosy" {
							var upstream *cosy.HTTPError
							if !errors.As(err, &upstream) || upstream.StatusCode != 429 || upstream.RetryAfterSec != 7 {
								t.Fatalf("HTTP error lost status/retry: %v", err)
							}
						} else {
							var upstream *bearer.HTTPError
							if !errors.As(err, &upstream) || upstream.StatusCode != 429 || upstream.RetryAfterSec != 7 {
								t.Fatalf("HTTP error lost status/retry: %v", err)
							}
						}
					}
				})
			})
		}
	}
}
