package qodertransport

import (
	"testing"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/bearer"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
)

func TestEventChunkCarriesOutputLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		event interface{}
		get   func(error) int
	}{
		{
			name:  "cosy",
			event: cosy.SSEEvent{Type: cosy.SSEError, StreamError: &cosy.StreamError{Code: 400, Message: "invalid_request", OutputLimit: 4096}},
			get: func(err error) int {
				var e *StreamBusinessError
				if !asStreamBusinessError(err, &e) {
					return 0
				}
				return e.OutputLimit
			},
		},
		{
			name:  "bearer",
			event: bearer.SSEEvent{Type: bearer.SSEError, StreamError: &bearer.StreamError{Code: 400, Message: "invalid_request", OutputLimit: 8192}},
			get: func(err error) int {
				var e *StreamBusinessError
				if !asStreamBusinessError(err, &e) {
					return 0
				}
				return e.OutputLimit
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var err error
			switch event := tc.event.(type) {
			case cosy.SSEEvent:
				_, _, err = cosyEventChunk("id", "model", event, &handleState{})
			case bearer.SSEEvent:
				_, _, err = bearerEventChunk("id", "model", event, &handleState{})
			}
			if got := tc.get(err); got == 0 {
				t.Fatalf("error=%v, output limit missing", err)
			} else if tc.name == "cosy" && got != 4096 || tc.name == "bearer" && got != 8192 {
				t.Fatalf("output limit=%d", got)
			}
		})
	}
}
