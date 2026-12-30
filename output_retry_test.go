package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
)

type outputRoundTrip func(*http.Request) (*http.Response, error)

func (f outputRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const refusedOutput = `{"message":"Error in upstream response","details":"{\"error\":{\"message\":\"Range of max_tokens should be [1, 128]\"}}"}`

func TestOutputRetryBoundary(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		response     string
		calls, final int
	}{
		{"http", 400, refusedOutput, 2, 200},
		{"sse", 200, "data: " + refusedOutput + "\n\n", 2, 200},
		{"after output", 200, string(contentChunk("hello")) + "data: " + refusedOutput + "\n\n", 1, 400},
		{"twice", 400, refusedOutput, 2, 400},
		{"context", 400, `{"message":"maximum context length exceeded"}`, 1, 400},
		{"lower", 400, `{"message":"Range of max_tokens should be [1, 4096]"}`, 1, 400},
		{"auth", 401, refusedOutput, 1, 401},
		{"not acceptable", 406, `{"message":"not acceptable"}`, 1, 406},
		{"retry after", 403, `{"code":113}`, 1, 429},
		{"malformed", 400, `{"code":145}junk`, 1, 400},
		{"payment", 403, `{"code":145}`, 1, 402},
		{"filter", 400, `{"code":406}`, 1, 400},
		{"quota", 403, `{"code":101400,"upstream_code":"insufficient_quota"}`, 1, 429},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: outputRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				var request struct {
					Max   int    `json:"max_completion_tokens"`
					Model string `json:"model"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Fatal(err)
				}
				if request.Model != "demo" || (calls == 1 && request.Max != 256) || (calls == 2 && request.Max != 128) || calls > 2 {
					t.Fatalf("attempt %d: %+v", calls, request)
				}
				status, body := tc.status, tc.response
				if calls == 2 && tc.final == 200 {
					status, body = 200, string(contentChunk("ok"))+"data: [DONE]\n\n"
				}
				header := http.Header{"Content-Type": {"text/event-stream"}}
				if tc.name == "retry after" {
					header.Set("Retry-After", "17")
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			selector, err := qodertransport.NewCredentialSelector(client, qoderauth.Credential{AccessToken: "test"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			tr, err := selector.Select("bearer-openai")
			if err != nil {
				t.Fatal(err)
			}
			req := qodertransport.StreamRequest{Body: []byte(`{"model":"demo","max_completion_tokens":256,"messages":[{"role":"user","content":"hello"}]}`)}
			h, err := queueAwait(context.Background(), tr, req, defaultQueueWaitPolicy())
			if err == nil {
				defer h.Cancel()
				for err == nil {
					_, err = h.ReadChunk()
				}
			}
			status := 200
			if err != io.EOF {
				failure := classifyExecutorError(err)
				status = failure.status
				if tc.name == "retry after" && failure.retryAfter != 17 {
					t.Errorf("retry after=%d", failure.retryAfter)
				}
				if tc.name == "filter" && failure.code != "content_filter" {
					t.Errorf("category=%s", failure.code)
				}
			}
			if calls != tc.calls || status != tc.final {
				t.Fatalf("calls=%d status=%d err=%v", calls, status, err)
			}
		})
	}
}

func TestOutputRetryCanceledBeforeReopen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	refusal := &scriptedHandle{reads: []scriptedRead{{err: &qodertransport.StreamBusinessError{Category: "invalid_request", OutputLimit: 128}}}}
	tr := &seqTransport{steps: []transportStep{{handle: refusal}}}
	h, err := queueAwait(ctx, tr, qodertransport.StreamRequest{}, defaultQueueWaitPolicy())
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	if _, err = h.ReadChunk(); err != context.Canceled || tr.calls != 1 || !refusal.cancelled {
		t.Fatalf("err=%v calls=%d closed=%t", err, tr.calls, refusal.cancelled)
	}
}

func TestOutputRetryAfterQueueSharesBudget(t *testing.T) {
	queued := &scriptedHandle{reads: []scriptedRead{{err: queueRefusal(1, 1)}}}
	limit := &qodertransport.StreamBusinessError{Category: "invalid_request", OutputLimit: 128}
	last := &scriptedHandle{reads: []scriptedRead{{err: queueRefusal(1, 1)}}}
	tr := &seqTransport{steps: []transportStep{{handle: queued}, {err: limit}, {handle: last}}}
	policy := defaultQueueWaitPolicy()
	policy.sleep = func(context.Context, time.Duration) error { return nil }
	h, err := queueAwait(context.Background(), tr, qodertransport.StreamRequest{}, policy)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	_, err = h.ReadChunk()
	if tr.calls != 3 || err != last.reads[0].err {
		t.Fatalf("calls=%d err=%v", tr.calls, err)
	}
}
