package main

import (
	"errors"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/qoderstream"
)

const paidConfirmedHeader = "Cosy-Paid-Confirmed"

type paidContinueOpen func(qodertransport.StreamRequest) (qodertransport.StreamHandle, error)

func paidContinueAwait(open paidContinueOpen, req qodertransport.StreamRequest, enabled func() bool) (qodertransport.StreamHandle, error) {
	if enabled == nil {
		enabled = continueWithCredits.Load
	}
	h := &paidContinueHandle{openRequest: open, req: req, enabled: enabled}
	inner, err := h.open()
	if err != nil {
		if !h.canRetry(err) {
			return nil, err
		}
		h.confirmationErr = err
		inner, err = h.retry()
		if err != nil {
			return nil, h.confirmationErr
		}
	}
	h.inner = inner
	return h, nil
}

type paidContinueHandle struct {
	openRequest     paidContinueOpen
	req             qodertransport.StreamRequest
	enabled         func() bool
	inner           qodertransport.StreamHandle
	started         bool
	retried         bool
	confirmationErr error
}

func (h *paidContinueHandle) open() (qodertransport.StreamHandle, error) {
	return h.openRequest(h.req)
}

func (h *paidContinueHandle) ReadChunk() ([]byte, error) {
	for {
		chunk, err := h.inner.ReadChunk()
		if err == nil {
			h.started = true
			return chunk, nil
		}
		if h.retried && !h.started {
			return nil, h.confirmationErr
		}
		if !h.canRetry(err) {
			return nil, err
		}
		h.confirmationErr = err
		h.inner.Cancel()
		next, retryErr := h.retry()
		if retryErr != nil {
			return nil, h.confirmationErr
		}
		h.inner = next
	}
}

func (h *paidContinueHandle) Cancel() {
	if h.inner != nil {
		h.inner.Cancel()
	}
}

func (h *paidContinueHandle) canRetry(err error) bool {
	return !h.started && !h.retried && h.enabled() && isPaidConfirmationError(err)
}

func (h *paidContinueHandle) retry() (qodertransport.StreamHandle, error) {
	h.retried = true
	h.req.HeaderOverrides = map[string]string{paidConfirmedHeader: "true"}
	return h.open()
}

func isPaidConfirmationError(err error) bool {
	var business *qodertransport.StreamBusinessError
	return errors.As(err, &business) && (business.Code == 145 || business.Code == 146) && business.Category == qoderstream.CatPaymentConfirmationRequired
}
