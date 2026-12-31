package bearer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/qoderstream"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/streamlife"
)

const (
	defaultEndpoint = "https://api2-v2.qoder.sh/model/v1/chat/completions"
	defaultUA       = "Qoder-CPA/1.0"
)

// ErrInvalidTestEndpoint is returned when BaseURL is set without AllowTestEndpoint or with a non-loopback address.
var ErrInvalidTestEndpoint = errors.New("bearer: BaseURL requires AllowTestEndpoint=true and loopback address")

// ErrEmptyModel is returned when StreamRequest.Model is empty.
var ErrEmptyModel = errors.New("bearer: model must not be empty")

// ErrEmptyMessages is returned when StreamRequest.Messages is empty.
var ErrEmptyMessages = errors.New("bearer: messages must not be empty")

// Transport sends OpenAI-compatible chat requests to a single Qoder bearer endpoint.
type Transport struct {
	httpClient  *http.Client
	token       string
	endpoint    string
	baseURL     string
	timeout     time.Duration
	idleTimeout bool
	userAgent   string
}

// Config holds transport configuration.
type Config struct {
	HTTPClient        *http.Client
	Token             string // required: Bearer token
	BaseURL           string // test-only: override endpoint URL
	Timeout           time.Duration
	AllowTestEndpoint bool   // must be true when BaseURL is set
	UserAgent         string // override default UA
}

// NewTransport validates config and returns a Transport.
func NewTransport(cfg Config) (*Transport, error) {
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("bearer: token must not be empty")
	}
	if cfg.BaseURL != "" && (!cfg.AllowTestEndpoint || !isLoopbackURL(cfg.BaseURL)) {
		return nil, ErrInvalidTestEndpoint
	}
	idleTimeout := cfg.Timeout == 0
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{}
	}
	if idleTimeout {
		cfg.Timeout = streamlife.DefaultTimeout
	}
	ua := cfg.UserAgent
	if ua == "" {
		ua = defaultUA
	}
	return &Transport{
		httpClient:  cfg.HTTPClient,
		token:       cfg.Token,
		endpoint:    defaultEndpoint,
		baseURL:     cfg.BaseURL,
		timeout:     cfg.Timeout,
		idleTimeout: idleTimeout,
		userAgent:   ua,
	}, nil
}

// StreamRequest is the input for a streaming chat request.
type StreamRequest struct {
	Model               string
	Messages            []Message
	Tools               []Tool
	ToolChoice          json.RawMessage // string or structured tool_choice at the wire boundary
	Temperature         *float64
	MaxTokens           *int
	ReasoningEffort     *string
	MaxCompletionTokens *int
	ParallelToolCalls   *bool
	RequestID           string
	SessionID           string
	HeaderOverrides     map[string]string
}

// StreamResponse holds the SSE parser for a streaming response.
type StreamResponse struct {
	Context   context.Context
	Cancel    context.CancelFunc
	Parser    *SSEParser
	Resp      *http.Response
	lifecycle *streamlife.Lifecycle
}

// CloseError reports a response-body close error observed during cancellation.
func (r *StreamResponse) CloseError() error { return r.lifecycle.CloseError() }

