package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type fakeChatHandle struct {
	mu         sync.Mutex
	chunks     [][]byte
	index      int
	cancelled  bool
	cancelCh   chan struct{}
	cancelOnce sync.Once
}

func (h *fakeChatHandle) ReadChunk() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.index >= len(h.chunks) {
		return nil, io.EOF
	}
	chunk := h.chunks[h.index]
	h.index++
	return chunk, nil
}

func (h *fakeChatHandle) Cancel() {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	if h.cancelCh != nil {
		h.cancelOnce.Do(func() { close(h.cancelCh) })
	}
}

func (h *fakeChatHandle) isCancelled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cancelled
}

type fakeChatTransport struct {
	handle  qodertransport.StreamHandle
	err     error
	calls   int
	request qodertransport.StreamRequest
}

func (t *fakeChatTransport) StreamChat(_ context.Context, request qodertransport.StreamRequest) (qodertransport.StreamHandle, error) {
	t.calls++
	t.request = request
	return t.handle, t.err
}

type fakeSelector struct{ transport qodertransport.ChatTransport }

func (s fakeSelector) Select(string) (qodertransport.ChatTransport, error) { return s.transport, nil }

func TestExecutorExecuteAggregatesSingleStream(t *testing.T) {
	handle := &fakeChatHandle{chunks: executorChatChunks()}
	transport := &fakeChatTransport{handle: handle}
	service := testExecutorService(transport, nil)

	response, err := service.execute(context.Background(), executorRequest(t, false))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(response.Payload, &body); err != nil {
		t.Fatal(err)
	}
	if transport.calls != 1 || body.Choices[0].Message.Content != "hello" || body.Usage.TotalTokens != 7 {
		t.Fatalf("calls=%d body=%s", transport.calls, response.Payload)
	}
	if !handle.isCancelled() {
		t.Fatal("stream handle was not closed")
	}
}

