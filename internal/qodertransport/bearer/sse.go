package bearer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
)

// SSEParser is an incremental SSE parser with context support and size limits.
type SSEParser struct {
	reader     *bufio.Reader
	data       bytes.Buffer
	event      string
	seenDone   bool
	aborted    bool
	pendingErr error
	textTail   string // rolling tail of adjacent text deltas for rate-limit phrases
	onFinish   func(error)
	finishOnce sync.Once
}

// NewSSEParser wraps a reader in an incremental SSE parser.
func NewSSEParser(r io.Reader) *SSEParser { return newSSEParser(r, nil) }

func newSSEParser(r io.Reader, onFinish func(error)) *SSEParser {
	return &SSEParser{
		reader:   bufio.NewReaderSize(r, 64*1024),
		onFinish: onFinish,
	}
}

func (p *SSEParser) finish(err error) {
	if p.onFinish != nil {
		p.finishOnce.Do(func() { p.onFinish(err) })
	}
}

// Parse reads the next event using context.Background().
func (p *SSEParser) Parse() (SSEEvent, error) {
	return p.ParseContext(context.Background())
}

// ParseContext reads the next SSE event, respecting ctx cancellation.
func (p *SSEParser) ParseContext(ctx context.Context) (SSEEvent, error) {
	if p.aborted {
		return SSEEvent{}, io.EOF
	}
	for {
		if err := context.Cause(ctx); err != nil {
			p.finish(err)
			return SSEEvent{}, err
		}
		if p.pendingErr != nil {
			readErr := p.pendingErr
			p.pendingErr = nil
			p.aborted = true
			p.finish(readErr)
			return SSEEvent{}, readErr
		}
		line, err := p.reader.ReadString('\n')
		if err != nil && err != io.EOF {
			if ctxErr := context.Cause(ctx); ctxErr != nil {
				p.finish(ctxErr)
				return SSEEvent{}, ctxErr
			}
			p.pendingErr = err
		}
		if len(line) > maxLineBytes+2 {
			p.data.Reset()
			p.aborted = true
			p.finish(io.ErrShortBuffer)
			return SSEEvent{}, io.ErrShortBuffer
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			if p.data.Len() > 0 {
				return p.dispatch(), nil
			}
			if p.pendingErr != nil {
				readErr := p.pendingErr
				p.pendingErr = nil
				p.aborted = true
				p.finish(readErr)
				return SSEEvent{}, readErr
			}
			if err == io.EOF {
				if cause := context.Cause(ctx); cause != nil {
					p.finish(cause)
					return SSEEvent{}, cause
				}
				return p.eofFallback()
			}
			continue
		}
		if strings.HasPrefix(trimmed, "event:") {
			p.event = strings.TrimSpace(trimmed[6:])
		} else if strings.HasPrefix(trimmed, "data:") {
			d := strings.TrimSpace(trimmed[5:])
			if p.data.Len() > 0 {
				p.data.WriteByte('\n')
			}
			if _, err := p.data.WriteString(d); err != nil {
				p.finish(err)
				return SSEEvent{}, err
			}
			if p.data.Len() > maxEventBytes {
				p.aborted = true
				p.finish(ErrEventTooLarge)
				return SSEEvent{}, ErrEventTooLarge
			}
		}
		if p.pendingErr != nil {
			readErr := p.pendingErr
			p.pendingErr = nil
			p.aborted = true
			p.finish(readErr)
			return SSEEvent{}, readErr
		}
		if err == io.EOF {
			if p.data.Len() > 0 {
				return p.dispatch(), nil
			}
			if cause := context.Cause(ctx); cause != nil {
				p.finish(cause)
				return SSEEvent{}, cause
			}
			return p.eofFallback()
		}
	}
}

func (p *SSEParser) eofFallback() (SSEEvent, error) {
	p.aborted = true
	if p.seenDone {
		p.finish(nil)
		return SSEEvent{}, io.EOF
	}
	p.finish(ErrMissingTerminal)
	return SSEEvent{}, ErrMissingTerminal
}

