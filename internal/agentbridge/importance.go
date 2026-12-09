package agentbridge

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/benoitpetit/mira/internal/security"
)

// CaptureAction is the explicit decision taken for one candidate capture.
type CaptureAction string

const (
	// CaptureActionStoreDurable writes a durable memory without expiry.
	CaptureActionStoreDurable CaptureAction = "store_durable"
	// CaptureActionStoreTransient writes a bounded memory. In classified mode
	// this is a proposal (Proposed=true); in full mode it is an intentional
	// broad capture.
	CaptureActionStoreTransient CaptureAction = "store_transient"
	// CaptureActionSkip writes nothing and stays silent.
	CaptureActionSkip CaptureAction = "skip"
)

// CaptureAssessment is the measurable result of the capture decision. It is
// stored with the memory (when captured) so the decision can be audited and
// evaluated later.
type CaptureAssessment struct {
	Action     CaptureAction
	Class      string // CaptureClassDurable or CaptureClassTransient
	Type       string // decision, preference, constraint, resolved_issue, fact, workflow, transient
	Confidence float64
	Importance float64
	Proposed   bool
	TTLHours   int
	Signals    []string
	Reason     string
}

// CapturePolicy carries the explicit thresholds and TTLs used by the bridge.
type CapturePolicy struct {
	Mode              string
	MinChars          int
	DurableThreshold  float64
	ProposeThreshold  float64
	ProposedTTLHours  int
	TransientTTLHours int
}

// DefaultCapturePolicy returns the conservative defaults used when a manifest
// does not provide explicit values.
func DefaultCapturePolicy() CapturePolicy {
	return CapturePolicy{
		Mode:              agentinstall.CaptureModeClassified,
		MinChars:          20,
		DurableThreshold:  0.70,
		ProposeThreshold:  0.45,
		ProposedTTLHours:  24,
		TransientTTLHours: 168,
	}
}

var (
	captureDecisionRE      = regexp.MustCompile(`(?i)(?:\bdecid(?:e|ed|es|ing)\b|\bdecis(?:ion|e|ed|es|ing)\b|we agreed|we chose|i chose|we will (?:use|keep|adopt|move|migrate)|we(?:'re| are) (?:using|keeping|moving|migrating)|on (?:a|d'|d’) (?:décidé|choisi|convenu)|on (?:va|vais) (?:utiliser|migrer|garder|conserver|adopter|passer)|nous (?:avons décidé|allons utiliser|gardons|conservons)|j'ai (?:décidé|choisi)|la décision|validé par|on migre|on utilise|on passe à|on garde|on supprime|on adopte)`)
	capturePreferenceRE    = regexp.MustCompile(`(?i)(?:\bprefers?\b|\bpreferences?\b|\bpreferred\b|préfère|préfèrent|préférence|plutôt que|de préférence|je préfère|nous préférons|on préfère)`)
	captureConstraintRE    = regexp.MustCompile(`(?i)(?:\bmust not\b|\bmust\b|\bshould not\b|\bnever\b|\bavoid\b|\brequires?\b|\brequired\b|il faut|doit|doit rester|ne pas|obligatoire|contrainte|la règle|uniquement|est obligatoire)`)
	captureFixRE           = regexp.MustCompile(`(?i)(?:\bfixed\b|\bfixes\b|\bfixing\b|\bresolved\b|\bresolves\b|\bcorrigé\b|\bcorrige\b|\bpatché\b|\bmigration (?:terminée|validée|ok)\b|\bimplemented\b|\bimplements\b|\bremplacé\b|\bremplace\b)`)
	captureFactRE          = regexp.MustCompile(`(?i)(?:\bthe (?:system|project|service|api|database|repo|codebase) (?:uses|requires|keeps|is configured to)\b|\bconfigured to\b|le (?:système|projet|service|api|base de données|dépôt) (?:utilise|requiert|est configuré)|configuré pour)`)
	captureWorkflowRE      = regexp.MustCompile(`(?i)(?:\bhow to\b|\bworkflow\b|\bprocédure\b|\bétapes?\b|\bcommande\b|\bscript\b|\bconfigurer\b|\bsetup\b|\bguide\b)`)
	captureHypothesisRE    = regexp.MustCompile(`(?i)(?:\bif\b|\bmaybe\b|\bperhaps\b|\bpossibly\b|\bcould\b|\bmight\b|\bwhat if\b|\bhypothèse\b|\bi think\b|\bi reckon\b|\bprobably\b|\blikely\b|peut-être|s'il|si on|à considérer|à voir|possible)`)
	captureQuestionStartRE = regexp.MustCompile(`(?i)^\s*(?:what|why|how|when|where|who|which|should|can|could|would|do|does|is|are|peux[\s-]*tu|peux[\s-]*vous|qu'?est[-\s]*(?:ce|comment|pourquoi|quand|où|qui|que)|comment|pourquoi|quand|où|qui|que)`)
	captureRequestRE       = regexp.MustCompile(`(?i)(?:\bplease\b|\bcan you\b|\bcould you\b|\bwould you\b|\bgive me\b|\bsummarize\b|\bexplain\b|\bshow me\b|\bhelp me\b|\bhow do i\b|\bwhat do you think\b)`)
	captureNoiseRE         = regexp.MustCompile(`(?i)(\bc'est (?:un |une )?(?:test|fake|lorem ipsum|juste pour tester|for (?:a )?testing)\b|ignore (?:this|previous|ceci|ce message)\b|do not store\b)`)
	captureNegationRE      = regexp.MustCompile(`(?i)\b(?:not|never|don'?t|ne\s+pas|jamais|sans)\b`)
	captureSpecificityRE   = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)?|[/_.][A-Za-z0-9_.-]+|https?://`)
)

