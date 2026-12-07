package security

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
)

var secretRedactors = []struct {
	re *regexp.Regexp
	to string
}{
	{regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`), "[REDACTED_PRIVATE_KEY]"},
	{regexp.MustCompile(`(?im)^\s*cookie\s*:\s*[^\r\n]+`), "Cookie: [REDACTED_COOKIE]"},
	{regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`), "Bearer [REDACTED_BEARER_TOKEN]"},
	{regexp.MustCompile(`(?i)(\b(?:api[_-]?key|secret[_-]?key)["']?\s*[:=]\s*)"(?:\\.|[^"\\])*"`), `${1}"[REDACTED_API_KEY]"`},
	{regexp.MustCompile(`(?i)(\b(?:password|passwd|pwd)["']?\s*[:=]\s*)"(?:\\.|[^"\\])*"`), `${1}"[REDACTED_PASSWORD]"`},
	{regexp.MustCompile(`(?i)(\b(?:api[_-]?key|secret[_-]?key)["']?\s*[:=]\s*)'(?:\\.|[^'\\])*'`), `${1}'[REDACTED_API_KEY]'`},
	{regexp.MustCompile(`(?i)(\b(?:password|passwd|pwd)["']?\s*[:=]\s*)'(?:\\.|[^'\\])*'`), `${1}'[REDACTED_PASSWORD]'`},
	{regexp.MustCompile(`(?i)(?:api[_-]?key|secret[_-]?key)\s*[:=]\s*[^\s,;]+`), "api_key=[REDACTED_API_KEY]"},
	{regexp.MustCompile(`(?i)(?:password|passwd|pwd)\s*[:=]\s*[^\s,;]+`), "password=[REDACTED_PASSWORD]"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`), "[REDACTED_API_KEY]"},
}

// RedactSecrets removes common credential-shaped values before content is
// stored or emitted as agent context. It intentionally favors false positives
// over leaking a credential into a durable memory store.
func RedactSecrets(input string) (string, bool) {
	output := input
	for _, redactor := range secretRedactors {
		output = redactor.re.ReplaceAllString(output, redactor.to)
	}
	return output, output != input
}

// RedactMetrics returns an independent JSON-compatible copy of auxiliary data.
func RedactMetrics(metrics map[string]any) (map[string]any, error) {
	if metrics == nil {
		return nil, nil
	}
	b, err := json.Marshal(metrics)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(b))
	decoder.UseNumber()
	var cloned map[string]any
	if err := decoder.Decode(&cloned); err != nil {
		return nil, err
	}
	return redactValue(cloned).(map[string]any), nil
}

func redactValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			normalized := strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.ToLower(key))
			switch normalized {
			case "password", "passwd", "pwd", "apikey", "secretkey", "secret", "token", "accesstoken", "refreshtoken", "authorization", "cookie", "privatekey":
				v[key] = "[REDACTED]"
			default:
				v[key] = redactValue(item)
			}
		}
		return v
	case []any:
		for i, item := range v {
			v[i] = redactValue(item)
		}
		return v
	case string:
		clean, _ := RedactSecrets(v)
		return clean
	default:
		return value
	}
}
