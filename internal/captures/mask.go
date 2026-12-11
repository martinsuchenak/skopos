package captures

import (
	"regexp"
	"strings"
)

// Masked replaces what Mask takes out.
const Masked = "[masked]"

var (
	// A private key block, whole.
	rePEM = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`)
	// user:password@ in a URL (the user may be empty).
	reURLCred = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]*:)[^/\s@]+@`)
	// Tokens with a known shape.
	reKnown = regexp.MustCompile(`\b(` +
		`gh[pousr]_[A-Za-z0-9]{20,}` + // GitHub
		`|github_pat_[A-Za-z0-9_]{20,}` +
		`|glpat-[A-Za-z0-9_\-]{20,}` + // GitLab
		`|xox[abposr]-[A-Za-z0-9-]{10,}` + // Slack
		`|sk-[A-Za-z0-9_\-]{20,}` + // OpenAI, Anthropic and alike
		`|sk_[A-Za-z0-9]{20,}|skr_[A-Za-z0-9]{20,}` + // skopos keys and run tokens
		`|AKIA[0-9A-Z]{16}|ASIA[0-9A-Z]{16}` + // AWS access key ids
		`|AIza[0-9A-Za-z_\-]{35}` + // Google API keys
		`|eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}` + // JWTs
		`)`)
	// "Bearer <token>" / "Basic <token>".
	reAuthHeader = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9_\-.~+/=]{12,}`)
	// NAME=value, NAME: value, "name": "value" where the name reads as a
	// credential. The value runs to whitespace or a quote.
	reAssign = regexp.MustCompile(`(?i)([A-Za-z0-9_.\-]*(?:password|passwd|secret|token|api[_-]?key|apikey|credential|private[_-]?key|access[_-]?key)[A-Za-z0-9_.\-]*["']?\s*[:=]\s*["']?)([^\s"']{4,})`)
	// A word that reads as a generated token: long, no spaces, mixed case
	// with digits. Hex (commit ids) and plain words are left alone.
	reWord = regexp.MustCompile(`[A-Za-z0-9_\-+/=]{32,}`)
)

// Mask takes credential-like text out of what an operator typed: private
// keys, passwords in URLs, tokens of known shapes, Authorization values,
// values assigned to credential-named keys, and long words that read as
// generated tokens. It errs toward masking: a capture is evidence of how
// someone works, never a place for a secret.
func Mask(s string) string {
	s = rePEM.ReplaceAllString(s, Masked)
	s = reURLCred.ReplaceAllString(s, "${1}"+Masked+"@")
	s = reKnown.ReplaceAllString(s, Masked)
	s = reAuthHeader.ReplaceAllStringFunc(s, func(m string) string {
		scheme, _, _ := strings.Cut(m, " ")
		return scheme + " " + Masked
	})
	s = reAssign.ReplaceAllStringFunc(s, func(m string) string {
		sub := reAssign.FindStringSubmatch(m)
		if sub[2] == Masked || strings.HasPrefix(sub[2], "$") || strings.HasPrefix(sub[2], Masked) {
			return m // already masked, or a reference ($VAR, ${secret:…})
		}
		return sub[1] + Masked
	})
	s = reWord.ReplaceAllStringFunc(s, func(w string) string {
		if opaque(w) {
			return Masked
		}
		return w
	})
	return s
}

// opaque: mixed case with digits, and not a path or an identifier made of
// words (snake_case, kebab-case or CamelCase parts of letters only).
func opaque(w string) bool {
	if strings.Count(w, "/") > 1 {
		return false // a path
	}
	lower := strings.ContainsFunc(w, func(r rune) bool { return r >= 'a' && r <= 'z' })
	upper := strings.ContainsFunc(w, func(r rune) bool { return r >= 'A' && r <= 'Z' })
	digits := strings.Count(w, "") - 1 - len(strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return -1
		}
		return r
	}, w))
	return lower && upper && digits >= 3
}