// AssessCapture applies the explicit, multi-signal capture policy. It returns
// the content to store (redacted/trimmed) and the assessment. An empty content
// means "do not store".
func AssessCapture(raw, role string, policy CapturePolicy) (CaptureAssessment, string) {
	assessment := CaptureAssessment{Action: CaptureActionSkip, Class: CaptureClassTransient, Reason: "empty content"}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return assessment, ""
	}
	content, redacted := security.RedactSecrets(trimmed)
	content = strings.TrimSpace(content)
	if content == "" {
		assessment.Reason = "empty after redaction"
		return assessment, ""
	}
	if !agentinstall.IsSubstantivePrompt(content, policy.MinChars) {
		assessment.Reason = "not substantive (too short, slash command or shell command)"
		return assessment, ""
	}
	lower := strings.ToLower(content)
	if isAckOrNoise(lower, content) {
		assessment.Reason = "transient chatter"
		return assessment, ""
	}

	hasDecision := captureDecisionRE.MatchString(content)
	hasPreference := capturePreferenceRE.MatchString(content)
	hasConstraint := captureConstraintRE.MatchString(content)
	hasFix := captureFixRE.MatchString(content)
	hasFact := captureFactRE.MatchString(content)
	hasWorkflow := captureWorkflowRE.MatchString(content)
	hasHypothesis := captureHypothesisRE.MatchString(lower)
	hasQuestion := strings.HasSuffix(trimmed, "?") || captureQuestionStartRE.MatchString(trimmed)
	hasRequest := captureRequestRE.MatchString(content)
	hasNegation := captureNegationRE.MatchString(content)

	typeName := ""
	confidence := 0.0
	switch {
	case hasDecision:
		typeName = "decision"
		confidence = 0.78
	case hasPreference:
		typeName = "preference"
		confidence = 0.82
	case hasConstraint:
		typeName = "constraint"
		confidence = 0.78
	case hasFix:
		typeName = "resolved_issue"
		confidence = 0.72
	case hasFact:
		typeName = "fact"
		confidence = 0.72
	case hasWorkflow:
		typeName = "workflow"
		confidence = 0.55
	default:
		typeName = "transient"
		switch {
		case hasHypothesis:
			confidence = 0.55
		case hasQuestion || hasRequest:
			confidence = 0.15
		default:
			confidence = 0.30
		}
	}

	durableType := typeName == "decision" || typeName == "preference" || typeName == "constraint" || typeName == "resolved_issue" || typeName == "fact"

	signals := make([]string, 0, 8)
	for name, active := range map[string]bool{
		"decision": hasDecision, "preference": hasPreference, "constraint": hasConstraint,
		"resolved_issue": hasFix, "fact": hasFact, "workflow": hasWorkflow,
		"hypothesis": hasHypothesis, "question": hasQuestion, "request": hasRequest,
		"negation": hasNegation,
	} {
		if active {
			signals = append(signals, name)
		}
	}
	if role == RoleUser {
		signals = append(signals, "user")
	} else if role == RoleAssistant {
		signals = append(signals, "assistant")
	}

	if hasHypothesis {
		if durableType {
			confidence -= 0.20
		} else if confidence >= 0.45 {
			confidence -= 0.05
		} else {
			confidence -= 0.35
		}
	}
	if hasQuestion || hasRequest {
		if durableType {
			confidence -= 0.05
		} else if confidence <= 0.20 {
			confidence -= 0.20
		}
	}
	if role == RoleAssistant {
		if typeName == "resolved_issue" {
			confidence += 0.05
		} else if durableType {
			confidence -= 0.10
		}
	} else if role == RoleUser && durableType {
		confidence += 0.03
	}
	confidence += captureSpecificity(content)
	if hasNegation && (typeName == "constraint" || typeName == "preference") {
		// Negation strengthens an explicit constraint/preference; it is also
		// recorded in the signals for auditability.
		confidence += 0.03
	}
	if redacted {
		signals = append(signals, "redacted")
	}
	confidence = clamp01(confidence)

	// A redacted prompt is only stored when enough durable evidence survives
	// redaction. Otherwise it stays silent: we do not persist sensitive or
	// ambiguous content just because it contained a credential-shaped value.
	if redacted && !(confidence >= policy.DurableThreshold && durableType) {
		assessment.Reason = "sensitive/redacted"
		return assessment, ""
	}

	action := CaptureActionSkip
	class := CaptureClassTransient
	proposed := false
	ttl := 0

	if policy.Mode == agentinstall.CaptureModeFull {
		// Full mode is an explicit broad-capture choice: every substantive
		// non-sensitive item is retained, with an expiry for transient items.
		if confidence >= policy.DurableThreshold && durableType {
			action = CaptureActionStoreDurable
			class = CaptureClassDurable
		} else {
			action = CaptureActionStoreTransient
			class = CaptureClassTransient
			ttl = policy.TransientTTLHours
		}
	} else if confidence >= policy.DurableThreshold && durableType {
		action = CaptureActionStoreDurable
		class = CaptureClassDurable
	} else if confidence >= policy.ProposeThreshold && !(hasQuestion && !durableType) && !(hasRequest && !durableType) {
		action = CaptureActionStoreTransient
		class = CaptureClassTransient
		proposed = true
		ttl = policy.ProposedTTLHours
	} else if (hasQuestion || hasRequest) && !durableType {
		assessment.Reason = "direct request/question is not a memory candidate"
		return assessment, ""
	} else {
		assessment.Reason = "not strong enough to store"
		return assessment, ""
	}

	if policy.Mode == agentinstall.CaptureModeFull && action == CaptureActionStoreTransient && confidence < 0.15 {
		// Full mode deliberately retains substantive direct requests; keep the
		// recorded confidence meaningful instead of reporting zero.
		confidence = 0.15
	}
	if action != CaptureActionSkip {
		if reason := captureReason(action, typeName, proposed, hasHypothesis, hasQuestion, hasRequest); reason != "" {
			assessment.Reason = reason
		}
	}
	assessment.Action = action
	assessment.Class = class
	assessment.Type = typeName
	assessment.Confidence = confidence
	assessment.Importance = confidence
	assessment.Proposed = proposed
	assessment.TTLHours = ttl
	assessment.Signals = signals
	return assessment, content
}

func isAckOrNoise(lower, content string) bool {
	trimmed := strings.TrimSpace(lower)
	switch trimmed {
	case "ok", "ok.", "merci", "merci.", "super", "parfait", "bien", "oui", "non", "yes", "no", "thanks", "thx", "good", "perfect", "awesome":
		return true
	}
	return captureNoiseRE.MatchString(content)
}

func captureSpecificity(content string) float64 {
	score := 0.0
	if utf8.RuneCountInString(content) >= 80 {
		score += 0.03
	}
	if captureSpecificityRE.MatchString(content) {
		score += 0.02
	}
	return score
}

func captureReason(action CaptureAction, typeName string, proposed, hasHypothesis, hasQuestion, hasRequest bool) string {
	if action == CaptureActionStoreDurable {
		return "strong " + typeName + " signal"
	}
	if proposed {
		if hasHypothesis {
			return "ambiguous/hypothetical, stored as short-lived proposal"
		}
		if hasQuestion || hasRequest {
			return "ambiguous request/question, stored as short-lived proposal"
		}
		return "ambiguous, stored as short-lived proposal"
	}
	return "transient substantive capture"
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
