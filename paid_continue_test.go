package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/qoderstream"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

type paidSequenceTransport struct {
	results []paidSequenceResult
	calls   []qodertransport.StreamRequest
}

type paidSequenceResult struct {
	handle qodertransport.StreamHandle
	err    error
}

func (t *paidSequenceTransport) StreamChat(_ context.Context, req qodertransport.StreamRequest) (qodertransport.StreamHandle, error) {
	t.calls = append(t.calls, req)
	result := t.results[len(t.calls)-1]
	return result.handle, result.err
}

type paidChunkHandle struct {
	chunks [][]byte
	index  int
	err    error
}

func (h *paidChunkHandle) ReadChunk() ([]byte, error) {
	if h.index >= len(h.chunks) {
		if h.err != nil {
			return nil, h.err
		}
		return nil, io.EOF
	}
	chunk := h.chunks[h.index]
	h.index++
	return chunk, nil
}
func (*paidChunkHandle) Cancel() {}

func paidError(code int) error {
	return &qodertransport.StreamBusinessError{
		Code: code, Category: qoderstream.CatPaymentConfirmationRequired,
	}
}

func configurePaidContinueForTest(t *testing.T, enabled bool) {
	t.Helper()
	configurePlugin([]byte("continue_with_credits: " + map[bool]string{true: "true", false: "false"}[enabled]))
	t.Cleanup(func() { configurePlugin(nil) })
}

