package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const executorID = "qoder"

type rpcExecutorRequest struct {
	pluginapi.ExecutorRequest
	StreamID       string `json:"stream_id,omitempty"`
	HostCallbackID string `json:"host_callback_id,omitempty"`
}

type transportSelector interface {
	Select(string) (qodertransport.ChatTransport, error)
}

type executorService struct {
	hostCall        func(string, any) (json.RawMessage, error)
	selectorFactory func(*http.Client, qoderauth.Credential, qodertransport.ModelResolver) (transportSelector, error)
	registry        *modelRegistry
	paidContinue    func() bool
}

var defaultExecutorService = executorService{
	hostCall: callHostJSON,
	selectorFactory: func(client *http.Client, cred qoderauth.Credential, resolve qodertransport.ModelResolver) (transportSelector, error) {
		return qodertransport.NewCredentialSelector(client, cred, resolve)
	},
	registry:     defaultModelRegistry,
	paidContinue: continueWithCredits.Load,
}

func (s executorService) open(ctx context.Context, req rpcExecutorRequest) (qodertransport.StreamHandle, error) {
	if !isChatExecutorFormat(req.Format) {
		return nil, &executorFailure{code: "unsupported_format", message: "qoder executor only accepts chat-completions", status: http.StatusBadRequest}
	}
	if req.AuthProvider != "" && !strings.EqualFold(req.AuthProvider, qoderauth.Provider) {
		return nil, &executorFailure{code: "invalid_auth", message: "qoder executor requires qoder auth", status: http.StatusUnauthorized}
	}
	cred, err := parseStoredCredential(req.StorageJSON)
	if err != nil {
		return nil, &executorFailure{code: "invalid_auth", message: "invalid qoder credential", status: http.StatusUnauthorized, cause: err}
	}
	client, err := newHostHTTPClientWithCall(req.HostCallbackID, s.hostCall)
	if err != nil {
		return nil, &executorFailure{code: "host_unavailable", message: err.Error(), status: http.StatusBadGateway, cause: err}
	}
	registry := s.registry
	if registry == nil {
		registry = defaultModelRegistry
	}
	authID := strings.TrimSpace(req.AuthID)
	if authID == "" {
		authID = string(qoderauth.AuthIDForUser(cred.UserID))
	}
	resolve := func(publicID string) qodertransport.ResolvedModel {
		internalID, meta := registry.resolveModel(authID, publicID)
		return qodertransport.ResolvedModel{
			InternalID: internalID, IsReasoning: meta.IsReasoning,
			MaxInputTokens: meta.MaxInputTokens, MaxOutputTokens: meta.MaxOutputTokens,
		}
	}
	selector, err := s.selectorFactory(client, cred, resolve)
	if err != nil {
		return nil, err
	}
	transport, err := selector.Select(string(cred.Profile))
	if err != nil {
		return nil, err
	}
	requestID := strings.TrimSpace(req.Headers.Get("X-Request-Id"))
	if requestID == "" {
		requestID = strings.TrimSpace(req.AuthID)
	}
	sessionID := strings.TrimSpace(req.Headers.Get("X-Session-Id"))
	return paidContinueAwait(func(next qodertransport.StreamRequest) (qodertransport.StreamHandle, error) {
		return queueAwait(ctx, transport, next, defaultQueueWaitPolicy())
	}, qodertransport.StreamRequest{
		Body: req.Payload, ID: requestID, SessionID: sessionID,
	}, s.paidContinue)
}

func isChatExecutorFormat(format string) bool {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "chat-completions", "chat_completions", "openai", "openai-chat-completions", "openai_chat_completions":
		return true
	default:
		return false
	}
}

func (s executorService) execute(ctx context.Context, req rpcExecutorRequest) (pluginapi.ExecutorResponse, error) {
	handle, err := s.open(ctx, req)
	if err != nil {
		return pluginapi.ExecutorResponse{}, err
	}
	defer handle.Cancel()
	payload, err := aggregateChat(handle, estimatePayloadTokens(req.Payload))
	if err != nil {
		return pluginapi.ExecutorResponse{}, err
	}
	return pluginapi.ExecutorResponse{Payload: payload, Headers: http.Header{"Content-Type": {"application/json"}}}, nil
}

func (s executorService) executeStream(ctx context.Context, req rpcExecutorRequest) (pluginapi.ExecutorStreamResponse, error) {
	if strings.TrimSpace(req.StreamID) == "" {
		return pluginapi.ExecutorStreamResponse{}, &executorFailure{code: "invalid_request", message: "stream_id is required", status: http.StatusBadRequest}
	}
	handle, err := s.open(ctx, req)
	if err != nil {
		return pluginapi.ExecutorStreamResponse{}, err
	}
	path, _ := req.Metadata["request_path"].(string)
	go s.pumpStream(req.StreamID, handle, estimatePayloadTokens(req.Payload), path)
	return pluginapi.ExecutorStreamResponse{Headers: http.Header{"Content-Type": {"text/event-stream"}}}, nil
}