// Stream sends a request and returns an SSE parser.
func (t *Transport) Stream(ctx context.Context, req StreamRequest) (*StreamResponse, error) {
	if req.Model == "" {
		return nil, ErrEmptyModel
	}
	if len(req.Messages) == 0 {
		return nil, ErrEmptyMessages
	}
	body, err := buildRequestBody(req)
	if err != nil {
		return nil, fmt.Errorf("bearer: build request: %w", err)
	}
	url := t.endpoint
	if t.baseURL != "" {
		url = strings.TrimRight(t.baseURL, "/") + "/model/v1/chat/completions"
	}
	lifecycle := streamlife.New(ctx, t.timeout, t.idleTimeout)
	streamCtx := lifecycle.Context()
	streamCancel := lifecycle.Cancel
	httpReq, err := http.NewRequestWithContext(streamCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		streamCancel()
		return nil, fmt.Errorf("bearer: create request: %w", err)
	}
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Authorization", "Bearer "+t.token)
	httpReq.Header.Set("Cache-Control", "no-cache")
	httpReq.Header.Set("Connection", "keep-alive")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", t.userAgent)
	for k, v := range req.HeaderOverrides {
		httpReq.Header.Set(k, v)
	}
	httpReq.ContentLength = int64(len(body))

	resp, err := t.httpClient.Do(httpReq)
	if err != nil {
		cause := lifecycle.Err()
		streamCancel()
		if cause != nil {
			return nil, cause
		}
		return nil, fmt.Errorf("bearer: HTTP request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		body, readErr := readAndClose(lifecycle.WrapBody(resp.Body))
		lifecycle.Complete()
		category := classifyHTTPStatus(resp.StatusCode)
		if readErr == nil && len(body) < 64*1024 {
			if business := qoderstream.HTTPBusinessError(resp.StatusCode, body); business != nil {
				business.RetryAfterSeconds = qoderstream.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now())
				return nil, business
			}
		}
		if qoderstream.IsQuotaHTTPError(resp.StatusCode, body) {
			category = CatRateLimited
		}
		return nil, &HTTPError{
			StatusCode:    resp.StatusCode,
			category:      category,
			detail:        summarizeErrorBody(body),
			readErr:       readErr,
			RetryAfterSec: qoderstream.ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
		}
	}
	ct := resp.Header.Get("Content-Type")
	if !isTextEventStream(ct) {
		if err := drainAndClose(lifecycle.WrapBody(resp.Body)); err != nil {
			lifecycle.Complete()
			return nil, fmt.Errorf("bearer: close invalid response: %w", err)
		}
		lifecycle.Complete()
		return nil, &InvalidContentTypeError{ContentType: ct}
	}
	resp.Body = lifecycle.WrapBody(resp.Body)
	return &StreamResponse{
		Context: streamCtx,
		Cancel:  lifecycle.Cancel,
		Parser: newSSEParser(resp.Body, func(err error) {
			if err == nil {
				lifecycle.Complete()
			} else {
				lifecycle.Fail(err)
			}
		}),
		Resp:      resp,
		lifecycle: lifecycle,
	}, nil
}

func buildRequestBody(req StreamRequest) ([]byte, error) {
	body := requestBody{
		Model:    req.Model,
		Messages: req.Messages,
		Stream:   true,
		StreamOptions: streamOptions{
			IncludeUsage: true,
		},
	}
	if len(req.Tools) > 0 {
		body.Tools = req.Tools
	}
	if len(req.ToolChoice) > 0 {
		body.ToolChoice = req.ToolChoice
	}
	if req.Temperature != nil {
		body.Temperature = req.Temperature
	}
	if req.MaxTokens != nil {
		body.MaxTokens = req.MaxTokens
	}
	if req.ReasoningEffort != nil {
		body.ReasoningEffort = req.ReasoningEffort
	}
	if req.MaxCompletionTokens != nil {
		body.MaxCompletionTokens = req.MaxCompletionTokens
	}
	if req.ParallelToolCalls != nil {
		body.ParallelToolCalls = req.ParallelToolCalls
	}
	if req.RequestID != "" || req.SessionID != "" {
		body.Metadata = requestMetadata{
			RequestID: req.RequestID,
			SessionID: req.SessionID,
		}
	}
	return json.Marshal(body)
}

// isTextEventStream checks whether ct is text/event-stream, allowing optional charset.
func isTextEventStream(ct string) bool {
	ct = strings.TrimSpace(strings.ToLower(ct))
	if !strings.HasPrefix(ct, "text/event-stream") {
		return false
	}
	rest := ct[len("text/event-stream"):]
	return rest == "" || rest[0] == ';' || rest[0] == ' '
}

func readAndClose(body io.ReadCloser) ([]byte, error) {
	data, readErr := io.ReadAll(io.LimitReader(body, 64*1024))
	closeErr := body.Close()
	if readErr != nil && closeErr != nil {
		return data, errors.Join(readErr, closeErr)
	}
	if readErr != nil {
		return data, readErr
	}
	return data, closeErr
}

func drainAndClose(body io.ReadCloser) error {
	_, err := readAndClose(body)
	return err
}