func TestExecutorEstimatesUsageWhenUpstreamOmitsIt(t *testing.T) {
	handle := &fakeChatHandle{chunks: executorChunksWithoutUsage()}
	service := testExecutorService(&fakeChatTransport{handle: handle}, nil)
	response, err := service.execute(context.Background(), executorRequest(t, false))
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Usage struct {
			PromptTokens     int  `json:"prompt_tokens"`
			CompletionTokens int  `json:"completion_tokens"`
			Estimated        bool `json:"estimated"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(response.Payload, &body); err != nil {
		t.Fatal(err)
	}
	if !body.Usage.Estimated || body.Usage.PromptTokens == 0 || body.Usage.CompletionTokens == 0 {
		t.Fatalf("estimated usage=%s", response.Payload)
	}
}

func TestExecutorExecuteStreamEmitsAndCloses(t *testing.T) {
	t.Run("chat", func(t *testing.T) { checkStreamFrames(t, "/v1/chat/completions", false, false) })
	t.Run("responses", func(t *testing.T) { checkStreamFrames(t, "/v1/responses", false, false) })
	t.Run("responses-first-usage", func(t *testing.T) { checkStreamFrames(t, "/v1/responses", false, true) })
	t.Run("claude", func(t *testing.T) { checkStreamFrames(t, "/v1/messages", true, false) })
}

func checkStreamFrames(t *testing.T, path string, framed, usageFirst bool) {
	cancelled := make(chan struct{})
	handle := &fakeChatHandle{chunks: executorChatChunks(), cancelCh: cancelled}
	if usageFirst {
		handle.chunks = completionChunks(`{"id":"cmpl-first","choices":[{"delta":{"content":"hello"},"finish_reason":"stop"}],"usage":{"total_tokens":17}}`, "[DONE]")
	}
	transport := &fakeChatTransport{handle: handle}
	var emitted [][]byte
	closed := make(chan struct{})
	service := testExecutorService(transport, func(method string, payload any) (json.RawMessage, error) {
		switch method {
		case pluginabi.MethodHostStreamEmit:
			request := payload.(map[string]any)
			emitted = append(emitted, append([]byte(nil), request["payload"].([]byte)...))
		case pluginabi.MethodHostStreamClose:
			close(closed)
		}
		return json.RawMessage(`{}`), nil
	})

	req := executorRequest(t, true)
	req.Metadata = map[string]any{"request_path": path}
	response, err := service.executeStream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if response.Headers.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("headers=%v", response.Headers)
	}
	<-closed
	if usageFirst {
		if len(emitted) != 2 || !strings.Contains(string(emitted[0]), `"id":"cmpl-first"`) || !strings.Contains(string(emitted[0]), `"choices":[]`) || strings.Contains(string(emitted[0]), `"usage"`) || !strings.Contains(string(emitted[1]), `"total_tokens":17`) {
			t.Fatalf("first usage frames=%q", emitted)
		}
	} else if len(emitted) != len(handle.chunks)-1 {
		t.Fatalf("emitted=%q", emitted)
	}
	for _, chunk := range emitted {
		body, hasPrefix := strings.CutPrefix(string(chunk), "data: ")
		if hasPrefix != framed || !json.Valid([]byte(body)) {
			t.Fatalf("path=%s frame=%q", path, chunk)
		}
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("stream handle was not closed")
	}
}

func TestExecutorStreamPayloadUnframesSSE(t *testing.T) {
	payload, done, err := executorStreamPayload([]byte("data: {\"choices\":[]}\n\n"))
	if err != nil || done || string(payload) != `{"choices":[]}` {
		t.Fatalf("payload=%q done=%v err=%v", payload, done, err)
	}

	payload, done, err = executorStreamPayload([]byte("data: [DONE]\n\n"))
	if err != nil || !done || payload != nil {
		t.Fatalf("done payload=%q done=%v err=%v", payload, done, err)
	}
}

func TestExecutorRejectsUnsupportedFormatBeforeTransport(t *testing.T) {
	transport := &fakeChatTransport{}
	service := testExecutorService(transport, nil)
	request := executorRequest(t, false)
	request.Format = "openai-response"
	_, err := service.execute(context.Background(), request)
	if err == nil || transport.calls != 0 {
		t.Fatalf("err=%v calls=%d", err, transport.calls)
	}
}

func TestExecutorAcceptsCPAOpenAIFormatAlias(t *testing.T) {
	handle := &fakeChatHandle{chunks: executorChatChunks()}
	transport := &fakeChatTransport{handle: handle}
	service := testExecutorService(transport, nil)
	request := executorRequest(t, false)
	request.Format = "openai"
	if _, err := service.execute(context.Background(), request); err != nil {
		t.Fatalf("execute with CPA openai format: %v", err)
	}
	if transport.calls != 1 {
		t.Fatalf("transport calls=%d, want 1", transport.calls)
	}
}

func testExecutorService(transport qodertransport.ChatTransport, hostCall func(string, any) (json.RawMessage, error)) executorService {
	return testExecutorServiceWithRegistry(transport, hostCall, newModelRegistry())
}

func testExecutorServiceWithRegistry(transport qodertransport.ChatTransport, hostCall func(string, any) (json.RawMessage, error), registry *modelRegistry) executorService {
	if hostCall == nil {
		hostCall = func(string, any) (json.RawMessage, error) { return json.RawMessage(`{}`), nil }
	}
	return executorService{
		hostCall: hostCall,
		registry: registry,
		selectorFactory: func(*http.Client, qoderauth.Credential, qodertransport.ModelResolver) (transportSelector, error) {
			return fakeSelector{transport: transport}, nil
		},
	}
}

func executorRequest(t *testing.T, stream bool) rpcExecutorRequest {
	t.Helper()
	credential := qoderauth.Credential{
		AccessToken: "access", UserID: "user", Profile: qoderauth.TransportProfileBearerOpenAI,
	}
	data, err := authData(credential, "")
	if err != nil {
		t.Fatal(err)
	}
	return rpcExecutorRequest{
		ExecutorRequest: pluginapi.ExecutorRequest{
			AuthID: "qoder-user", AuthProvider: "qoder", Model: "qoder/model-a",
			Format: "chat-completions", Stream: stream, StorageJSON: data.StorageJSON,
			Payload: []byte(`{"model":"qoder/model-a","messages":[{"role":"user","content":"hi"}]}`),
			Headers: http.Header{"X-Request-Id": {"req-1"}},
		},
		StreamID: "stream-1", HostCallbackID: "callback-1",
	}
}

func executorChatChunks() [][]byte {
	return [][]byte{
		[]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"qoder/model-a\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n"),
		[]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"qoder/model-a\",\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":3,\"total_tokens\":7}}\n\n"),
		[]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"qoder/model-a\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"),
		[]byte("data: [DONE]\n\n"),
	}
}

func executorChunksWithoutUsage() [][]byte {
	return [][]byte{
		[]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"qoder/model-a\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"},\"finish_reason\":null}]}\n\n"),
		[]byte("data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"model\":\"qoder/model-a\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"),
		[]byte("data: [DONE]\n\n"),
	}
}