func (s executorService) pumpStream(streamID string, handle qodertransport.StreamHandle, inputTokens int, path string) {
	defer handle.Cancel()
	send := func(payload []byte) error {
		_, err := s.hostCall(pluginabi.MethodHostStreamEmit, map[string]any{"stream_id": streamID, "payload": payload})
		return err
	}
	firstResponse := path == "/v1/responses"
	emit := func(payload []byte) error {
		// CPA v8.1.19 初始化 Responses 时会清空首帧用量，先用同一 ID 初始化。
		if firstResponse {
			firstResponse = false
			var frame map[string]json.RawMessage
			if json.Unmarshal(payload, &frame) == nil && frame["usage"] != nil {
				delete(frame, "usage")
				frame["choices"] = json.RawMessage(`[]`)
				start, err := json.Marshal(frame)
				if err != nil {
					return err
				}
				if err := send(start); err != nil {
					return err
				}
			}
		}
		// CPA 的 Claude 转换器只接收 data: 行。
		if path == "/v1/messages" {
			payload = append([]byte("data: "), payload...)
		}
		return send(payload)
	}
	tracker := streamUsageTracker{inputTokens: inputTokens}
	var terminalChunk []byte
	finishReason := ""
	for {
		chunk, err := handle.ReadChunk()
		if err != nil {
			if err == io.EOF {
				break
			}
			s.closeStream(streamID, err)
			return
		}
		payload, done, err := executorStreamPayload(chunk)
		if err != nil {
			s.closeStream(streamID, err)
			return
		}
		if done {
			break
		}
		if reason := tracker.observe(payload); reason != "" {
			terminalChunk = payload
			finishReason = reason
			continue
		}
		if err := emit(payload); err != nil {
			s.closeStream(streamID, err)
			return
		}
	}
	if !tracker.hasAnswer && requiresAnswer(finishReason) {
		s.closeStream(streamID, errEmptyChatCompletion)
		return
	}
	if usage, ok := tracker.estimatedChunk(); ok {
		if err := emit(usage); err != nil {
			s.closeStream(streamID, err)
			return
		}
	}
	if terminalChunk != nil {
		if err := emit(terminalChunk); err != nil {
			s.closeStream(streamID, err)
			return
		}
	}
	s.closeStream(streamID, nil)
}

type streamUsageTracker struct {
	inputTokens  int
	outputTokens int
	realUsage    bool
	hasAnswer    bool
}

func (t *streamUsageTracker) observe(payload []byte) string {
	var chunk aggregateChunk
	if json.Unmarshal(payload, &chunk) != nil {
		return ""
	}
	if chunk.Usage != nil {
		t.realUsage = true
	}
	finishReason := ""
	for _, choice := range chunk.Choices {
		if strings.TrimSpace(choice.Delta.Content) != "" {
			t.hasAnswer = true
		}
		if choice.FinishReason != nil {
			finishReason = *choice.FinishReason
		}
		t.outputTokens += estimatePayloadTokens([]byte(choice.Delta.Content))
		t.outputTokens += estimatePayloadTokens([]byte(choice.Delta.ReasoningContent))
		for _, tool := range choice.Delta.ToolCalls {
			if strings.TrimSpace(tool.Function.Name) != "" {
				t.hasAnswer = true
			}
			t.outputTokens += estimatePayloadTokens([]byte(tool.Function.Name))
			t.outputTokens += estimatePayloadTokens([]byte(tool.Function.Arguments))
		}
	}
	return finishReason
}

func (t streamUsageTracker) estimatedChunk() ([]byte, bool) {
	if t.realUsage || t.inputTokens == 0 && t.outputTokens == 0 {
		return nil, false
	}
	payload, err := json.Marshal(map[string]any{
		"choices": []struct{}{},
		"usage": map[string]any{
			"prompt_tokens":     t.inputTokens,
			"completion_tokens": t.outputTokens,
			"total_tokens":      t.inputTokens + t.outputTokens,
			"estimated":         true,
		},
	})
	if err != nil {
		return nil, false
	}
	return payload, true
}

func estimatePayloadTokens(payload []byte) int {
	if len(payload) == 0 {
		return 0
	}
	tokens := len(payload) / 4
	if tokens == 0 {
		return 1
	}
	return tokens
}

func executorStreamPayload(chunk []byte) ([]byte, bool, error) {
	payload := strings.TrimSpace(string(chunk))
	if payload == "data: [DONE]" || payload == "[DONE]" {
		return nil, true, nil
	}
	if strings.HasPrefix(payload, "data:") {
		payload = strings.TrimSpace(strings.TrimPrefix(payload, "data:"))
	}
	if !json.Valid([]byte(payload)) {
		return nil, false, fmt.Errorf("invalid chat stream payload")
	}
	return []byte(payload), false, nil
}

func (s executorService) closeStream(streamID string, err error) {
	payload := map[string]any{"stream_id": streamID}
	if err != nil {
		failure := classifyExecutorError(err)
		payload["error"] = failure.message
		payload["error_detail"] = pluginabi.Error{
			Code:              failure.code,
			Message:           failure.message,
			HTTPStatus:        failure.status,
			RetryAfterSeconds: failure.retryAfter,
		}
	}
	_, _ = s.hostCall(pluginabi.MethodHostStreamClose, payload)
}

func (s executorService) countTokens(req rpcExecutorRequest) (pluginapi.ExecutorResponse, error) {
	if !isChatExecutorFormat(req.Format) {
		return pluginapi.ExecutorResponse{}, &executorFailure{code: "unsupported_format", message: "qoder executor only accepts chat-completions", status: http.StatusBadRequest}
	}
	tokens := len(req.Payload) / 4
	if tokens == 0 && len(req.Payload) > 0 {
		tokens = 1
	}
	payload, err := json.Marshal(struct {
		TotalTokens int  `json:"total_tokens"`
		InputTokens int  `json:"input_tokens"`
		Estimated   bool `json:"estimated"`
	}{TotalTokens: tokens, InputTokens: tokens, Estimated: true})
	if err != nil {
		return pluginapi.ExecutorResponse{}, fmt.Errorf("encode token estimate: %w", err)
	}
	return pluginapi.ExecutorResponse{Payload: payload}, nil
}
