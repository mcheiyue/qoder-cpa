package main

import (
	"context"
	"encoding/json"
	"testing"
)

func TestExecutorAggregatePreservesUpstreamCredits(t *testing.T) {
	handle := &fakeChatHandle{chunks: [][]byte{
		[]byte(`data: {"id":"chatcmpl-1","model":"qoder/model-a","choices":[{"delta":{"content":"hello"},"finish_reason":null}]}`),
		[]byte(`data: {"id":"chatcmpl-1","model":"qoder/model-a","choices":[],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7,"credits":0.125}}`),
		[]byte(`data: {"id":"chatcmpl-1","model":"qoder/model-a","choices":[{"delta":{},"finish_reason":"stop"}]}`),
		[]byte("data: [DONE]"),
	}}
	service := testExecutorService(&fakeChatTransport{handle: handle}, nil)
	response, err := service.execute(context.Background(), executorRequest(t, false))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Usage struct {
			PromptTokens     int      `json:"prompt_tokens"`
			CompletionTokens int      `json:"completion_tokens"`
			TotalTokens      int      `json:"total_tokens"`
			Credits          *float64 `json:"credits"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(response.Payload, &body); err != nil {
		t.Fatal(err)
	}
	if body.Usage.Credits == nil || *body.Usage.Credits != 0.125 {
		t.Fatalf("credits=%v, want upstream value 0.125; payload=%s", body.Usage.Credits, response.Payload)
	}
	if body.Usage.PromptTokens != 4 || body.Usage.CompletionTokens != 3 || body.Usage.TotalTokens != 7 {
		t.Fatalf("token counts changed: %+v", body.Usage)
	}
}
