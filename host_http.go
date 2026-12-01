package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type hostHTTPResponse struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
}

func (r *hostHTTPResponse) UnmarshalJSON(data []byte) error {
	var wire struct {
		StatusCodeCamel int         `json:"StatusCode"`
		StatusCodeSnake int         `json:"status_code"`
		Headers         http.Header `json:"Headers"`
		HeadersLower    http.Header `json:"headers"`
		Body            []byte      `json:"Body"`
		BodyLower       []byte      `json:"body"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	r.StatusCode = wire.StatusCodeCamel
	if r.StatusCode == 0 {
		r.StatusCode = wire.StatusCodeSnake
	}
	r.Headers = wire.Headers
	if r.Headers == nil {
		r.Headers = wire.HeadersLower
	}
	r.Body = wire.Body
	if r.Body == nil {
		r.Body = wire.BodyLower
	}
	return nil
}

type hostRoundTripper struct {
	callbackID string
	call       func(string, any) (json.RawMessage, error)
}

type hostHTTPStreamResponse struct {
	StatusCode int                         `json:"status_code"`
	Headers    http.Header                 `json:"headers"`
	StreamID   string                      `json:"stream_id"`
	Chunks     []pluginapi.HTTPStreamChunk `json:"chunks"`
}

type hostHTTPStreamRead struct {
	Payload []byte `json:"payload"`
	Error   string `json:"error"`
	Done    bool   `json:"done"`
}

type hostStreamBody struct {
	callbackID string
	streamID   string
	call       func(string, any) (json.RawMessage, error)
	initial    []pluginapi.HTTPStreamChunk
	index      int
	reader     *bytes.Reader
	done       bool
	closed     atomic.Bool
	closeOnce  sync.Once
}

func (t hostRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("read host HTTP request body: %w", err)
		}
	}
	request := map[string]any{
		"host_callback_id": t.callbackID,
		"request": pluginapi.HTTPRequest{
			Method: req.Method, URL: req.URL.String(), Headers: req.Header.Clone(), Body: body,
		},
	}
	operationID, err := t.openOperation(req.Context())
	if err != nil {
		return nil, err
	}
	if operationID != "" {
		request["operation_id"] = operationID
	}
	if strings.Contains(strings.ToLower(req.Header.Get("Accept")), "text/event-stream") {
		return t.roundTripStream(req, request, operationID)
	}
	raw, err := t.callOperation(req.Context(), operationID, pluginabi.MethodHostHTTPDo, request)
	if err != nil {
		return nil, fmt.Errorf("host HTTP call: %w", err)
	}
	var result hostHTTPResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("decode host HTTP response: %w", err)
	}
	if result.StatusCode == 0 {
		return nil, fmt.Errorf("host HTTP response missing status code")
	}
	return &http.Response{
		StatusCode: result.StatusCode,
		Header:     result.Headers,
		Body:       io.NopCloser(bytes.NewReader(result.Body)),
		Request:    req,
	}, nil
}

// openOperation 注册 host HTTP 操作，使请求上下文取消时能取消同步 host 回调。
// 已取消的上下文不再申请操作；永远不会取消的上下文也不需要操作，由 host 自行创建。
func (t hostRoundTripper) openOperation(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if ctx.Done() == nil {
		return "", nil
	}
	raw, err := t.call(pluginabi.MethodHostHTTPOperationOpen, map[string]any{"host_callback_id": t.callbackID})
	if err != nil {
		return "", fmt.Errorf("host HTTP operation open: %w", err)
	}
	var result struct {
		OperationID string `json:"operation_id"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("decode host HTTP operation: %w", err)
	}
	if result.OperationID == "" {
		return "", fmt.Errorf("host HTTP operation missing operation ID")
	}
	return result.OperationID, nil
}

