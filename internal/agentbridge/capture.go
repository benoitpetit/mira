package agentbridge

import (
	"regexp"
	"strings"
	"time"
)

const (
	CaptureModeClassified    = "classified"
	CaptureModeFull          = "full"
	CaptureClassDurable      = "durable"
	CaptureClassTransient    = "transient"
	DefaultTransientTTLHours = 168
)

var durableCaptureEvidence = regexp.MustCompile(`(?i)(\bdecision\b|\bdecided\b|\bwe agreed\b|\bi chose\b|\bwe chose\b|\bwe will (use|keep|adopt)\b|\bthe (system|project|service|api) (uses|requires|keeps)\b|\bconfigured to\b|\bpreference\b|\bprefers\b|\bremember that\b|\bj['’]ai décidé\b|\bnous avons décidé\b|\bon a décidé\b|\bavons choisi\b|\bon a choisi\b|\bavons convenu\b|\bla décision\b|\bla règle est\b|\bpréférence\b|\bpréfère\b|\bdoit rester\b|\bnous gardons\b|\bnous conservons\b)`)

var frenchDurableEvidence = []string{
	"j'ai décidé", "j’ai décidé", "nous avons décidé", "on a décidé", "avons choisi", "on a choisi",
	"avons convenu", "la décision", "décision prise", "la règle est", "préférence", "préfère",
	"doit rester", "nous gardons", "nous conservons",
}

// ClassifyCaptureContent distinguishes durable evidence from transient control
// text. Unclassified input is transient by default; callers can explicitly use
// full mode to retain it with an expiry.
func ClassifyCaptureContent(content string) string {
	content = strings.TrimSpace(content)
	lower := strings.ToLower(content)
	if durableCaptureEvidence.MatchString(content) || containsAny(lower, frenchDurableEvidence) {
		return CaptureClassDurable
	}
	return CaptureClassTransient
}

func containsAny(content string, phrases []string) bool {
	for _, phrase := range phrases {
		if strings.Contains(content, phrase) {
			return true
		}
	}
	return false
}

func ShouldCapture(mode, class string) bool {
	if mode == CaptureModeFull {
		return true
	}
	return class == CaptureClassDurable
}

func TransientCaptureExpiry(class, mode string, ttlHours int, now time.Time) *time.Time {
	if class != CaptureClassTransient || mode != CaptureModeFull {
		return nil
	}
	if ttlHours <= 0 {
		ttlHours = DefaultTransientTTLHours
	}
	expiresAt := now.Add(time.Duration(ttlHours) * time.Hour)
	return &expiresAt
}
