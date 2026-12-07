package middleware

import "regexp"

// redacted replaces a secret found in a logged error.
const redacted = "[REDACTED]"

// secretPatterns are the credential shapes that may end up inside an error
// string from a lower layer. The logging and recovery middleware log error
// causes in full; this is the safety net that keeps a stray credential out of
// the logs. Code that knowingly handles a secret should still keep it out of
// its errors (url.URL.Redacted, sentinel errors), and identity-provider errors
// that may carry raw diagnostics are withheld altogether with
// apierrors.NewInternalSensitive.
var secretPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	// Authorization header values: "Bearer <token>", "Basic <base64>".
	{regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]+`), "${1} " + redacted},
	// JSON Web Tokens, which includes Kubernetes service-account tokens.
	{regexp.MustCompile(`eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*`), redacted},
	// User info in URLs: https://user:password@host, https://token@host.
	{regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/\s@"]+@`), "${1}" + redacted + "@"},
	// Secret-looking query parameters and key=value pairs.
	{regexp.MustCompile(`(?i)\b((?:access_|refresh_|id_|api_?)?token|password|passwd|secret|client_secret|api_?key)=[^&\s"]+`), "${1}=" + redacted},
	// PEM private keys.
	{regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$)`), redacted},
}

// redactSecrets returns s with every credential matched by secretPatterns
// replaced by [REDACTED].
func redactSecrets(s string) string {
	for _, p := range secretPatterns {
		s = p.re.ReplaceAllString(s, p.repl)
	}
	return s
}
