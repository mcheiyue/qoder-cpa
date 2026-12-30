package qoderstream

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Safe business categories emitted by ClassifyBusiness. These are the only
// category strings the transports may put on StreamError.Message; anything
// else must fall through to SafeErrorCategory/StatusCategory.
const (
	CatQueueUnavailable            = "queue_unavailable" // upstream queue rejection (e.g. 10605), NOT quota exhaustion
	CatDailyLimit                  = "daily_limit_exceeded"
	CatPlanRequired                = "plan_required"
	CatModelUnavailable            = "model_unavailable" // model behind paywall / no entitlement (112 + pricingUrl)
	CatContentFilter               = "content_filter"
	CatPaymentConfirmationRequired = "payment_confirmation_required"
)

// QueuePayload carries the structured queue-rejection payload that rides
// inside upstream error bodies (10605-style). All fields are safe to expose.
type QueuePayload struct {
	IsQueued          bool
	QueueType         string
	ServiceAvailable  bool
	RetryAfterSeconds int
	WaitTime          int
}

type queueProbe struct {
	IsQueued          *bool           `json:"isQueued"`
	QueueType         *string         `json:"queueType"`
	ServiceAvailable  *bool           `json:"serviceAvailable"`
	RetryAfterSeconds *int            `json:"retryAfterSeconds"`
	WaitTime          *int            `json:"waitTime"`
	Body              json.RawMessage `json:"body"`
	Message           json.RawMessage `json:"message"`
	Payload           json.RawMessage `json:"payload"`
}

// ClassifyBusiness maps an upstream business error (code + message + raw
// payload) to a safe category plus any queue payload found in the raw JSON.
// Raw may nest JSON-in-string wrappers up to depth 4 (statusCodeValue envelope,
// body string, message string, payload object).
func ClassifyBusiness(code int, message, raw string) (string, *QueuePayload) {
	q := extractQueue(raw)
	switch {
	case code == 10605:
		return CatQueueUnavailable, q
	case code == 105:
		return "access_denied", q
	case code == 406:
		return CatContentFilter, q
	case isInvalidRequestCode(code):
		return "invalid_request", q
	case code == 112 && hasStructuredField(raw, "pricingUrl", ""):
		return CatModelUnavailable, q
	case code == 112 && strings.Contains(strings.ToLower(message), "access denied"):
		return "access_denied", q
	case isQuotaCode(code):
		return CatRateLimited, q
	case code == 101400 && hasStructuredField(raw, "upstream_code", "insufficient_quota"):
		return CatRateLimited, q
	case code == 145 || code == 146:
		return CatPaymentConfirmationRequired, q
	case q != nil && (q.RetryAfterSeconds > 0 || q.WaitTime > 0 || q.QueueType != "" || !q.ServiceAvailable || q.IsQueued):
		// Queue-shaped payload without a recognizable code is still a queue
		// rejection — never quota exhaustion.
		return CatQueueUnavailable, q
	case code == 429:
		return CatRateLimited, q
	}
	lower := strings.ToLower(message)
	switch {
	case code != 110 && code != 101400 && isQuotaMessage(lower):
		return CatDailyLimit, q
	case strings.Contains(lower, "no usable plan or allowance"):
		return CatPlanRequired, q
	}
	if strings.TrimSpace(message) == "" {
		return StatusCategory(code), q
	}
	return SafeErrorCategory(message), q
}

func isInvalidRequestCode(code int) bool {
	switch code {
	case 416, 430, 80411, 80412, 100400, 100401, 100403:
		return true
	default:
		return false
	}
}

func isQuotaCode(code int) bool {
	return code >= 112 && code <= 119 || code == 122
}

// hasStructuredField checks JSON object fields through the same string/object
// wrappers used by upstream error envelopes. Plain text containing the field
// name is deliberately ignored so only structured upstream metadata can alter
// the outward status.
func hasStructuredField(raw, field, want string) bool {
	return hasStructuredFieldValue(json.RawMessage(raw), strings.ToLower(field), want, 4)
}

