// Package qoderidentity contains the single upstream identity contract used by
// Qoder chat, model catalog, and sash control requests.
package qoderidentity

// Identity describes the desktop wire identity. MachineHostname is deliberately
// empty until a real runtime helper can provide it; callers must not invent it.
type Identity struct {
	ClientType      string
	CosyVersion     string
	Scene           string
	BusinessProduct string
	SessionType     string
	DataPolicy      string
	MachineType     string
	MachineOS       string
	MachineHostname string
	UserAgent       string
	IsReply         bool
	IsRetry         bool
	AliyunUserType  string
}

// Desktop returns the Qoder desktop identity used by all production paths.
func Desktop() Identity {
	return Identity{
		ClientType:      "10",
		CosyVersion:     "1.1.107-hotfix.5",
		Scene:           "app",
		BusinessProduct: "app",
		SessionType:     "app",
		DataPolicy:      "disagree",
		MachineType:     "5",
		MachineOS:       "x86_64_win32",
		MachineHostname: "",
		UserAgent:       "Qoder",
		IsReply:         true,
		IsRetry:         false,
		AliyunUserType:  "",
	}
}