func (p *SSEParser) dispatch() SSEEvent {
	raw := strings.TrimSpace(p.data.String())
	p.data.Reset()
	p.event = ""

	if isTerminal(raw) {
		p.seenDone = true
		p.aborted = true
		p.finish(nil)
		return SSEEvent{Type: SSETerminal, Done: true}
	}

	ev := classifyEvent(raw)
	if ev.Type == SSETerminal {
		p.seenDone = true
	}
	if ev.Type == SSETextDelta && ev.TextDelta != nil {
		// Keep a rolling tail of adjacent text deltas so a rate-limit phrase
		// split across chunks is still detected.
		p.textTail = rateTail(p.textTail, ev.TextDelta.Content)
		if isRateLimitText(p.textTail) {
			ev = SSEEvent{Type: SSEError, StreamError: &StreamError{Code: 429, Message: "rate_limited"}}
		}
	} else {
		p.textTail = ""
	}
	if ev.Done {
		p.seenDone = true
		p.aborted = true
		p.finish(nil)
	}
	return ev
}

// rateTail keeps only the last bytes needed to span the rate-limit phrase.
func rateTail(prev, add string) string {
	s := prev + add
	const maxTail = 96
	if len(s) > maxTail {
		s = s[len(s)-maxTail:]
	}
	return s
}

// classifyEvent parses the JSON payload and returns a typed SSEEvent.
func classifyEvent(payload string) SSEEvent {
	if isTerminal(payload) {
		return SSEEvent{Type: SSETerminal, Done: true}
	}

	if ev, ok := classifyError(payload); ok {
		return ev
	}

	// Usage-only block (no choices, just usage)
	if ev, ok := classifyUsage(payload); ok {
		return ev
	}

	// OpenAI-style choices with optional finish_reason
	return classifyChoices(payload)
}

func classifyUsage(raw string) (SSEEvent, bool) {
	var wu wireUsageBlock
	if err := json.Unmarshal([]byte(raw), &wu); err != nil {
		return SSEEvent{}, false
	}
	if len(wu.Choices) > 0 {
		return SSEEvent{}, false
	}
	if wu.Usage == nil || (wu.Usage.PromptTokens == 0 && wu.Usage.CompletionTokens == 0 && wu.Usage.TotalTokens == 0) {
		return SSEEvent{}, false
	}
	return SSEEvent{
		Type: SSEUsage,
		Usage: &Usage{
			PromptTokens:     wu.Usage.PromptTokens,
			CompletionTokens: wu.Usage.CompletionTokens,
			TotalTokens:      wu.Usage.TotalTokens,
			ReasoningTokens:  wu.Usage.CompletionTokensDetails.ReasoningTokens,
			CachedTokens:     wu.Usage.PromptTokensDetails.CachedTokens,
		},
		rawID:      wu.ID,
		rawModel:   wu.Model,
		rawCreated: wu.Created,
	}, true
}

func classifyChoices(raw string) SSEEvent {
	var wc wireChunk
	if err := json.Unmarshal([]byte(raw), &wc); err != nil {
		return SSEEvent{Type: SSEError, StreamError: &StreamError{Message: "invalid JSON"}}
	}
	ev := SSEEvent{
		rawID:      wc.ID,
		rawModel:   wc.Model,
		rawCreated: wc.Created,
	}
	for _, ch := range wc.Choices {
		if ch.FinishReason != nil {
			ev.Type = SSETerminal
			ev.TerminalJSON = raw
			ev.finishReason = *ch.FinishReason
			ev.hasFinish = true
			return ev
		}
		d := ch.Delta
		if d.ReasoningContent != nil && *d.ReasoningContent != "" {
			ev.Type = SSEReasoningDelta
			ev.ReasoningDelta = &ReasoningDelta{Content: *d.ReasoningContent}
			return ev
		}
		if d.Content != nil && *d.Content != "" {
			// Check for rate-limit phrase before emitting
			if isRateLimitText(*d.Content) {
				ev.Type = SSEError
				ev.StreamError = &StreamError{
					Code:    429,
					Message: "rate_limited",
				}
				return ev
			}
			ev.Type = SSETextDelta
			ev.TextDelta = &TextDelta{Content: *d.Content}
			return ev
		}
		if len(d.ToolCalls) > 0 {
			t := d.ToolCalls[0]
			ev.Type = SSEToolDelta
			ev.ToolDelta = &ToolDelta{
				Index:     t.Index,
				ID:        t.ID,
				Name:      t.Function.Name,
				Arguments: t.Function.Arguments,
			}
			return ev
		}
	}
	return ev
}

// wireUsageBlock is used to detect usage-only chunks (no choices).
type wireUsageBlock struct {
	ID      string     `json:"id"`
	Model   string     `json:"model"`
	Created int64      `json:"created"`
	Choices []struct{} `json:"choices"`
	Usage   *wireUsage `json:"usage,omitempty"`
}