func hasStructuredFieldValue(raw json.RawMessage, field, want string, depth int) bool {
	if depth == 0 {
		return false
	}
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		var encoded string
		if json.Unmarshal(raw, &encoded) != nil {
			return false
		}
		return hasStructuredFieldValue(json.RawMessage(encoded), field, want, depth-1)
	}
	for key, value := range object {
		if strings.ToLower(key) == field {
			if want == "" {
				return true
			}
			var actual string
			if json.Unmarshal(value, &actual) == nil && actual == want {
				return true
			}
		}
		if hasStructuredFieldValue(value, field, want, depth-1) {
			return true
		}
	}
	return false
}

// IsQuotaHTTPError identifies known quota messages on authentication-shaped
// HTTP responses without reclassifying credential errors or ordinary content.
func IsQuotaHTTPError(status int, raw []byte) bool {
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return false
	}
	var body struct {
		Code    json.RawMessage `json:"code"`
		Message string          `json:"message"`
		Error   *struct {
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return isQuotaMessage(strings.ToLower(string(raw)))
	}
	if isAuthOrOtherBusinessCode(body.Code) || body.Error != nil && isAuthOrOtherBusinessCode(body.Error.Code) {
		return false
	}
	if isQuotaMessage(strings.ToLower(body.Message)) {
		return true
	}
	return body.Error != nil && isQuotaMessage(strings.ToLower(body.Error.Message))
}

func isAuthOrOtherBusinessCode(raw json.RawMessage) bool {
	code := strings.TrimSpace(string(raw))
	if len(code) >= 2 && code[0] == '"' && code[len(code)-1] == '"' {
		code = code[1 : len(code)-1]
	}
	return code == "105" || code == "110"
}

func isQuotaMessage(lower string) bool {
	return strings.Contains(lower, "billing daily count exceeded") ||
		strings.Contains(lower, "daily allowance exhausted") ||
		strings.Contains(lower, "user quota exhausted")
}

// CatRateLimited mirrors the legacy category string used across transports.
const CatRateLimited = "rate_limited"

// extractQueue walks raw JSON up to 4 levels through body/message/payload
// wrappers (string or object) and merges any queue fields found.
func extractQueue(raw string) *QueuePayload {
	var q QueuePayload
	found := false
	current := raw
	for range 4 {
		var probe queueProbe
		if err := json.Unmarshal([]byte(current), &probe); err != nil {
			break
		}
		if probe.IsQueued != nil {
			q.IsQueued = *probe.IsQueued
			found = true
		}
		if probe.QueueType != nil && *probe.QueueType != "" {
			q.QueueType = *probe.QueueType
			found = true
		}
		if probe.ServiceAvailable != nil {
			q.ServiceAvailable = *probe.ServiceAvailable
			found = true
		}
		if probe.RetryAfterSeconds != nil && *probe.RetryAfterSeconds > 0 {
			q.RetryAfterSeconds = *probe.RetryAfterSeconds
			found = true
		}
		if probe.WaitTime != nil && *probe.WaitTime > 0 {
			q.WaitTime = *probe.WaitTime
			found = true
		}
		next := descendJSON(probe.Body, probe.Message, probe.Payload)
		if next == "" {
			break
		}
		current = next
	}
	if !found {
		return nil
	}
	return &q
}

// descendJSON returns the first candidate that is (or string-decodes to) a
// JSON object, so queue fields can live inside a JSON-in-string wrapper.
func descendJSON(candidates ...json.RawMessage) string {
	for _, cand := range candidates {
		if len(cand) == 0 || string(cand) == "null" {
			continue
		}
		trimmed := strings.TrimSpace(string(cand))
		if strings.HasPrefix(trimmed, "{") {
			return trimmed
		}
		var s string
		if json.Unmarshal(cand, &s) == nil {
			s = strings.TrimSpace(s)
			if strings.HasPrefix(s, "{") {
				return s
			}
		}
	}
	return ""
}

// ParseRetryAfter converts a Retry-After header (delta-seconds or HTTP-date)
// into seconds from now. Returns 0 when absent, malformed, or already past.
func ParseRetryAfter(header string, now time.Time) int {
	h := strings.TrimSpace(header)
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil {
		if secs < 0 {
			return 0
		}
		return secs
	}
	if t, err := http.ParseTime(h); err == nil {
		d := int(t.Sub(now).Round(time.Second).Seconds())
		if d < 0 {
			return 0
		}
		return d
	}
	return 0
}
