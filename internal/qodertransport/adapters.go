package qodertransport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/mcheiyue/qoder-cpa/internal/qoderauth"
	"github.com/mcheiyue/qoder-cpa/internal/qoderidentity"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/bearer"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

// NewCredentialSelector builds the three explicit adapters for one account.
func NewCredentialSelector(client *http.Client, cred qoderauth.Credential, resolve ModelResolver) (*Selector, error) {
	identity := qoderidentity.Desktop()
	cosyConfig := func(endpoint cosy.Endpoint) cosy.Config {
		return cosy.Config{HTTPClient: client, Endpoint: endpoint, MachineID: string(cred.MachineID), UserID: cred.UserID, OrganizationID: cred.OrganizationID, OrganizationTags: cred.OrganizationTags, DataPolicy: identity.DataPolicy}
	}
	cosy2, err := cosy.NewTransport(cosyConfig(cosy.EndpointAPI2))
	if err != nil {
		return nil, err
	}
	cosy3, err := cosy.NewTransport(cosyConfig(cosy.EndpointAPI3))
	if err != nil {
		return nil, err
	}
	bearerTransport, err := bearer.NewTransport(bearer.Config{HTTPClient: client, Token: cred.AccessToken})
	if err != nil {
		return nil, err
	}
	cosyCN, err := cosy.NewTransport(cosyConfig(cosy.EndpointCN))
	if err != nil {
		return nil, err
	}
	runtime := cosy.RuntimeFields{EncryptUserInfo: cred.RuntimeInfo, Key: cred.RuntimeKey}
	return NewSelector(
		&cosyAdapter{transport: cosy2, runtime: runtime, resolve: resolve},
		&cosyAdapter{transport: cosy3, runtime: runtime, resolve: resolve},
		&bearerAdapter{transport: bearerTransport, resolve: resolve},
		&cosyAdapter{transport: cosyCN, runtime: runtime, resolve: resolve},
	)
}

type cosyAdapter struct {
	transport *cosy.Transport
	runtime   cosy.RuntimeFields
	resolve   ModelResolver
}

// 在模型解析后比较实际输出预算；上游给出的范围不能提高预算或触发相同请求。
func (req StreamRequest) parse(resolve ModelResolver) (chatPayload, error) {
	p, err := parseChatPayload(req.Body, resolve)
	refusal := req.OutputRetry
	if err != nil || refusal == nil {
		return p, err
	}
	current := p.MaxOutputTokens
	if p.MaxCompletionTokens != nil {
		current = *p.MaxCompletionTokens
	} else if p.MaxTokens != nil {
		current = *p.MaxTokens
	}
	if refusal.OutputLimit <= 0 || current <= refusal.OutputLimit || (p.MaxOutputTokens > 0 && p.MaxOutputTokens <= refusal.OutputLimit) {
		return chatPayload{}, refusal
	}
	p.MaxOutputTokens = refusal.OutputLimit
	return p, nil
}

func (a *cosyAdapter) StreamChat(ctx context.Context, req StreamRequest) (StreamHandle, error) {
	payload, err := req.parse(a.resolve)
	if err != nil {
		return nil, err
	}
	input, err := toCosyRequest(payload, req)
	if err != nil {
		return nil, err
	}
	input.BeginAt = time.Now()
	body, err := cosy.BuildChatBody(input)
	if err != nil {
		return nil, err
	}
	response, err := a.transport.Stream(ctx, cosy.StreamRequest{
		RuntimeFields: a.runtime, RequestBody: body, RequestID: req.ID, CosyVersion: qoderidentity.Desktop().CosyVersion,
		ModelKey: input.ModelKey, ModelSource: input.ModelSource, BusinessProduct: input.BusinessProduct,
		HeaderOverrides: req.HeaderOverrides,
	})
	if err != nil {
		return nil, err
	}
	return newTextToolFallback(&cosyHandle{
		response:    response,
		handleState: handleState{id: completionID(req.ID), model: payload.PublicModel},
	}, len(payload.Tools) > 0, completionID(req.ID), payload.PublicModel), nil
}

type bearerAdapter struct {
	transport *bearer.Transport
	resolve   ModelResolver
}

func (a *bearerAdapter) StreamChat(ctx context.Context, req StreamRequest) (StreamHandle, error) {
	payload, err := req.parse(a.resolve)
	if err != nil {
		return nil, err
	}
	input, err := toBearerRequest(payload, req)
	if err != nil {
		return nil, err
	}
	response, err := a.transport.Stream(ctx, input)
	if err != nil {
		return nil, err
	}
	return newTextToolFallback(&bearerHandle{
		response:    response,
		handleState: handleState{id: completionID(req.ID), model: payload.PublicModel},
	}, len(payload.Tools) > 0, completionID(req.ID), payload.PublicModel), nil
}

func completionID(requestID string) string {
	if requestID == "" {
		requestID = "qoder"
	}
	return "chatcmpl-" + requestID
}

type handleState struct {
	id       string
	model    string
	terminal bool
	done     bool
}

func (s *handleState) finishChunk(raw string) ([]byte, error) {
	// 末帧可以同时携带正文、工具参数和用量，只有单独的 DONE 需要合成 stop。
	var chunk chatChunk
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
			return nil, err
		}
	} else {
		reason := "stop"
		chunk.Choices = []chatChoice{{FinishReason: &reason}}
	}
	chunk.ID, chunk.Object, chunk.Model = s.id, "chat.completion.chunk", s.model
	s.terminal = true
	return marshalSSE(chunk)
}

type cosyHandle struct {
	response *cosy.StreamResponse
	handleState
}

func (h *cosyHandle) ReadChunk() ([]byte, error) {
	if h.handleState.done {
		return nil, io.EOF
	}
	for {
		event, err := h.response.Parser.ParseContext(h.response.Context)
		if err != nil {
			if err == io.EOF && h.handleState.terminal {
				h.handleState.done = true
				return doneSSE(), nil
			}
			return nil, err
		}
		if event.Done {
			if !h.handleState.terminal {
				return h.handleState.finishChunk("")
			}
			h.handleState.done = true
			return doneSSE(), nil
		}
		chunk, emit, err := cosyEventChunk(h.id, h.model, event, &h.handleState)
		if err != nil || emit {
			return chunk, err
		}
	}
}

func (h *cosyHandle) Cancel() { h.response.Cancel() }

type bearerHandle struct {
	response *bearer.StreamResponse
	handleState
}

func (h *bearerHandle) ReadChunk() ([]byte, error) {
	if h.handleState.done {
		return nil, io.EOF
	}
	for {
		event, err := h.response.Parser.ParseContext(h.response.Context)
		if err != nil {
			if err == io.EOF && h.handleState.terminal {
				h.handleState.done = true
				return doneSSE(), nil
			}
			return nil, err
		}
		if event.Done {
			if !h.handleState.terminal {
				return h.handleState.finishChunk("")
			}
			h.handleState.done = true
			return doneSSE(), nil
		}
		chunk, emit, err := bearerEventChunk(h.id, h.model, event, &h.handleState)
		if err != nil || emit {
			return chunk, err
		}
	}
}

func (h *bearerHandle) Cancel() { h.response.Cancel() }

func streamError(code int, category string) error {
	if category == "" {
		return fmt.Errorf("qodertransport: upstream stream error %d", code)
	}
	return fmt.Errorf("qodertransport: upstream stream error %d (%s)", code, category)
}

var errUnknownStream = errors.New("qodertransport: upstream stream error")
