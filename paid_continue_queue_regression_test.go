package main

import (
	"context"
	"testing"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
)

type paidQueueStep struct {
	handle qodertransport.StreamHandle
	err    error
}

type paidQueueTransport struct {
	steps []paidQueueStep
	calls []qodertransport.StreamRequest
}

func (t *paidQueueTransport) StreamChat(_ context.Context, req qodertransport.StreamRequest) (qodertransport.StreamHandle, error) {
	t.calls = append(t.calls, req)
	step := t.steps[len(t.calls)-1]
	return step.handle, step.err
}

func TestPaidContinueQueueRetryRetainsConfirmationHeader(t *testing.T) {
	queueRefusalHandle := &scriptedHandle{reads: []scriptedRead{{err: queueRefusal(1, 1)}}}
	successHandle := &scriptedHandle{reads: []scriptedRead{{chunk: contentChunk("ok")}}}
	raw := &paidQueueTransport{steps: []paidQueueStep{
		{err: paidError(145)},
		{handle: queueRefusalHandle},
		{handle: successHandle},
	}}
	policy := defaultQueueWaitPolicy()
	policy.sleep = func(context.Context, time.Duration) error { return nil }
	open := func(req qodertransport.StreamRequest) (qodertransport.StreamHandle, error) {
		return queueAwait(context.Background(), raw, req, policy)
	}

	h, err := paidContinueAwait(open, qodertransport.StreamRequest{Body: []byte(`{"model":"demo"}`)}, func() bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	defer h.Cancel()
	if _, err := h.ReadChunk(); err != nil {
		t.Fatalf("confirmed queue retry failed: %v", err)
	}
	if len(raw.calls) != 3 {
		t.Fatalf("calls=%d, want initial, confirmed, confirmed queue retry", len(raw.calls))
	}
	if raw.calls[0].HeaderOverrides != nil {
		t.Fatalf("initial headers=%v, want none", raw.calls[0].HeaderOverrides)
	}
	for i := 1; i < len(raw.calls); i++ {
		if raw.calls[i].HeaderOverrides[paidConfirmedHeader] != "true" {
			t.Fatalf("call %d headers=%v, want %s=true", i+1, raw.calls[i].HeaderOverrides, paidConfirmedHeader)
		}
	}
}
