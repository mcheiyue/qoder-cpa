package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestHostHTTPClientRoundTrip(t *testing.T) {
	previous := hostJSONCall
	t.Cleanup(func() { hostJSONCall = previous })
	hostJSONCall = func(method string, payload any) (json.RawMessage, error) {
		if method != pluginabi.MethodHostHTTPDo {
			t.Fatalf("method=%q", method)
		}
		request := payload.(map[string]any)
		if request["host_callback_id"] != "cb-1" {
			t.Fatalf("callback=%v", request["host_callback_id"])
		}
		httpReq := request["request"].(pluginapi.HTTPRequest)
		if httpReq.Method != http.MethodPost || httpReq.URL != "https://qoder.test/token" {
			t.Fatalf("request=%#v", httpReq)
		}
		if string(httpReq.Body) != "hello" || httpReq.Headers.Get("X-Test") != "yes" {
			t.Fatalf("body/headers=%q %#v", httpReq.Body, httpReq.Headers)
		}
		return json.Marshal(pluginapi.HTTPResponse{
			StatusCode: http.StatusCreated,
			Headers:    http.Header{"X-Upstream": {"ok"}},
			Body:       []byte("world"),
		})
	}
	client, err := newHostHTTPClient("cb-1")
	if err != nil {
		t.Fatalf("newHostHTTPClient: %v", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://qoder.test/token", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-Test", "yes")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated || resp.Header.Get("X-Upstream") != "ok" || string(body) != "world" {
		t.Fatalf("response=%d %#v %q", resp.StatusCode, resp.Header, body)
	}
}

func TestHostHTTPRoundTripCancellationCancelsAndJoinsHostCallback(t *testing.T) {
	tests := []struct {
		name     string
		accept   string
		doMethod string
		response string
	}{
		{name: "response", doMethod: pluginabi.MethodHostHTTPDo, response: `{"status_code":200}`},
		{name: "stream", accept: "text/event-stream", doMethod: pluginabi.MethodHostHTTPDoStream, response: `{"status_code":200,"stream_id":"stream-1"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			callbackStarted := make(chan struct{})
			callbackRelease := make(chan struct{})
			callbackJoined := make(chan struct{})
			cancelCalled := make(chan struct{})
			operationOpened := make(chan struct{})
			var joinOnce, releaseOnce, cancelOnce, openOnce sync.Once
			var mu sync.Mutex
			var violations []string
			var cancels int
			fail := func(format string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				violations = append(violations, fmt.Sprintf(format, args...))
			}
			release := func() { releaseOnce.Do(func() { close(callbackRelease) }) }
			t.Cleanup(release)
			call := func(method string, payload any) (json.RawMessage, error) {
				switch method {
				case pluginabi.MethodHostHTTPOperationOpen:
					request := payload.(map[string]any)
					if request["host_callback_id"] != "cb-cancel" {
						fail("operation callback=%v", request["host_callback_id"])
					}
					openOnce.Do(func() { close(operationOpened) })
					return json.RawMessage(`{"operation_id":"op-1"}`), nil
				case test.doMethod:
					request := payload.(map[string]any)
					if request["host_callback_id"] != "cb-cancel" || request["operation_id"] != "op-1" {
						fail("request=%#v", request)
					}
					close(callbackStarted)
					<-callbackRelease
					joinOnce.Do(func() { close(callbackJoined) })
					return json.RawMessage(test.response), nil
				case pluginabi.MethodHostHTTPCancel:
					request := payload.(map[string]any)
					if request["host_callback_id"] != "cb-cancel" || request["operation_id"] != "op-1" {
						fail("cancel=%#v", request)
					}
					mu.Lock()
					cancels++
					mu.Unlock()
					cancelOnce.Do(func() { close(cancelCalled) })
					release()
					return json.RawMessage(`{}`), nil
				default:
					fail("method=%q", method)
					return nil, fmt.Errorf("unexpected host method %q", method)
				}
			}
			client, err := newHostHTTPClientWithCall("cb-cancel", call)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://qoder.test/chat", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept", test.accept)
			result := make(chan error, 1)
			go func() {
				_, err := client.Do(req)
				result <- err
			}()
			select {
			case <-callbackStarted:
			case <-time.After(2 * time.Second):
				t.Fatal("host callback did not start")
			}
			cancel()
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("RoundTrip error=%v, want context.Canceled", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("RoundTrip did not return after cancellation")
			}
			select {
			case <-operationOpened:
			case <-time.After(time.Second):
				t.Fatal("host operation did not open")
			}
			select {
			case <-cancelCalled:
			case <-time.After(time.Second):
				t.Fatal("host HTTP cancel was not called")
			}
			select {
			case <-callbackJoined:
			case <-time.After(time.Second):
				t.Fatal("host callback did not join")
			}
			mu.Lock()
			defer mu.Unlock()
			if cancels != 1 {
				t.Fatalf("cancel calls=%d, want 1", cancels)
			}
			if len(violations) > 0 {
				t.Fatalf("violations=%v", violations)
			}
		})
	}
}

func TestHostStreamBodyCloseReleasesBlockedRead(t *testing.T) {
	readStarted := make(chan struct{})
	readReleased := make(chan struct{})
	streamClosed := make(chan struct{})
	body := &hostStreamBody{
		callbackID: "cb-stream",
		streamID:   "stream-1",
		call: func(method string, payload any) (json.RawMessage, error) {
			switch method {
			case pluginabi.MethodHostHTTPStreamRead:
				close(readStarted)
				<-readReleased
				return json.RawMessage(`{"done":true}`), nil
			case pluginabi.MethodHostHTTPStreamClose:
				close(readReleased)
				close(streamClosed)
				return json.RawMessage(`{}`), nil
			default:
				return nil, fmt.Errorf("unexpected host method %q", method)
			}
		},
	}
	readErr := make(chan error, 1)
	go func() {
		_, err := body.Read(make([]byte, 8))
		readErr <- err
	}()
	select {
	case <-readStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("stream read did not start")
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-readErr:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("Read error=%v, want io.EOF", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream read was not released by stream close")
	}
	select {
	case <-streamClosed:
	default:
		t.Fatal("stream close callback was not invoked")
	}
}

func TestHostHTTPRoundTripCancelableContextSucceeds(t *testing.T) {
	tests := []struct {
		name     string
		accept   string
		doMethod string
		response string
	}{
		{name: "response", doMethod: pluginabi.MethodHostHTTPDo, response: `{"status_code":200,"body":"aGk="}`},
		{name: "stream", accept: "text/event-stream", doMethod: pluginabi.MethodHostHTTPDoStream, response: `{"status_code":200,"chunks":[{"payload":"aGk="}]}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			opened, canceled := 0, 0
			call := func(method string, payload any) (json.RawMessage, error) {
				switch method {
				case pluginabi.MethodHostHTTPOperationOpen:
					opened++
					return json.RawMessage(`{"operation_id":"op-ok"}`), nil
				case test.doMethod:
					request := payload.(map[string]any)
					if request["host_callback_id"] != "cb-ok" || request["operation_id"] != "op-ok" {
						t.Errorf("request=%#v", request)
					}
					return json.RawMessage(test.response), nil
				case pluginabi.MethodHostHTTPCancel:
					canceled++
					return json.RawMessage(`{}`), nil
				default:
					t.Fatalf("method=%q", method)
					return nil, nil
				}
			}
			client, err := newHostHTTPClientWithCall("cb-ok", call)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://qoder.test/chat", strings.NewReader("{}"))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Accept", test.accept)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("Do: %v", err)
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK || string(body) != "hi" {
				t.Fatalf("response=%d %q", resp.StatusCode, body)
			}
			if opened != 1 || canceled != 0 {
				t.Fatalf("operation opens=%d cancels=%d, want 1/0", opened, canceled)
			}
		})
	}
}

