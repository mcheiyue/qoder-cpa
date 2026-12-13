package qodertransport

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/bearer"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

func TestAdapterPreservesSpecialFinishReasons(t *testing.T) {
	for _, reason := range []string{"length", "content_filter", "tool_calls"} {
		for _, kind := range []string{"cosy", "bearer"} {
			t.Run(kind+"/"+reason, func(t *testing.T) {
				wire := "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"" + reason + "\"}]}\n\ndata: [DONE]\n\n"
				var handle StreamHandle
				if kind == "cosy" {
					handle = &cosyHandle{response: &cosy.StreamResponse{Context: context.Background(), Parser: cosy.NewSSEParser(strings.NewReader(wire))}}
				} else {
					handle = &bearerHandle{response: &bearer.StreamResponse{Context: context.Background(), Parser: bearer.NewSSEParser(strings.NewReader(wire))}}
				}
				chunk, err := handle.ReadChunk()
				if err != nil {
					t.Fatal(err)
				}
				var decoded chatChunk
				if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(string(chunk), "data:"))), &decoded); err != nil {
					t.Fatal(err)
				}
				if len(decoded.Choices) != 1 || decoded.Choices[0].FinishReason == nil || *decoded.Choices[0].FinishReason != reason {
					t.Fatalf("terminal=%s, want %s", chunk, reason)
				}
			})
		}
	}
}

func TestAdapterTerminalIncludesFinalDeltaAndUsage(t *testing.T) {
	for _, kind := range []string{"cosy", "bearer"} {
		for _, tc := range []struct{ delta, reason, want string }{
			{`{"content":"answer"}`, "stop", `"content":"answer"`},
			{`{"tool_calls":[{"index":0,"function":{"name":"lookup","arguments":"{}"}}]}`, "tool_calls", `"name":"lookup"`},
		} {
			t.Run(kind+"/"+tc.reason, func(t *testing.T) {
				wire := `data: {"choices":[{"index":0,"delta":` + tc.delta + `,"finish_reason":"` + tc.reason + `"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}` + "\n\n"
				var h StreamHandle
				if kind == "cosy" {
					h = &cosyHandle{response: &cosy.StreamResponse{Context: context.Background(), Parser: cosy.NewSSEParser(strings.NewReader(wire))}}
				} else {
					h = &bearerHandle{response: &bearer.StreamResponse{Context: context.Background(), Parser: bearer.NewSSEParser(strings.NewReader(wire))}}
				}
				var out strings.Builder
				for {
					chunk, err := h.ReadChunk()
					if err == io.EOF {
						break
					}
					if err != nil {
						t.Fatalf("%v after %s", err, out.String())
					}
					out.Write(chunk)
				}
				for _, want := range []string{tc.want, `"finish_reason":"` + tc.reason + `"`, `"total_tokens":3`, "[DONE]"} {
					if strings.Count(out.String(), want) != 1 {
						t.Fatalf("want one %s, got %s", want, out.String())
					}
				}
			})
		}
	}
}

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