// callOperation 同步执行等待响应头的 host 回调，同时用 AfterFunc 在 ctx 取消时
// 取消 host 操作；取消一旦开始，返回前先加入该回调，不留孤儿 goroutine。
func (t hostRoundTripper) callOperation(ctx context.Context, operationID, method string, payload any) (json.RawMessage, error) {
	if operationID == "" {
		return t.call(method, payload)
	}
	cancel := func() error {
		_, err := t.call(pluginabi.MethodHostHTTPCancel, map[string]any{
			"host_callback_id": t.callbackID, "operation_id": operationID,
		})
		return err
	}
	var cancelErr error
	canceled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(canceled)
		cancelErr = cancel()
	})
	raw, err := t.call(method, payload)
	started := !stop()
	if started {
		<-canceled
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		if !started {
			// 取消与响应竞争且 AfterFunc 未启动时主动取消，避免 host 已建立的流泄漏。
			cancelErr = cancel()
		}
		if cancelErr != nil {
			return nil, fmt.Errorf("host HTTP cancel: %w", cancelErr)
		}
		return nil, ctxErr
	}
	return raw, err
}

func (t hostRoundTripper) roundTripStream(req *http.Request, request map[string]any, operationID string) (*http.Response, error) {
	raw, err := t.callOperation(req.Context(), operationID, pluginabi.MethodHostHTTPDoStream, request)
	if err != nil {
		return nil, fmt.Errorf("host HTTP stream call: %w", err)
	}
	var result hostHTTPStreamResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("decode host HTTP stream response: %w", err)
	}
	if result.StatusCode == 0 {
		return nil, fmt.Errorf("host HTTP stream response missing status code")
	}
	if result.StreamID == "" && len(result.Chunks) == 0 {
		return nil, fmt.Errorf("host HTTP stream response missing stream ID")
	}
	return &http.Response{
		StatusCode: result.StatusCode,
		Header:     result.Headers,
		Body: &hostStreamBody{
			callbackID: t.callbackID, streamID: result.StreamID, call: t.call, initial: result.Chunks,
		},
		Request: req,
	}, nil
}

func (b *hostStreamBody) Read(dst []byte) (int, error) {
	if b.closed.Load() {
		return 0, io.EOF
	}
	for {
		if b.reader != nil && b.reader.Len() > 0 {
			return b.reader.Read(dst)
		}
		if b.index < len(b.initial) {
			chunk := b.initial[b.index]
			b.index++
			if chunk.Err != nil {
				return 0, fmt.Errorf("host HTTP stream failed")
			}
			b.reader = bytes.NewReader(chunk.Payload)
			continue
		}
		if b.done || b.streamID == "" {
			return 0, io.EOF
		}
		raw, err := b.call(pluginabi.MethodHostHTTPStreamRead, map[string]any{
			"host_callback_id": b.callbackID, "stream_id": b.streamID,
		})
		if err != nil {
			return 0, fmt.Errorf("host HTTP stream read: %w", err)
		}
		var chunk hostHTTPStreamRead
		if err := json.Unmarshal(raw, &chunk); err != nil {
			return 0, fmt.Errorf("decode host HTTP stream chunk: %w", err)
		}
		if chunk.Error != "" {
			return 0, fmt.Errorf("host HTTP stream failed")
		}
		b.done = chunk.Done
		b.reader = bytes.NewReader(chunk.Payload)
	}
}

func (b *hostStreamBody) Close() error {
	var closeErr error
	b.closeOnce.Do(func() {
		b.closed.Store(true)
		if b.streamID != "" {
			_, closeErr = b.call(pluginabi.MethodHostHTTPStreamClose, map[string]any{
				"host_callback_id": b.callbackID, "stream_id": b.streamID,
			})
		}
	})
	return closeErr
}

func newHostHTTPClient(callbackID string) (*http.Client, error) {
	return newHostHTTPClientWithCall(callbackID, callHostJSON)
}

func newHostHTTPClientWithCall(callbackID string, call func(string, any) (json.RawMessage, error)) (*http.Client, error) {
	if callbackID == "" {
		return nil, fmt.Errorf("host callback ID is required")
	}
	if call == nil {
		return nil, fmt.Errorf("host callback is required")
	}
	return &http.Client{Transport: hostRoundTripper{callbackID: callbackID, call: call}}, nil
}
