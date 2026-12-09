package bearer

import (
	"errors"
	"io"
	"testing"
)

func TestSSEParser_PropagatesNonEOFReadErrors(t *testing.T) {
	readErr := errors.New("reader failed")
	for _, tc := range []struct {
		name        string
		steps       []readStep
		wantEvent   SSEEventType
		wantReadErr bool
	}{
		{
			name:        "before any event",
			steps:       []readStep{{err: readErr}},
			wantReadErr: true,
		},
		{
			name: "after complete event",
			steps: []readStep{
				{data: "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n"},
				{err: readErr},
			},
			wantEvent:   SSETextDelta,
			wantReadErr: true,
		},
		{
			name:        "partial event",
			steps:       []readStep{{data: "data: {\"choices\":[", err: readErr}},
			wantReadErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &sequenceReader{steps: tc.steps}
			parser := NewSSEParser(r)

			event, err := parser.Parse()
			if tc.wantEvent != SSEUnknown {
				if err != nil {
					t.Fatalf("first parse: %v", err)
				}
				if event.Type != tc.wantEvent {
					t.Fatalf("event type: got %d, want %d", event.Type, tc.wantEvent)
				}
				_, err = parser.Parse()
			}
			if !tc.wantReadErr || !errors.Is(err, readErr) {
				t.Fatalf("read error: got %v, want %v", err, readErr)
			}
			if r.reads > len(tc.steps)+1 {
				t.Fatalf("reader spun after error: %d reads", r.reads)
			}
		})
	}
}

type readStep struct {
	data string
	err  error
}

type sequenceReader struct {
	steps []readStep
	reads int
}

func (r *sequenceReader) Read(p []byte) (int, error) {
	r.reads++
	if len(r.steps) == 0 {
		return 0, io.EOF
	}
	step := r.steps[0]
	r.steps = r.steps[1:]
	n := copy(p, step.data)
	return n, step.err
}
