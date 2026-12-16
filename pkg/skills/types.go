package skills

import (
	"path/filepath"
	"time"
)

// Skill represents a loaded skill with its metadata and content.
type Skill struct {
	// Name is the skill identifier (from YAML front matter).
	Name string `json:"name" yaml:"name"`

	// Description describes what the skill does and when to use it.
	Description string `json:"description" yaml:"description"`

	// Context/Agent/Model are the eino ADK skill spec extensions: they let a skill
	// declare which sub-agent and model should execute it.
	Context string `json:"context,omitempty" yaml:"context,omitempty"`
	Agent   string `json:"agent,omitempty" yaml:"agent,omitempty"`
	Model   string `json:"model,omitempty" yaml:"model,omitempty"`

	// Path is the absolute path to the skill directory.
	Path string `json:"path"`

	// Content is the full markdown body (loaded on demand).
	Content string `json:"-"`

	// Source indicates where the skill was loaded from.
	Source SkillSource `json:"source"`

	// LoadedAt is when the skill was loaded.
	LoadedAt time.Time `json:"loaded_at"`
}

// SkillSource indicates where a skill was loaded from.
type SkillSource string

const (
	// SourceGlobal is the legacy name for Golem-level global skills.
	// Retained for backward compatibility; new code should prefer SourceGolem.
	// Directory: ~/.echoryn/golem/skills/
	SourceGlobal SkillSource = "global"

	// SourceGolem explicitly denotes Golem-local execution skills.
	// These describe what a specific Golem node can directly execute.
	// Directory: ~/.echoryn/golem/skills/
	SourceGolem SkillSource = "golem"

	// SourceHivemind denotes Hivemind-level global decision skills.
	// These describe strategic capabilities the system can accomplish
	// by orchestrating one or more Golem nodes — they are NOT directly executable.
	// Directory: ~/.echoryn/skills/
	SourceHivemind SkillSource = "hivemind"

	// SourceProject denotes project-level skills local to a workspace.
	// These take highest priority and override same-named skills from other sources.
	// Directory: <project>/.echoryn/skills/
	SourceProject SkillSource = "project"

	// SourceBuiltin denotes skills compiled into the binary.
	SourceBuiltin SkillSource = "builtin"
)

// Frontmatter represents the YAML frontmatter of a SKILL.md file.
type Frontmatter struct {
	Name        string `json:"name" yaml:"name"`
	Description string `json:"description" yaml:"description"`

	// eino ADK skill spec extensions (aligned with Anthropic + agentskills.io,
	// with the CloudWeGo enhancement for per-skill agent/model routing).
	Context string `json:"context,omitempty" yaml:"context,omitempty"`
	Agent   string `json:"agent,omitempty" yaml:"agent,omitempty"`
	Model   string `json:"model,omitempty" yaml:"model,omitempty"`

	// Optional fields
	Version      string   `json:"version,omitempty" yaml:"version,omitempty"`
	Author       string   `json:"author,omitempty" yaml:"author,omitempty"`
	License      string   `json:"license,omitempty" yaml:"license,omitempty"`
	AllowedTools []string `json:"allowed_tools,omitempty" yaml:"allowed_tools,omitempty"`

	// Capabilities lists the capability tags these skills provides (used for scheduler matching)
	Capabilities []string `json:"capabilities,omitempty" yaml:"capabilities,omitempty"`
}

// Validate checks if the frontmatter is valid.
func (f *Frontmatter) Validate() error {
	if f.Name == "" {
		return ErrMissingName
	}
	if len(f.Name) > MaxNameLength {
		return ErrNameTooLong
	}
	if f.Description == "" {
		return ErrMissingDescription
	}
	if len(f.Description) > MaxDescriptionLength {
		return ErrDescriptionTooLong
	}
	return nil
}

// SkillMetadata is the lightweight metadata loaded at startup.
// Only name and description are included to minimize context usage.
type SkillMetadata struct {
	Name         string      `json:"name"`
	Description  string      `json:"description"`
	Context      string      `json:"context,omitempty"`
	Agent        string      `json:"agent,omitempty"`
	Model        string      `json:"model,omitempty"`
	Source       SkillSource `json:"source"`
	Path         string      `json:"path"`
	Capabilities []string    `json:"capabilities,omitempty"`
}

// SkillMDPath returns the path to SKILL.md within the skill directory.
func (s *Skill) SkillMDPath() string {
	return filepath.Join(s.Path, SkillFileName)
}

// --- Constants and limits ---
const (
	// MaxNameLength is the maximum length for skill names.
	MaxNameLength = 64

	// MaxDescriptionLength is the maximum length for descriptions.
	MaxDescriptionLength = 1024

	// SkillFileName is the required filename for skill definitions.
	SkillFileName = "SKILL.md"
)

// --- Errors ---

// SkillError is the base error type for skill operations.
type SkillError struct {
	SkillPath string
	Message   string
	Err       error
}

func (e *SkillError) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *SkillError) Unwrap() error {
	return e.Err
}

// Predefined errors
var (
	ErrMissingName        = &SkillError{Message: "skill name is required"}
	ErrNameTooLong        = &SkillError{Message: "skill name exceeds maximum length"}
	ErrMissingDescription = &SkillError{Message: "skill description is required"}
	ErrDescriptionTooLong = &SkillError{Message: "skill description exceeds maximum length"}
	ErrSkillNotFound      = &SkillError{Message: "skill not found"}
	ErrInvalidFrontmatter = &SkillError{Message: "invalid YAML frontmatter"}
	ErrMissingSkillMD     = &SkillError{Message: "SKILL.md file not found"}
)
