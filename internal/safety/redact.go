package safety

import (
	"regexp"
	"strings"
)

const redactMark = "[redacted]"

const maxRedactScan = 64 * 1024

var (
	reAuthBearer = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=\-]{6,}`)
	reAuthCustom = regexp.MustCompile(`(?i)(authorization"?\s*[:=]\s*"?(?:Token|ApiKey|API-Key|OAuth|Digest|AWS4-HMAC-SHA256)\s+)[^\s"',;&}]{6,}`)
	reQueryKey   = regexp.MustCompile(`(?i)([?&](?:key|api_key|apikey|access_token|token|sig|x-amz-signature|x-goog-signature)=)[^&\s"'<>]+`)
	reKnownSk    = regexp.MustCompile(`\b(?:sk-or-v1-|sk-proj-|sk-ant-|sk-|ts_|AIza)[A-Za-z0-9_\-]{12,}`)
	reURLCreds   = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s"'<>]+@[^\s"'<>]+`)
)

// Redact ports freefall/redact.py: scrubs configured secret values, Authorization headers,
// signed URL query keys, and proxy user:pass@ credentials before errors reach UI or logs.
func Redact(text string, knownSecrets ...string) string {
	if text == "" {
		return ""
	}
	if len(text) > maxRedactScan {
		text = text[:maxRedactScan]
	}

	for _, sec := range knownSecrets {
		s := strings.TrimSpace(sec)
		if len(s) >= 8 {
			text = strings.ReplaceAll(text, s, redactMark)
		}
	}

	text = reURLCreds.ReplaceAllStringFunc(text, func(tok string) string {
		schemeEnd := strings.Index(tok, "://")
		at := strings.LastIndex(tok, "@")
		if schemeEnd < 0 || at <= schemeEnd+3 {
			return tok
		}
		return tok[:schemeEnd+3] + redactMark + tok[at:]
	})
	text = reAuthBearer.ReplaceAllString(text, "$1 "+redactMark)
	text = reAuthCustom.ReplaceAllString(text, "$1"+redactMark)
	text = reQueryKey.ReplaceAllString(text, "$1"+redactMark)
	text = reKnownSk.ReplaceAllString(text, redactMark)
	return text
}
