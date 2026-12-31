package qoderidentity

import "testing"

func TestDesktopIdentityContract(t *testing.T) {
	identity := Desktop()
	checks := map[string]string{
		"client type":      identity.ClientType,
		"cosy version":     identity.CosyVersion,
		"scene":            identity.Scene,
		"business product": identity.BusinessProduct,
		"session type":     identity.SessionType,
		"data policy":      identity.DataPolicy,
		"machine type":     identity.MachineType,
		"machine os":       identity.MachineOS,
		"user agent":       identity.UserAgent,
	}
	want := map[string]string{
		"client type":      "10",
		"cosy version":     "1.1.107-hotfix.5",
		"scene":            "app",
		"business product": "app",
		"session type":     "app",
		"data policy":      "disagree",
		"machine type":     "5",
		"machine os":       "x86_64_win32",
		"user agent":       "Qoder",
	}
	for name, got := range checks {
		if got != want[name] {
			t.Errorf("%s = %q, want %q", name, got, want[name])
		}
	}
	if identity.MachineHostname != "" {
		t.Fatalf("machine hostname = %q, want empty until runtime helper identity is available", identity.MachineHostname)
	}
	if !identity.IsReply || identity.IsRetry || identity.AliyunUserType != "" {
		t.Fatalf("desktop body fields = %#v, want true/false/empty", identity)
	}
}
