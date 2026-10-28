package agentinstall

import (
	"github.com/benoitpetit/mira/internal/security"
	"strings"
)

// RedactSecrets preserves the agent installation API.
func RedactSecrets(input string) (string, bool) { return security.RedactSecrets(input) }

// PrepareCaptureContent applies the single capture policy shared by all agent
// entry points: trim transport whitespace, redact credentials, then discard
// content below the configured usefulness threshold.
func PrepareCaptureContent(input string, minChars int) (string, bool) {
	content, _ := RedactSecrets(strings.TrimSpace(input))
	return content, IsSubstantivePrompt(content, minChars)
}
