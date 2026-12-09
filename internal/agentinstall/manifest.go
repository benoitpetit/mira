package agentinstall

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	ScopeProject = "project"
	ScopeUser    = "user"

	defaultRecallBudget      = 800
	defaultMinChars          = 20
	defaultTransientTTLHours = 168
	defaultDurableThreshold  = 0.70
	defaultProposeThreshold  = 0.45
	defaultProposedTTLHours  = 24
	defaultRecallMinChars    = 24
	// The floor is a Confidence threshold, not a relevance score. Observed
	// project recall tops out around 0.20 and often below 0.10, so the old
	// 0.20 default filtered every result on healthy stores. 0.05 keeps a
	// low-noise floor without reintroducing the empty-recall regression.
	defaultRecallMinScore   = 0.05
	defaultSoulObserveChars = 240
	defaultSoulIntervalMin  = 60
	CaptureModeClassified   = "classified"
	CaptureModeFull         = "full"
)

var wingPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)

// Manifest is the local contract between an installed client adapter and the
// MIRA event bridge. It is deliberately separate from config.yaml so an
// adapter can be removed without changing the memory database configuration.
type Manifest struct {
	Client string `yaml:"-"`
	Scope  string `yaml:"-"`
	Wing   string `yaml:"-"`
	Policy Policy `yaml:"-"`

	ClientConfigPath string          `yaml:"-"`
	HookConfigPath   string          `yaml:"-"`
	RecallMode       IntegrationMode `yaml:"-"`
	CaptureMode      IntegrationMode `yaml:"-"`

	Capture CaptureConfig `yaml:"capture"`
	Recall  RecallConfig  `yaml:"recall"`
	Soul    SoulConfig    `yaml:"soul"`
}

type CaptureConfig struct {
	UserPrompts         bool    `yaml:"user_prompts"`
	AssistantResponses  bool    `yaml:"assistant_responses"`
	MinChars            int     `yaml:"min_chars"`
	RedactSecrets       bool    `yaml:"redact_secrets"`
	DeduplicateSessions bool    `yaml:"deduplicate_sessions"`
	Mode                string  `yaml:"mode"`
	TransientTTLHours   int     `yaml:"transient_ttl_hours"`
	DurableThreshold    float64 `yaml:"durable_threshold"`
	ProposeThreshold    float64 `yaml:"propose_threshold"`
	ProposedTTLHours    int     `yaml:"proposed_ttl_hours"`
}

type RecallConfig struct {
	Enabled      bool    `yaml:"enabled"`
	BeforeTask   bool    `yaml:"before_task"`
	SessionStart bool    `yaml:"session_start"`
	BudgetTokens int     `yaml:"budget_tokens"`
	MinChars     int     `yaml:"min_chars"`
	MinScore     float64 `yaml:"min_score"`
}

type SoulConfig struct {
	Enabled                bool `yaml:"enabled"`
	ObserveAssistant       bool `yaml:"observe_assistant"`
	AutoApplyTraits        bool `yaml:"auto_apply_traits"`
	BudgetTokens           int  `yaml:"budget_tokens"`
	ObserveMinChars        int  `yaml:"observe_min_chars"`
	ObserveIntervalMinutes int  `yaml:"observe_interval_minutes"`
}

type manifestFile struct {
	Agent   manifestAgent `yaml:"agent"`
	Capture CaptureConfig `yaml:"capture"`
	Recall  RecallConfig  `yaml:"recall"`
	Soul    SoulConfig    `yaml:"soul"`
}

type manifestAgent struct {
	Client           string          `yaml:"client"`
	Scope            string          `yaml:"scope"`
	Wing             string          `yaml:"wing"`
	Policy           Policy          `yaml:"policy"`
	ClientConfigPath string          `yaml:"client_config_path,omitempty"`
	HookConfigPath   string          `yaml:"hook_config_path,omitempty"`
	RecallMode       IntegrationMode `yaml:"recall_mode"`
	CaptureMode      IntegrationMode `yaml:"capture_mode"`
}