func TestHostHTTPStreamCancellationRaceDoesNotLeakStream(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	var cancels int
	var streamTouched bool
	call := func(method string, payload any) (json.RawMessage, error) {
		switch method {
		case pluginabi.MethodHostHTTPOperationOpen:
			return json.RawMessage(`{"operation_id":"op-race"}`), nil
		case pluginabi.MethodHostHTTPDoStream:
			cancel()
			return json.RawMessage(`{"status_code":200,"stream_id":"stream-race"}`), nil
		case pluginabi.MethodHostHTTPCancel:
			mu.Lock()
			cancels++
			mu.Unlock()
			return json.RawMessage(`{}`), nil
		case pluginabi.MethodHostHTTPStreamRead, pluginabi.MethodHostHTTPStreamClose:
			mu.Lock()
			streamTouched = true
			mu.Unlock()
			return json.RawMessage(`{}`), nil
		default:
			return nil, fmt.Errorf("unexpected host method %q", method)
		}
	}
	client, err := newHostHTTPClientWithCall("cb-race", call)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://qoder.test/chat", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	if _, err := client.Do(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("Do error=%v, want context.Canceled", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if cancels != 1 {
		t.Fatalf("cancel calls=%d, want 1", cancels)
	}
	if streamTouched {
		t.Fatal("stream was read or closed by the client instead of the host cancel")
	}
}

func TestHostHTTPPreCanceledContextSkipsHostCalls(t *testing.T) {
	calls := 0
	client, err := newHostHTTPClientWithCall("cb-pre", func(string, any) (json.RawMessage, error) {
		calls++
		return nil, fmt.Errorf("unexpected host call")
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://qoder.test/chat", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Do(req); !errors.Is(err, context.Canceled) {
		t.Fatalf("Do error=%v, want context.Canceled", err)
	}
	if calls != 0 {
		t.Fatalf("host calls=%d, want 0", calls)
	}
}

func TestHostHTTPResponseAcceptsSnakeCase(t *testing.T) {
	var response hostHTTPResponse
	if err := json.Unmarshal([]byte(`{"status_code":202,"headers":{"X-Test":["ok"]},"body":"aGk="}`), &response); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 202 || response.Headers.Get("X-Test") != "ok" || string(response.Body) != "hi" {
		t.Fatalf("response=%#v", response)
	}
}

func TestHostHTTPClientStreamsThroughHostCallbacks(t *testing.T) {
	previous := hostJSONCall
	t.Cleanup(func() { hostJSONCall = previous })
	reads := 0
	closed := false
	hostJSONCall = func(method string, payload any) (json.RawMessage, error) {
		switch method {
		case pluginabi.MethodHostHTTPDoStream:
			return json.RawMessage(`{"status_code":200,"headers":{"Content-Type":["text/event-stream"]},"stream_id":"up-1"}`), nil
		case pluginabi.MethodHostHTTPStreamRead:
			reads++
			if reads == 1 {
				return json.RawMessage(`{"payload":"ZGF0YTogb25lXG5cblxu","done":false}`), nil
			}
			return json.RawMessage(`{"payload":"ZGF0YTogW0RPTkVdXG5cblxu","done":true}`), nil
		case pluginabi.MethodHostHTTPStreamClose:
			closed = true
			return json.RawMessage(`{}`), nil
		default:
			t.Fatalf("method=%q", method)
			return nil, nil
		}
	}
	client, err := newHostHTTPClient("cb-stream")
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "https://qoder.test/chat", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if reads != 2 || !closed || !strings.Contains(string(body), "[DONE]") {
		t.Fatalf("reads=%d closed=%v body=%q", reads, closed, body)
	}
}
