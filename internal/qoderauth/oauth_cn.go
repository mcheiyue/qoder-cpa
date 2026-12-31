package qoderauth

// DefaultConfigCN returns the official Qoder CN (qoder.com.cn) Device OAuth
// endpoints. Qoder CN uses its CLI client ID and may fall back to device-token
// chat when /api/v1/me/jobToken refuses the exchange, matching Magpie.
func DefaultConfigCN() OAuthConfig {
	return OAuthConfig{
		BaseURL:             "https://qoder.com.cn",
		APIBaseURL:          "https://openapi.qoder.com.cn",
		DevicePath:          "/device/selectAccounts",
		PollPath:            "/api/v1/deviceToken/poll",
		JobTokenPath:        "/api/v1/me/jobToken",
		JobTokenRefreshPath: "/api/v1/jobToken/refresh",
		DeviceRefreshPath:   "/api/v1/deviceToken/refresh",
		DeviceTokenFallback: true,
		ClientID:            "e883ade2-e6e3-4d6d-adf7-f92ceff5fdcb",
	}
}
