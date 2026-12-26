package bridge

import "regexp"

// Mask common credential forms before clipping text for secondary generation.
// The original conversation and the evidence sent for review stay intact.
var systemCredential = regexp.MustCompile(
	`(?i)-----BEGIN [ A-Z]*PRIVATE KEY-----(?s:.*?)(?:-----END [ A-Z]*PRIVATE KEY-----|\z)` +
		`|[a-z][a-z0-9+.-]*://[^\s/@]+:[^\s/@]+@[^\s]+` +
		`|\b(?:sk-|apikey_|gh[pousr]_|github_pat_|xox[baprs]-)[a-z0-9_-]{12,}` +
		`|\b(?:bearer|authorization:\s*basic)\s+[a-z0-9+._~/-]{8,}=*` +
		`|["']?(?:\b(?:[a-z0-9]+_)*(?:api[_ -]?key|password|passwd|access_token|refresh_token|token|client_secret|secret)|密码|密钥|验证码)["']?\s*[:=：]\s*(?:bearer\s+)?(?:"[^"\n]*"|'[^'\n]*'|[^\s,;，；]+)`)

func maskSystemText(text string) string {
	return systemCredential.ReplaceAllString(text, "[redacted]")
}
