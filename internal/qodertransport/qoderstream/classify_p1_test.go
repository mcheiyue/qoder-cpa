package qoderstream

import (
	"strconv"
	"testing"
)

func TestClassifyBusinessP1_StatusCategories(t *testing.T) {
	tests := []struct {
		code int
		want string
	}{
		{406, CatContentFilter},
		{416, "invalid_request"}, {430, "invalid_request"},
		{80411, "invalid_request"}, {80412, "invalid_request"},
		{100400, "invalid_request"}, {100401, "invalid_request"}, {100403, "invalid_request"},
		{112, CatRateLimited}, {113, CatRateLimited}, {114, CatRateLimited},
		{115, CatRateLimited}, {116, CatRateLimited}, {117, CatRateLimited},
		{118, CatRateLimited}, {119, CatRateLimited}, {122, CatRateLimited},
	}
	for _, tt := range tests {
		t.Run(strconv.Itoa(tt.code), func(t *testing.T) {
			got, _ := ClassifyBusiness(tt.code, "", `{}`)
			if got != tt.want {
				t.Fatalf("ClassifyBusiness(%d): got %q, want %q", tt.code, got, tt.want)
			}
		})
	}
}

func TestClassifyBusinessP1_QuotaAndPaymentAreStructured(t *testing.T) {
	if got, _ := ClassifyBusiness(101400, "", `{"upstream_code":"insufficient_quota"}`); got != CatRateLimited {
		t.Fatalf("structured insufficient_quota: got %q, want %q", got, CatRateLimited)
	}
	for _, message := range []string{"insufficient_quota", "daily allowance exhausted"} {
		if got, _ := ClassifyBusiness(101400, message, `{}`); got == CatRateLimited || got == CatDailyLimit {
			t.Fatalf("unstructured message %q must not classify 101400 as quota, got %q", message, got)
		}
	}
	for _, code := range []int{145, 146} {
		if got, _ := ClassifyBusiness(code, "", `{}`); got != CatPaymentConfirmationRequired {
			t.Errorf("code %d: got %q, want %q", code, got, CatPaymentConfirmationRequired)
		}
	}
}

func TestClassifyBusinessP1_PreserveLegacyCodeExceptions(t *testing.T) {
	for code, want := range map[int]string{105: "access_denied", 110: "upstream_error", 10605: CatQueueUnavailable} {
		got, _ := ClassifyBusiness(code, "Daily allowance exhausted", `{}`)
		if got != want {
			t.Errorf("code %d: got %q, want %q", code, got, want)
		}
	}
	if got, _ := ClassifyBusiness(112, "plan required", `{"pricingUrl":"https://example.invalid/upgrade"}`); got != CatModelUnavailable {
		t.Errorf("112 pricingUrl: got %q, want %q", got, CatModelUnavailable)
	}
}
