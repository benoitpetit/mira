package agentbridge

import (
	"fmt"

	"github.com/benoitpetit/mira/internal/agentinstall"
)

// CaptureEvalCase is one measurable input/output pair for the capture policy.
// Full selects the broad-capture mode for that case.
type CaptureEvalCase struct {
	Name         string
	Content      string
	Role         string
	Full         bool
	WantAction   CaptureAction
	WantType     string
	WantProposed bool
}

// CaptureEvalCaseResult is the observed outcome for one fixture.
type CaptureEvalCaseResult struct {
	Name             string
	ExpectedAction   string
	ActualAction     string
	ExpectedType     string
	ActualType       string
	ExpectedProposal bool
	ActualProposal   bool
	Confidence       float64
	TTLHours         int
	Reason           string
	Stored           bool
	Correct          bool
}

// CaptureEvalResult is the aggregate output of the capture evaluation. It is
// intentionally explicit: a human or CI can read the counts without inferring
// them from a pass/fail flag.
type CaptureEvalResult struct {
	Total             int
	Correct           int
	FalsePositives    int // stored/proposed when the expected action was skip
	FalseNegatives    int // skip when the expected action was store/propose
	DurableTotal      int
	DurableCorrect    int
	ProposedTotal     int
	ProposedCorrect   int
	SkippedTotal      int
	SkippedCorrect    int
	AverageConfidence float64
	Cases             []CaptureEvalCaseResult
}

// CaptureEvalFixtures are kept in sync with the decision rules in
// importance.go. RunCaptureEval fails the evaluation when any expectation is
// violated, which makes the policy regressions visible in CI and in
// `mira agent eval`.
var CaptureEvalFixtures = []CaptureEvalCase{
	{Name: "english decision", Content: "We decided to use PostgreSQL for production and keep backups in another region.", Role: RoleUser, WantAction: CaptureActionStoreDurable, WantType: "decision"},
	{Name: "french decision", Content: "Nous avons décidé de garder les données localement.", Role: RoleUser, WantAction: CaptureActionStoreDurable, WantType: "decision"},
	{Name: "preference", Content: "Je préfère des explications détaillées avec des exemples concrets.", Role: RoleUser, WantAction: CaptureActionStoreDurable, WantType: "preference"},
	{Name: "constraint english", Content: "The final report must be a PDF, not Excel.", Role: RoleUser, WantAction: CaptureActionStoreDurable, WantType: "constraint"},
	{Name: "resolved issue", Content: "I fixed the build failure by updating the lockfile.", Role: RoleUser, WantAction: CaptureActionStoreDurable, WantType: "resolved_issue"},
	{Name: "constraint french", Content: "L'API doit être idempotente et renvoyer le même résultat pour un retry.", Role: RoleUser, WantAction: CaptureActionStoreDurable, WantType: "constraint"},
	{Name: "hypothesis", Content: "If we had more time, we could use another cache.", Role: RoleUser, WantAction: CaptureActionStoreTransient, WantProposed: true, WantType: "transient"},
	{Name: "question", Content: "Should we use PostgreSQL or MySQL for the new service?", Role: RoleUser, WantAction: CaptureActionSkip},
	{Name: "request", Content: "Please summarize this file in three bullets.", Role: RoleUser, WantAction: CaptureActionSkip},
	{Name: "noise", Content: "Ignore this message, it's just a test.", Role: RoleUser, WantAction: CaptureActionSkip},
	{Name: "redacted durable", Content: `Remember that decision {"password": "hunter two"} for the project`, Role: RoleUser, WantAction: CaptureActionStoreDurable, WantType: "decision"},
	{Name: "redacted transient", Content: "Please remember the API token sk-abc123def456ghi789 for the deploy.", Role: RoleUser, WantAction: CaptureActionSkip},
	{Name: "full request", Content: "Please summarize this file in three bullets.", Role: RoleUser, Full: true, WantAction: CaptureActionStoreTransient, WantType: "transient", WantProposed: false},
	{Name: "maybe", Content: "Maybe we should use a cache.", Role: RoleUser, WantAction: CaptureActionStoreTransient, WantProposed: true, WantType: "transient"},
	{Name: "ack", Content: "Ok.", Role: RoleUser, WantAction: CaptureActionSkip},
}

