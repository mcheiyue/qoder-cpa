package qodertransport

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/bearer"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

func TestBearerHandleReadChunkKeepsUsageAfterTerminal(t *testing.T) {
	parser := bearer.NewSSEParser(strings.NewReader(
		"data: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n" +
			"data: [DONE]\n\n"))
	handle := &bearerHandle{
		response:    &bearer.StreamResponse{Context: context.Background(), Parser: parser},
		handleState: handleState{id: "chatcmpl-test", model: "model"},
	}
	assertHandleTail(t, handle)
}

func TestCosyHandleReadChunkKeepsUsageAfterTerminal(t *testing.T) {
	parser := cosy.NewSSEParser(strings.NewReader(
		"data: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":2,\"total_tokens\":3}}\n\n" +
			"data: [DONE]\n\n"))
	handle := &cosyHandle{
		response:    &cosy.StreamResponse{Context: context.Background(), Parser: parser},
		handleState: handleState{id: "chatcmpl-test", model: "model"},
	}
	assertHandleTail(t, handle)
}

func assertHandleTail(t *testing.T, handle StreamHandle) {
	t.Helper()
	var chunks []string
	for {
		chunk, err := handle.ReadChunk()
		if err != nil {
			if err == io.EOF {
				break
			}
			t.Fatalf("ReadChunk: %v", err)
		}
		chunks = append(chunks, string(chunk))
	}
	if len(chunks) != 4 {
		t.Fatalf("chunks: got %d, want 4 (%q)", len(chunks), chunks)
	}
	if !strings.Contains(chunks[0], `"content":"answer"`) {
		t.Fatalf("answer chunk: %q", chunks[0])
	}
	if !strings.Contains(chunks[1], `"finish_reason":"stop"`) {
		t.Fatalf("finish chunk: %q", chunks[1])
	}
	if !strings.Contains(chunks[2], `"total_tokens":3`) {
		t.Fatalf("usage chunk: %q", chunks[2])
	}
	if chunks[3] != "data: [DONE]\n\n" {
		t.Fatalf("done chunk: %q", chunks[3])
	}
}
