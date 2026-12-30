package main

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/mcheiyue/qoder-cpa/internal/qodertransport"
	"github.com/mcheiyue/qoder-cpa/internal/qodertransport/qoderstream"
)

func TestClassifyExecutorErrorP1_StreamBusinessStatus(t *testing.T) {
	tests := []struct {
		category string
		status   int
	}{
		{qoderstream.CatContentFilter, http.StatusBadRequest},
		{"invalid_request", http.StatusBadRequest},
		{qoderstream.CatRateLimited, http.StatusTooManyRequests},
		{qoderstream.CatPaymentConfirmationRequired, http.StatusPaymentRequired},
		{"queue_unavailable", http.StatusBadGateway},
		{"upstream_error", http.StatusBadGateway},
	}
	for _, tt := range tests {
		t.Run(tt.category, func(t *testing.T) {
			f := classifyExecutorError(&qodertransport.StreamBusinessError{Code: 700001, Category: tt.category})
			if f.status != tt.status {
				t.Fatalf("status: got %d, want %d (failure=%+v)", f.status, tt.status, f)
			}
			if f.code != tt.category {
				t.Fatalf("code: got %q, want %q", f.code, tt.category)
			}
		})
	}
}

func TestClassifyExecutorErrorP1_PaymentRequiresExplicitConfirmation(t *testing.T) {
	for _, code := range []int{145, 146} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			f := classifyExecutorError(&qodertransport.StreamBusinessError{Code: code, Category: qoderstream.CatPaymentConfirmationRequired})
			if f.status != http.StatusPaymentRequired || f.message != "payment confirmation required; confirm payment with the provider before retrying" {
				t.Fatalf("payment failure must require explicit confirmation, got %+v", f)
			}
		})
	}
}
