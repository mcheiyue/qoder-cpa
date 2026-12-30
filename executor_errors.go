package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/bearer"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/cosy"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/qoderstream"
)

type executorFailure struct {
	code    string
	message string
	status  int
	// retryAfter carries the upstream Retry-After hint in seconds (0 = absent);
	// it reaches the host as pluginabi.Error.RetryAfterSeconds via
	// errorEnvelopeRetry and becomes a Retry-After response header.
	retryAfter int
	cause      error
}

func (e *executorFailure) Error() string { return e.message }
func (e *executorFailure) Unwrap() error { return e.cause }

func classifyExecutorError(err error) *executorFailure {
	var failure *executorFailure
	if errors.As(err, &failure) {
		return failure
	}
	var streamBiz *qodertransport.StreamBusinessError
	if errors.As(err, &streamBiz) {
		retryAfter := streamBiz.RetryAfterSeconds
		if streamBiz.Queue != nil {
			retryAfter = streamBiz.Queue.RetryAfterSeconds
		}
		status := http.StatusBadGateway
		message := streamBiz.Error()
		switch streamBiz.Category {
		case qoderstream.CatContentFilter, "invalid_request":
			status = http.StatusBadRequest
		case qoderstream.CatRateLimited, qoderstream.CatDailyLimit:
			status = http.StatusTooManyRequests
		case qoderstream.CatPaymentConfirmationRequired:
			status = http.StatusPaymentRequired
			message = "payment confirmation required; confirm payment with the provider before retrying"
		}
		return &executorFailure{
			code:       streamBiz.Category,
			message:    message,
			status:     status,
			retryAfter: retryAfter,
			cause:      err,
		}
	}
	var bearerHTTP *bearer.HTTPError
	if errors.As(err, &bearerHTTP) {
		return httpFailure(bearerHTTP.StatusCode, bearerHTTP.RetryAfterSec, bearerHTTP.Error(), string(bearerHTTP.Category()), err)
	}
	var cosyHTTP *cosy.HTTPError
	if errors.As(err, &cosyHTTP) {
		return httpFailure(cosyHTTP.StatusCode, cosyHTTP.RetryAfterSec, cosyHTTP.Error(), string(cosyHTTP.Category()), err)
	}
	if errors.Is(err, context.Canceled) {
		return &executorFailure{code: "client_canceled", message: "request canceled", status: 499, cause: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &executorFailure{code: "upstream_timeout", message: "upstream timed out", status: http.StatusGatewayTimeout, cause: err}
	}
	return &executorFailure{code: "upstream_error", message: err.Error(), status: http.StatusBadGateway, cause: err}
}

// httpFailure maps a transport HTTP error to a safe outward code and appends
// any parsed Retry-After wait to the message.
func httpFailure(status, retrySec int, msg, category string, cause error) *executorFailure {
	if retrySec > 0 {
		msg += " retry_after=" + strconv.Itoa(retrySec) + "s"
	}
	code := qoderstream.StatusCategory(status)
	if category == qoderstream.CatRateLimited {
		status = http.StatusTooManyRequests
		code = qoderstream.CatRateLimited
	}
	return &executorFailure{
		code:       code,
		message:    msg,
		status:     status,
		retryAfter: retrySec,
		cause:      cause,
	}
}