type rawManifestFile struct {
	Agent struct {
		Client           string `yaml:"client"`
		Scope            string `yaml:"scope"`
		Wing             string `yaml:"wing"`
		Policy           string `yaml:"policy"`
		ClientConfigPath string `yaml:"client_config_path"`
		HookConfigPath   string `yaml:"hook_config_path"`
		RecallMode       string `yaml:"recall_mode"`
		CaptureMode      string `yaml:"capture_mode"`
	} `yaml:"agent"`
	Capture struct {
		UserPrompts         *bool    `yaml:"user_prompts"`
		AssistantResponses  *bool    `yaml:"assistant_responses"`
		MinChars            *int     `yaml:"min_chars"`
		RedactSecrets       *bool    `yaml:"redact_secrets"`
		DeduplicateSessions *bool    `yaml:"deduplicate_sessions"`
		Mode                string   `yaml:"mode"`
		TransientTTLHours   *int     `yaml:"transient_ttl_hours"`
		DurableThreshold    *float64 `yaml:"durable_threshold"`
		ProposeThreshold    *float64 `yaml:"propose_threshold"`
		ProposedTTLHours    *int     `yaml:"proposed_ttl_hours"`
	} `yaml:"capture"`
	Recall struct {
		Enabled      *bool    `yaml:"enabled"`
		BeforeTask   *bool    `yaml:"before_task"`
		SessionStart *bool    `yaml:"session_start"`
		BudgetTokens *int     `yaml:"budget_tokens"`
		MinChars     *int     `yaml:"min_chars"`
		MinScore     *float64 `yaml:"min_score"`
	} `yaml:"recall"`
	Soul struct {
		Enabled                *bool `yaml:"enabled"`
		ObserveAssistant       *bool `yaml:"observe_assistant"`
		AutoApplyTraits        *bool `yaml:"auto_apply_traits"`
		BudgetTokens           *int  `yaml:"budget_tokens"`
		ObserveMinChars        *int  `yaml:"observe_min_chars"`
		ObserveIntervalMinutes *int  `yaml:"observe_interval_minutes"`
	} `yaml:"soul"`
}

func DefaultManifest(client, projectRoot string) Manifest {
	wing := "project"
	if resolved, err := ResolveProjectWing(projectRoot); err == nil {
		wing = resolved
	}
	return Manifest{
		Client: client,
		Scope:  ScopeProject,
		Wing:   wing,
		Policy: PolicyStandard,
		Capture: CaptureConfig{
			UserPrompts:         true,
			AssistantResponses:  false,
			MinChars:            defaultMinChars,
			RedactSecrets:       true,
			DeduplicateSessions: true,
			Mode:                CaptureModeClassified,
			TransientTTLHours:   defaultTransientTTLHours,
			DurableThreshold:    defaultDurableThreshold,
			ProposeThreshold:    defaultProposeThreshold,
			ProposedTTLHours:    defaultProposedTTLHours,
		},
		Recall: RecallConfig{
			Enabled: true, BeforeTask: true, SessionStart: true,
			BudgetTokens: defaultRecallBudget,
			MinChars:     defaultRecallMinChars,
			MinScore:     defaultRecallMinScore,
		},
		Soul: SoulConfig{
			Enabled: true, ObserveAssistant: false, AutoApplyTraits: false,
			BudgetTokens: 0, ObserveMinChars: defaultSoulObserveChars, ObserveIntervalMinutes: defaultSoulIntervalMin,
		},
		RecallMode:  IntegrationSkillGuided,
		CaptureMode: IntegrationNone,
	}
}

