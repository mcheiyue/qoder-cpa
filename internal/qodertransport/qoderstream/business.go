package qoderstream

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// StreamBusinessError is a typed error for SSE business errors that
// carries structured code/category/reset-at without exposing raw upstream body.
type StreamBusinessError struct {
	Code              int
	Category          string
	ResetAt           time.Time // zero if not present
	OuterCode         int       // outer HTTP/wrapper status (0 when absent)
	Queue             *QueuePayload
	OutputLimit       int
	RetryAfterSeconds int
}

var outputRange = regexp.MustCompile(`(?i)^(?:error in upstream response:\s*)?range of max_tokens should be \[\s*([0-9]+)\s*,\s*([0-9]+)\s*\]\.?$`)

// 只接受明确的输出上限，不能在 choices、请求回显或上下文长度错误中搜索数字。
func OutputLimit(raw string) int {
	for range 4 {
		raw = strings.TrimSpace(raw)
		if match := outputRange.FindStringSubmatch(raw); match != nil {
			lo, e1 := strconv.Atoi(match[1])
			hi, e2 := strconv.Atoi(match[2])
			if e1 == nil && e2 == nil && lo >= 0 && hi >= lo {
				return hi
			}
			return 0
		}
		var v struct {
			Message                       string `json:"message"`
			Details, Error, Body, Choices json.RawMessage
		}
		if json.Unmarshal([]byte(raw), &v) != nil || len(v.Choices) > 0 {
			return 0
		}
		raw = descendJSON(v.Details, v.Error, v.Body)
		if raw == "" {
			raw = v.Message
		}
	}
	return 0
}

// HTTP 与流内业务错误共用分类；未知错误保留原传输层状态和 Retry-After。
func HTTPBusinessError(status int, body []byte) *StreamBusinessError {
	if status != 400 && status != 403 && status != 406 && status != 422 {
		return nil
	}
	raw := string(body)
	var v struct {
		Code    json.Number
		Message string
		Error   json.RawMessage
	}
	if json.Unmarshal(body, &v) == nil && v.Code == "" && len(v.Error) > 0 {
		_ = json.Unmarshal(v.Error, &v)
	}
	code, _ := strconv.Atoi(v.Code.String())
	cat, _ := ClassifyBusiness(code, v.Message, raw)
	e := &StreamBusinessError{Code: code, Category: cat, OuterCode: status}
	if (status == 400 || status == 422) && (code == 0 || code == 400 || isInvalidRequestCode(code) || code == 101400 && cat != CatRateLimited) {
		if limit := OutputLimit(raw); limit > 0 {
			e.OutputLimit = limit
			e.Category = "invalid_request"
			return e
		}
	}
	if code == 406 || isInvalidRequestCode(code) || code == 145 || code == 146 || (isQuotaCode(code) || code == 101400) && cat == CatRateLimited {
		return e
	}
	return nil
}

func (e *StreamBusinessError) Error() string {
	base := "qodertransport: upstream stream error " + itoa(e.Code) + " (" + e.Category + ")"
	if e.Queue != nil {
		if e.Queue.RetryAfterSeconds > 0 {
			base += " retry=" + itoa(e.Queue.RetryAfterSeconds) + "s"
		} else if e.Queue.WaitTime > 0 {
			base += " wait=" + itoa(e.Queue.WaitTime) + "s"
		}
	}
	if !e.ResetAt.IsZero() {
		base += " reset=" + e.ResetAt.Format(time.RFC3339)
	}
	return base
}

// itoa is a minimal int-to-string to avoid importing strconv here.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
