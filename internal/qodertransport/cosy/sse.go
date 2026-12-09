package cosy

import (
	"bufio"
	"bytes"
	"context"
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
		// Check line length before trimming.
		if len(line) > maxLineBytes+2 { // +2 for \r\n
			p.data.Reset()
			p.aborted = true
			p.finish(io.ErrShortBuffer)
			return SSEEvent{}, io.ErrShortBuffer
		}
		trimmed := strings.TrimRight(line, "\r\n")

		if trimmed == "" {
			// Blank line: dispatch accumulated data.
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
		// timer: line is ignored.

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

// eofFallback returns the right error when the stream ends.
func (p *SSEParser) eofFallback() (SSEEvent, error) {
	p.aborted = true
	if p.seenDone {
		p.finish(nil)
		return SSEEvent{}, io.EOF
	}
	p.finish(ErrMissingTerminal)
	return SSEEvent{}, ErrMissingTerminal
}

// dispatch builds a typed SSEEvent from the accumulated data buffer.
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