func TestPaidContinue_ConfigComesFromPluginReconfigure(t *testing.T) {
	previous := continueWithCredits.Load()
	t.Cleanup(func() { continueWithCredits.Store(previous) })
	raw, err := json.Marshal(struct {
		ConfigYAML []byte `json:"config_yaml"`
	}{ConfigYAML: []byte("continue_with_credits: true\n")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := handleMethod(pluginabi.MethodPluginReconfigure, raw); err != nil {
		t.Fatal(err)
	}
	if !continueWithCredits.Load() {
		t.Fatal("plugin.reconfigure did not enable continue_with_credits")
	}
}

func TestPaidContinue_First145146NoHeaderWhenDisabled(t *testing.T) {
	for _, code := range []int{145, 146} {
		t.Run(string(rune(code)), func(t *testing.T) {
			configurePaidContinueForTest(t, false)
			transport := &paidSequenceTransport{results: []paidSequenceResult{{err: paidError(code)}}}
			service := testExecutorService(transport, nil)
			_, err := service.open(context.Background(), executorRequest(t, false))
			if err == nil || transport.calls[0].HeaderOverrides != nil {
				t.Fatalf("err=%v calls=%+v, want one request without header", err, transport.calls)
			}
			if failure := classifyExecutorError(err); failure.status != http.StatusPaymentRequired {
				t.Fatalf("failure=%+v, want 402", failure)
			}
		})
	}
}

func TestPaidContinue_ConfirmedRetryAddsOnlyRequestHeader(t *testing.T) {
	configurePaidContinueForTest(t, true)
	body := []byte(`data: {"choices":[{"delta":{"content":"ok"}}]}`)
	transport := &paidSequenceTransport{results: []paidSequenceResult{
		{err: paidError(145)}, {handle: &paidChunkHandle{chunks: [][]byte{body}}},
	}}
	service := testExecutorService(transport, nil)
	req := executorRequest(t, false)
	handle, err := service.open(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Cancel()
	if _, err := handle.ReadChunk(); err != nil {
		t.Fatal(err)
	}
	if len(transport.calls) != 2 {
		t.Fatalf("calls=%d, want 2", len(transport.calls))
	}
	if transport.calls[0].HeaderOverrides != nil {
		t.Fatalf("first headers=%v, want none", transport.calls[0].HeaderOverrides)
	}
	if len(transport.calls[1].HeaderOverrides) != 1 || transport.calls[1].HeaderOverrides["Cosy-Paid-Confirmed"] != "true" {
		t.Fatalf("second headers=%v, want only Cosy-Paid-Confirmed=true", transport.calls[1].HeaderOverrides)
	}
	if string(transport.calls[0].Body) != string(transport.calls[1].Body) {
		t.Fatal("confirmed retry changed the original request body")
	}
}

func TestPaidContinue_SecondFailureKeeps402AndNeverRetriesThirdTime(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result paidSequenceResult
	}{
		{name: "145 again", result: paidSequenceResult{err: paidError(145)}},
		{name: "timeout", result: paidSequenceResult{err: context.DeadlineExceeded}},
		{name: "non explicit success", result: paidSequenceResult{handle: &paidChunkHandle{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configurePaidContinueForTest(t, true)
			transport := &paidSequenceTransport{results: []paidSequenceResult{{err: paidError(146)}, tc.result}}
			service := testExecutorService(transport, nil)
			handle, err := service.open(context.Background(), executorRequest(t, false))
			if err != nil {
				if failure := classifyExecutorError(err); failure.status != http.StatusPaymentRequired {
					t.Fatalf("open failure=%+v, want 402", failure)
				}
			} else {
				defer handle.Cancel()
				_, err = handle.ReadChunk()
				if err == nil || classifyExecutorError(err).status != http.StatusPaymentRequired {
					t.Fatalf("read err=%v, want 402", err)
				}
			}
			if len(transport.calls) != 2 {
				t.Fatalf("calls=%d, want exactly 2", len(transport.calls))
			}
		})
	}
}

func TestPaidContinue_ExistingOutputAndOtherErrorsDoNotRetry(t *testing.T) {
	configurePaidContinueForTest(t, true)
	for _, tc := range []struct {
		name   string
		chunks [][]byte
		err    error
	}{
		{name: "existing output", chunks: [][]byte{[]byte(`data: {"choices":[{"delta":{"content":"already"}}]}`)}, err: paidError(145)},
		{name: "other code", err: &qodertransport.StreamBusinessError{Code: 147, Category: qoderstream.CatPaymentConfirmationRequired}},
		{name: "other category", err: &qodertransport.StreamBusinessError{Code: 110, Category: "upstream_error"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result := paidSequenceResult{err: tc.err}
			if tc.name == "existing output" {
				result = paidSequenceResult{handle: &paidChunkHandle{chunks: tc.chunks, err: tc.err}}
			}
			transport := &paidSequenceTransport{results: []paidSequenceResult{result}}
			service := testExecutorService(transport, nil)
			handle, err := service.open(context.Background(), executorRequest(t, false))
			if err != nil {
				if len(transport.calls) != 1 {
					t.Fatalf("calls=%d, want 1", len(transport.calls))
				}
				return
			}
			defer handle.Cancel()
			if _, err := handle.ReadChunk(); tc.name != "existing output" && err == nil && tc.err != nil {
				t.Fatal("expected stream error")
			}
			if tc.name == "existing output" {
				if _, err := handle.ReadChunk(); !errors.Is(err, tc.err) {
					t.Fatalf("stream error=%v, want %v", err, tc.err)
				}
			}
			if len(transport.calls) != 1 {
				t.Fatalf("calls=%d, want 1", len(transport.calls))
			}
		})
	}
}

func TestPaidContinue_NextIndependentRequestHasNoHeader(t *testing.T) {
	configurePaidContinueForTest(t, true)
	transport := &paidSequenceTransport{results: []paidSequenceResult{
		{err: paidError(146)}, {handle: &paidChunkHandle{chunks: [][]byte{[]byte(`data: {}`)}}},
		{handle: &paidChunkHandle{chunks: [][]byte{[]byte(`data: {}`)}}},
	}}
	service := testExecutorService(transport, nil)
	first, err := service.open(context.Background(), executorRequest(t, false))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := first.ReadChunk(); err != nil {
		t.Fatal(err)
	}
	first.Cancel()
	second, err := service.open(context.Background(), executorRequest(t, false))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Cancel()
	if _, err := second.ReadChunk(); err != nil {
		t.Fatal(err)
	}
	if len(transport.calls) != 3 || transport.calls[2].HeaderOverrides != nil {
		t.Fatalf("calls=%d third request headers=%v, want independent request without header", len(transport.calls), transport.calls[2].HeaderOverrides)
	}
}

func TestPaidContinue_TimeoutIsNotReclassifiedWhenNoPaidRetry(t *testing.T) {
	configurePaidContinueForTest(t, false)
	transport := &paidSequenceTransport{results: []paidSequenceResult{{err: context.DeadlineExceeded}}}
	service := testExecutorService(transport, nil)
	_, err := service.open(context.Background(), executorRequest(t, false))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err=%v, want timeout", err)
	}
}