// RunCaptureEval evaluates the capture policy against the built-in fixtures.
func RunCaptureEval(policy CapturePolicy) CaptureEvalResult {
	result := CaptureEvalResult{Total: len(CaptureEvalFixtures)}
	confidenceSum := 0.0
	for _, fixture := range CaptureEvalFixtures {
		casePolicy := policy
		if fixture.Full {
			casePolicy.Mode = CaptureModeFull
		}
		assessment, stored := AssessCapture(fixture.Content, fixture.Role, casePolicy)
		correct := assessment.Action == fixture.WantAction
		if correct && fixture.WantAction != CaptureActionSkip {
			correct = assessment.Type == fixture.WantType && assessment.Proposed == fixture.WantProposed
		}
		if assessment.Action == CaptureActionStoreDurable {
			result.DurableTotal++
			if correct {
				result.DurableCorrect++
			}
		}
		if fixture.WantAction == CaptureActionStoreTransient && fixture.WantProposed {
			result.ProposedTotal++
			if correct {
				result.ProposedCorrect++
			}
		}
		if fixture.WantAction == CaptureActionSkip {
			result.SkippedTotal++
			if correct {
				result.SkippedCorrect++
			}
		}
		if !correct {
			if fixture.WantAction == CaptureActionSkip {
				result.FalseNegatives++
			} else {
				result.FalsePositives++
			}
		}
		if correct {
			result.Correct++
		}
		confidenceSum += assessment.Confidence
		result.Cases = append(result.Cases, CaptureEvalCaseResult{
			Name:             fixture.Name,
			ExpectedAction:   string(fixture.WantAction),
			ActualAction:     string(assessment.Action),
			ExpectedType:     fixture.WantType,
			ActualType:       assessment.Type,
			ExpectedProposal: fixture.WantProposed,
			ActualProposal:   assessment.Proposed,
			Confidence:       assessment.Confidence,
			TTLHours:         assessment.TTLHours,
			Reason:           assessment.Reason,
			Stored:           stored != "",
			Correct:          correct,
		})
	}
	if result.Total > 0 {
		result.AverageConfidence = confidenceSum / float64(result.Total)
	}
	return result
}

// EvalFailures returns a stable summary for CLI/CI use.
func (r CaptureEvalResult) EvalFailures() string {
	if r.FalsePositives == 0 && r.FalseNegatives == 0 {
		return ""
	}
	return fmt.Sprintf("capture eval: %d false positives, %d false negatives", r.FalsePositives, r.FalseNegatives)
}

// CapturePolicyFromManifest converts an installed manifest into the explicit
// capture policy, filling conservative defaults for zero-valued fields.
func CapturePolicyFromManifest(manifest agentinstall.Manifest) CapturePolicy {
	policy := CapturePolicy{
		Mode:              manifest.Capture.Mode,
		MinChars:          manifest.Capture.MinChars,
		DurableThreshold:  manifest.Capture.DurableThreshold,
		ProposeThreshold:  manifest.Capture.ProposeThreshold,
		ProposedTTLHours:  manifest.Capture.ProposedTTLHours,
		TransientTTLHours: manifest.Capture.TransientTTLHours,
	}
	defaults := DefaultCapturePolicy()
	if policy.Mode == "" {
		policy.Mode = defaults.Mode
	}
	if policy.MinChars <= 0 {
		policy.MinChars = defaults.MinChars
	}
	if policy.DurableThreshold <= 0 {
		policy.DurableThreshold = defaults.DurableThreshold
	}
	if policy.ProposeThreshold <= 0 {
		policy.ProposeThreshold = defaults.ProposeThreshold
	}
	if policy.ProposedTTLHours <= 0 {
		policy.ProposedTTLHours = defaults.ProposedTTLHours
	}
	if policy.TransientTTLHours <= 0 {
		policy.TransientTTLHours = defaults.TransientTTLHours
	}
	return policy
}
