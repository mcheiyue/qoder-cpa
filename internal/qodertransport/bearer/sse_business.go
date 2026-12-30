package bearer

import (
	"encoding/json"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/qoderstream"
)

type wireBearerError struct {
	Choices []struct{}      `json:"choices"`
	Error   json.RawMessage `json:"error"`
	Code    json.Number     `json:"code"`
	Message string          `json:"message"`
}

func safeErrorCategory(msg string) string { return qoderstream.SafeErrorCategory(msg) }
func isRateLimitText(content string) bool { return qoderstream.IsRateLimitText(content) }

func classifyError(raw string) (SSEEvent, bool) {
	var we wireBearerError
	if err := json.Unmarshal([]byte(raw), &we); err != nil || len(we.Choices) > 0 {
		return SSEEvent{}, false
	}
	if we.Code == "" {
		if we.Message == "" && len(we.Error) == 0 {
			return SSEEvent{}, false
		}
		business := qoderstream.HTTPBusinessError(400, []byte(raw))
		if business == nil {
			return SSEEvent{}, false
		}
		return SSEEvent{Type: SSEError, StreamError: &StreamError{
			Code: business.Code, Message: business.Category, OutputLimit: business.OutputLimit,
		}}, true
	}
	code, err := we.Code.Int64()
	if err != nil {
		return SSEEvent{}, false
	}
	cat, q := qoderstream.ClassifyBusiness(int(code), we.Message, raw)
	outputLimit := 0
	if business := qoderstream.HTTPBusinessError(400, []byte(raw)); business != nil {
		outputLimit = business.OutputLimit
		if outputLimit > 0 {
			cat = business.Category
		}
	}
	return SSEEvent{Type: SSEError, StreamError: &StreamError{
		Code: int(code), Message: cat, Queue: q, OutputLimit: outputLimit,
	}}, true
}