func LoadManifest(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, err
	}

	var raw rawManifestFile
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return Manifest{}, fmt.Errorf("decode agent manifest: %w", err)
	}
	manifest := DefaultManifest(raw.Agent.Client, filepath.Dir(filepath.Dir(path)))
	if raw.Agent.Scope != "" {
		manifest.Scope = raw.Agent.Scope
	}
	if raw.Agent.Wing != "" {
		manifest.Wing = raw.Agent.Wing
	}
	if raw.Agent.Policy != "" {
		manifest.Policy = Policy(raw.Agent.Policy)
	}
	manifest.ClientConfigPath = raw.Agent.ClientConfigPath
	manifest.HookConfigPath = raw.Agent.HookConfigPath
	if raw.Agent.RecallMode != "" {
		manifest.RecallMode = IntegrationMode(raw.Agent.RecallMode)
	}
	if raw.Agent.CaptureMode != "" {
		manifest.CaptureMode = IntegrationMode(raw.Agent.CaptureMode)
	}
	if raw.Capture.UserPrompts != nil {
		manifest.Capture.UserPrompts = *raw.Capture.UserPrompts
	}
	if raw.Capture.AssistantResponses != nil {
		manifest.Capture.AssistantResponses = *raw.Capture.AssistantResponses
	}
	if raw.Capture.MinChars != nil {
		manifest.Capture.MinChars = *raw.Capture.MinChars
	}
	if raw.Capture.RedactSecrets != nil {
		manifest.Capture.RedactSecrets = *raw.Capture.RedactSecrets
	}
	if raw.Capture.DeduplicateSessions != nil {
		manifest.Capture.DeduplicateSessions = *raw.Capture.DeduplicateSessions
	}
	if raw.Capture.Mode != "" {
		manifest.Capture.Mode = raw.Capture.Mode
	}
	if raw.Capture.TransientTTLHours != nil {
		manifest.Capture.TransientTTLHours = *raw.Capture.TransientTTLHours
	}
	if raw.Capture.DurableThreshold != nil {
		manifest.Capture.DurableThreshold = *raw.Capture.DurableThreshold
	}
	if raw.Capture.ProposeThreshold != nil {
		manifest.Capture.ProposeThreshold = *raw.Capture.ProposeThreshold
	}
	if raw.Capture.ProposedTTLHours != nil {
		manifest.Capture.ProposedTTLHours = *raw.Capture.ProposedTTLHours
	}
	if raw.Recall.Enabled != nil {
		manifest.Recall.Enabled = *raw.Recall.Enabled
	}
	if raw.Recall.BeforeTask != nil {
		manifest.Recall.BeforeTask = *raw.Recall.BeforeTask
	}
	if raw.Recall.SessionStart != nil {
		manifest.Recall.SessionStart = *raw.Recall.SessionStart
	}
	if raw.Recall.BudgetTokens != nil {
		manifest.Recall.BudgetTokens = *raw.Recall.BudgetTokens
	}
	if raw.Recall.MinChars != nil {
		manifest.Recall.MinChars = *raw.Recall.MinChars
	}
	if raw.Recall.MinScore != nil {
		manifest.Recall.MinScore = *raw.Recall.MinScore
	}
	if raw.Soul.Enabled != nil {
		manifest.Soul.Enabled = *raw.Soul.Enabled
	}
	if raw.Soul.ObserveAssistant != nil {
		manifest.Soul.ObserveAssistant = *raw.Soul.ObserveAssistant
	}
	if raw.Soul.AutoApplyTraits != nil {
		manifest.Soul.AutoApplyTraits = *raw.Soul.AutoApplyTraits
	}
	if raw.Soul.BudgetTokens != nil {
		manifest.Soul.BudgetTokens = *raw.Soul.BudgetTokens
	}
	if raw.Soul.ObserveMinChars != nil {
		manifest.Soul.ObserveMinChars = *raw.Soul.ObserveMinChars
	}
	if raw.Soul.ObserveIntervalMinutes != nil {
		manifest.Soul.ObserveIntervalMinutes = *raw.Soul.ObserveIntervalMinutes
	}
	if err := manifest.Validate(); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func SaveManifest(path string, manifest Manifest) error {
	if err := manifest.Validate(); err != nil {
		return err
	}
	data, err := yaml.Marshal(manifestFile{
		Agent:   manifestAgent{Client: manifest.Client, Scope: manifest.Scope, Wing: manifest.Wing, Policy: manifest.Policy, ClientConfigPath: manifest.ClientConfigPath, HookConfigPath: manifest.HookConfigPath, RecallMode: manifest.RecallMode, CaptureMode: manifest.CaptureMode},
		Capture: manifest.Capture,
		Recall:  manifest.Recall,
		Soul:    manifest.Soul,
	})
	if err != nil {
		return fmt.Errorf("encode agent manifest: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create agent manifest directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".agent.yaml.*.tmp")
	if err != nil {
		return fmt.Errorf("create agent manifest temporary file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set agent manifest permissions: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write agent manifest: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close agent manifest: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("install agent manifest: %w", err)
	}
	return nil
}

func (m Manifest) Validate() error {
	if strings.TrimSpace(m.Client) == "" {
		return errors.New("agent manifest client is required")
	}
	if m.Scope != ScopeProject && m.Scope != ScopeUser {
		return fmt.Errorf("agent manifest scope %q is invalid", m.Scope)
	}
	if _, err := ParsePolicy(string(m.Policy)); err != nil {
		return err
	}
	if _, ok := LookupClient(m.Client); !ok {
		return fmt.Errorf("agent manifest client %q is unsupported", m.Client)
	}
	if !m.RecallMode.IsValid() || !m.CaptureMode.IsValid() {
		return fmt.Errorf("agent manifest integration modes are invalid: recall=%q capture=%q", m.RecallMode, m.CaptureMode)
	}
	if m.Wing == "auto" {
		return errors.New("agent manifest wing must be resolved before saving")
	}
	if !wingPattern.MatchString(m.Wing) {
		return fmt.Errorf("agent manifest wing %q is invalid", m.Wing)
	}
	if m.Capture.MinChars < 0 || m.Capture.MinChars > 10000 {
		return fmt.Errorf("agent manifest capture.min_chars must be between 0 and 10000")
	}
	if m.Capture.Mode != "" && m.Capture.Mode != CaptureModeClassified && m.Capture.Mode != CaptureModeFull {
		return fmt.Errorf("agent manifest capture.mode %q is invalid: use classified or full", m.Capture.Mode)
	}
	if m.Capture.TransientTTLHours < 0 || m.Capture.TransientTTLHours > 8760 {
		return fmt.Errorf("agent manifest capture.transient_ttl_hours must be between 0 and 8760")
	}
	if m.Capture.DurableThreshold < 0 || m.Capture.DurableThreshold > 1 {
		return fmt.Errorf("agent manifest capture.durable_threshold must be between 0 and 1")
	}
	if m.Capture.ProposeThreshold < 0 || m.Capture.ProposeThreshold > 1 {
		return fmt.Errorf("agent manifest capture.propose_threshold must be between 0 and 1")
	}
	if m.Capture.ProposeThreshold >= m.Capture.DurableThreshold {
		return fmt.Errorf("agent manifest capture.propose_threshold must be lower than capture.durable_threshold")
	}
	if m.Capture.ProposedTTLHours < 0 || m.Capture.ProposedTTLHours > 8760 {
		return fmt.Errorf("agent manifest capture.proposed_ttl_hours must be between 0 and 8760")
	}
	if m.Recall.BudgetTokens < 0 || m.Recall.BudgetTokens > 10000 {
		return fmt.Errorf("agent manifest recall.budget_tokens must be between 0 and 10000")
	}
	if m.Recall.MinChars < 0 || m.Recall.MinChars > 10000 {
		return fmt.Errorf("agent manifest recall.min_chars must be between 0 and 10000")
	}
	if m.Recall.MinScore < 0 || m.Recall.MinScore > 1 {
		return fmt.Errorf("agent manifest recall.min_score must be between 0 and 1")
	}
	if m.Soul.BudgetTokens < 0 || m.Soul.BudgetTokens > 10000 {
		return fmt.Errorf("agent manifest soul.budget_tokens must be between 0 and 10000")
	}
	if m.Soul.ObserveMinChars < 0 || m.Soul.ObserveMinChars > 1000000 {
		return fmt.Errorf("agent manifest soul.observe_min_chars must be between 0 and 1000000")
	}
	if m.Soul.ObserveIntervalMinutes < 0 || m.Soul.ObserveIntervalMinutes > 10080 {
		return fmt.Errorf("agent manifest soul.observe_interval_minutes must be between 0 and 10080")
	}
	return nil
}

func ResolveProjectWing(projectRoot string) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errors.New("project root is required")
	}
	abs, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", fmt.Errorf("resolve project root: %w", err)
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("resolve project root symlinks: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("inspect project root: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("project root %q is not a directory", abs)
	}
	identity := "path:" + filepath.Clean(abs)
	if output, err := exec.Command("git", "-C", abs, "config", "--get", "remote.origin.url").Output(); err == nil {
		if remote := normalizeGitRemote(string(output)); remote != "" {
			identity = "remote:" + remote
		}
	}
	digest := sha256.Sum256([]byte(identity))
	return "project-" + hex.EncodeToString(digest[:])[:12], nil
}

func normalizeGitRemote(remote string) string {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return ""
	}
	trimPath := func(path string) string {
		path = strings.Trim(strings.TrimSpace(path), "/")
		path = strings.ToLower(path)
		path = strings.TrimSuffix(path, ".git")
		return path
	}
	if parsed, err := url.Parse(remote); err == nil && parsed.Scheme != "" {
		host := strings.ToLower(parsed.Hostname())
		path := trimPath(parsed.Path)
		if host != "" && path != "" {
			return host + "/" + path
		}
	}
	if !strings.Contains(remote, "://") {
		if colon := strings.IndexByte(remote, ':'); colon > 1 {
			host := remote[:colon]
			if at := strings.LastIndexByte(host, '@'); at >= 0 {
				host = host[at+1:]
			}
			path := trimPath(remote[colon+1:])
			if host != "" && path != "" {
				return strings.ToLower(host) + "/" + path
			}
		}
	}
	return ""
}
