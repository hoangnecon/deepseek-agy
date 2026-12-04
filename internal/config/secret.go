package config

import (
	"encoding/json"
	"sort"
	"strings"
)

const redactedMask = "[REDACTED]"

// SecretString wraps sensitive credential text so formatting and JSON marshaling
// never expose the raw secret.
type SecretString struct {
	raw string
}

// NewSecretString constructs a SecretString after trimming surrounding whitespace.
func NewSecretString(raw string) SecretString {
	return SecretString{raw: strings.TrimSpace(raw)}
}

// Raw returns the underlying secret value for authenticated outbound calls.
func (s SecretString) Raw() string {
	return s.raw
}

// IsEmpty reports whether no secret value is set.
func (s SecretString) IsEmpty() bool {
	return s.raw == ""
}

// String implements fmt.Stringer without revealing the secret.
func (s SecretString) String() string {
	if s.raw == "" {
		return ""
	}
	return redactedMask
}

// GoString implements fmt.GoStringer without revealing the secret.
func (s SecretString) GoString() string {
	return s.String()
}

// MarshalJSON implements json.Marshaler without revealing the secret.
func (s SecretString) MarshalJSON() ([]byte, error) {
	return json.Marshal(s.String())
}

// RedactSecrets replaces any occurrences of non-empty secrets in text with "[REDACTED]".
func RedactSecrets(text string, secrets ...SecretString) string {
	if text == "" || len(secrets) == 0 {
		return text
	}
	vals := make([]string, 0, len(secrets))
	for _, s := range secrets {
		if !s.IsEmpty() {
			vals = append(vals, s.raw)
		}
	}
	// Replace longest secret first so shorter prefixes cannot partially mask longer tokens.
	sort.Slice(vals, func(i, j int) bool {
		return len(vals[i]) > len(vals[j])
	})
	out := text
	for _, raw := range vals {
		out = strings.ReplaceAll(out, raw, redactedMask)
	}
	return out
}
