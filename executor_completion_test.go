package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
)

func TestExecutorRejectsEmptySuccessfulCompletion(t *testing.T) {
	tests := []struct {
		name   string
		chunks [][]byte
	}{
		{"done only", completionChunks("[DONE]")},
		{"role and usage only", completionChunks(
			`{"choices":[{"delta":{"role":"assistant"},"finish_reason":null}]}`,
			`{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":0,"total_tokens":2}}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			"[DONE]",
		)},
		{"blank content", completionChunks(`{"choices":[{"delta":{"content":" \t"},"finish_reason":"stop"}]}`, "[DONE]")},
		{"reasoning only", completionChunks(
			`{"choices":[{"delta":{"reasoning_content":"thinking"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			"[DONE]",
		)},
		{"empty tool placeholder", completionChunks(
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{}}]},"finish_reason":"tool_calls"}]}`,
			"[DONE]",
		)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			transport := &fakeChatTransport{handle: &fakeChatHandle{chunks: tt.chunks}}
			service := testExecutorService(transport, nil)
			response, err := service.execute(context.Background(), executorRequest(t, false))
			if err == nil || response.Payload != nil {
				t.Fatalf("response=%s err=%v, want an incomplete-response error", response.Payload, err)
			}
			failure := classifyExecutorError(err)
			if failure.status != http.StatusBadGateway || failure.code != "upstream_error" {
				t.Fatalf("failure=%+v, want upstream_error/502", failure)
			}
			if transport.calls != 1 {
				t.Fatalf("transport calls=%d, want one", transport.calls)
			}
		})
	}
}

func TestExecutorKeepsValidAnswersAndSpecialTerminals(t *testing.T) {
	tests := []struct {
		name   string
		chunks [][]byte
		finish string
	}{
		{"text refusal", completionChunks(`{"choices":[{"delta":{"content":"I cannot help with that request."},"finish_reason":"stop"}]}`, "[DONE]"), "stop"},
		{"reasoning and answer", completionChunks(
			`{"choices":[{"delta":{"reasoning_content":"thinking"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}`,
			"[DONE]",
		), "stop"},
		{"real tool call", completionChunks(
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
			"[DONE]",
		), "tool_calls"},
		{"length terminal", completionChunks(`{"choices":[{"delta":{},"finish_reason":"length"}]}`, "[DONE]"), "length"},
		{"content filter terminal", completionChunks(`{"choices":[{"delta":{},"finish_reason":"content_filter"}]}`, "[DONE]"), "content_filter"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := testExecutorService(&fakeChatTransport{handle: &fakeChatHandle{chunks: tt.chunks}}, nil)
			response, err := service.execute(context.Background(), executorRequest(t, false))
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			var body struct {
				Choices []struct {
					Message struct {
						Content   string              `json:"content"`
						ToolCalls []aggregateToolCall `json:"tool_calls"`
					} `json:"message"`
					FinishReason string `json:"finish_reason"`
				} `json:"choices"`
			}
			if err := json.Unmarshal(response.Payload, &body); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if len(body.Choices) != 1 {
				t.Fatalf("choices=%d, want one", len(body.Choices))
			}
			if body.Choices[0].FinishReason != tt.finish {
				t.Fatalf("finish_reason=%q, want %q", body.Choices[0].FinishReason, tt.finish)
			}
			if tt.name == "real tool call" && (len(body.Choices[0].Message.ToolCalls) != 1 || body.Choices[0].Message.ToolCalls[0].Function.Name != "lookup") {
				t.Fatalf("tool calls=%+v", body.Choices[0].Message.ToolCalls)
			}
		})
	}
}

func TestPumpStreamRejectsEmptySuccessfulCompletion(t *testing.T) {
	tests := []struct {
		name   string
		chunks [][]byte
	}{
		{"zero-frame EOF", nil},
		{"done only", completionChunks("[DONE]")},
		{"reasoning only", completionChunks(
			`{"choices":[{"delta":{"reasoning_content":"thinking"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			"[DONE]",
		)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			emitted, closed := pumpCompletion(t, tt.chunks)
			if _, ok := closed["error"]; !ok {
				t.Fatalf("close payload=%v, want an error", closed)
			}
			detail, ok := closed["error_detail"].(pluginabi.Error)
			if !ok || detail.Code != "upstream_error" || detail.HTTPStatus != http.StatusBadGateway {
				t.Fatalf("error_detail=%+v, want upstream_error/502", closed["error_detail"])
			}
			for _, payload := range emitted {
				if finish := completionFinishReason(payload); finish != "" {
					t.Fatalf("emitted successful finish_reason %q before rejecting empty completion: %s", finish, payload)
				}
			}
		})
	}
}

func TestPumpStreamEmitsTerminalAfterValidatingCompletion(t *testing.T) {
	chunks := completionChunks(
		`{"choices":[{"delta":{"content":"answer"},"finish_reason":null}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`,
		"[DONE]",
	)
	emitted, closed := pumpCompletion(t, chunks)
	if _, ok := closed["error"]; ok {
		t.Fatalf("close payload=%v, want success", closed)
	}
	if len(emitted) != 3 || completionFinishReason(emitted[2]) != "stop" {
		t.Fatalf("emitted=%q, want content, usage, then one stop terminal", emitted)
	}
}

func TestPumpStreamKeepsSpecialTerminals(t *testing.T) {
	for _, reason := range []string{"length", "content_filter"} {
		t.Run(reason, func(t *testing.T) {
			emitted, closed := pumpCompletion(t, completionChunks(
				`{"choices":[{"delta":{},"finish_reason":"`+reason+`"}]}`, "[DONE]"))
			if closed["error"] != nil || len(emitted) != 1 || completionFinishReason(emitted[0]) != reason {
				t.Fatalf("emitted=%q close=%v, want one %s terminal", emitted, closed, reason)
			}
		})
	}
}

func pumpCompletion(t *testing.T, chunks [][]byte) ([][]byte, map[string]any) {
	t.Helper()
	var emitted [][]byte
	var closePayload map[string]any
	service := testExecutorService(nil, func(method string, payload any) (json.RawMessage, error) {
		switch method {
		case pluginabi.MethodHostStreamEmit:
			emitted = append(emitted, append([]byte(nil), payload.(map[string]any)["payload"].([]byte)...))
		case pluginabi.MethodHostStreamClose:
			closePayload = payload.(map[string]any)
		}
		return json.RawMessage(`{}`), nil
	})
	service.pumpStream("stream-1", &fakeChatHandle{chunks: chunks}, 0, "")
	if closePayload == nil {
		t.Fatal("stream was not closed")
	}
	return emitted, closePayload
}

func completionChunks(payloads ...string) [][]byte {
	chunks := make([][]byte, len(payloads))
	for i, payload := range payloads {
		chunks[i] = []byte("data: " + payload + "\n\n")
	}
	return chunks
}

func completionFinishReason(payload []byte) string {
	var chunk struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if json.Unmarshal(payload, &chunk) != nil || len(chunk.Choices) == 0 {
		return ""
	}
	return chunk.Choices[0].FinishReason
}
