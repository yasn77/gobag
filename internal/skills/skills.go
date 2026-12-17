package skills

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yasn77/gobag/internal/version"
)

//go:embed assets/gobag/SKILL.md
var embeddedFS embed.FS

const (
	skillName     = "gobag"
	embeddedPath  = "assets/gobag/SKILL.md"
	skillFilename = "SKILL.md"
)

// Target represents an AI agent skill installation directory.
type Target struct {
	Agent     string `json:"agent" yaml:"agent"`
	Scope     string `json:"scope" yaml:"scope"`
	Dir       string `json:"dir" yaml:"dir"`
	SkillFile string `json:"skill_file" yaml:"skill_file"`
	Installed bool   `json:"installed" yaml:"installed"`
	UpToDate  bool   `json:"up_to_date" yaml:"up_to_date"`
	SHA256    string `json:"sha256,omitempty" yaml:"sha256,omitempty"`
}

// EmbeddedContent returns the embedded SKILL.md bytes with version footer metadata.
func EmbeddedContent() ([]byte, string, error) {
	raw, err := embeddedFS.ReadFile(embeddedPath)
	if err != nil {
		return nil, "", fmt.Errorf("read embedded skill: %w", err)
	}
	content := fmt.Sprintf("%s\n<!-- gobag-skill-version: %s -->\n", strings.TrimRight(string(raw), "\n"), version.Version)
	sum := sha256.Sum256([]byte(content))
	return []byte(content), hex.EncodeToString(sum[:]), nil
}

// ResolveTargets returns skill installation targets for the requested agent and scope ("user" or "project").
func ResolveTargets(agent, scope, customDir, homeDir, workDir string) ([]Target, error) {
	if customDir != "" {
		dir := filepath.Join(customDir, skillName)
		return []Target{inspectTarget("custom", "custom", dir)}, nil
	}
	if scope == "" {
		scope = "user"
	}
	if scope != "user" && scope != "project" {
		return nil, fmt.Errorf("invalid scope %q (expected user or project)", scope)
	}
	if agent == "" {
		agent = "all"
	}

	var base string
	if scope == "user" {
		if homeDir == "" {
			var err error
			homeDir, err = os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("determine home directory: %w", err)
			}
		}
		base = homeDir
	} else {
		if workDir == "" {
			var err error
			workDir, err = os.Getwd()
			if err != nil {
				return nil, fmt.Errorf("determine working directory: %w", err)
			}
		}
		base = workDir
	}

	type preset struct {
		name string
		rel  string
	}
	presets := []preset{
		{name: "agents", rel: filepath.Join(".agents", "skills", skillName)},
		{name: "claude", rel: filepath.Join(".claude", "skills", skillName)},
		{name: "opencode", rel: filepath.Join(".config", "opencode", "skills", skillName)},
		{name: "codex", rel: filepath.Join(".codex", "skills", skillName)},
	}
	if scope == "project" {
		presets = []preset{
			{name: "agents", rel: filepath.Join(".agents", "skills", skillName)},
			{name: "claude", rel: filepath.Join(".claude", "skills", skillName)},
		}
	}

	var out []Target
	for _, p := range presets {
		if agent != "all" && agent != p.name {
			continue
		}
		out = append(out, inspectTarget(p.name, scope, filepath.Join(base, p.rel)))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("unknown agent preset %q (valid: all, agents, claude, opencode, codex)", agent)
	}
	return out, nil
}

func inspectTarget(agent, scope, dir string) Target {
	skillFile := filepath.Join(dir, skillFilename)
	t := Target{
		Agent:     agent,
		Scope:     scope,
		Dir:       dir,
		SkillFile: skillFile,
	}
	_, expectedHash, err := EmbeddedContent()
	if err != nil {
		return t
	}
	data, err := os.ReadFile(skillFile)
	if err != nil {
		return t
	}
	t.Installed = true
	sum := sha256.Sum256(data)
	t.SHA256 = hex.EncodeToString(sum[:])
	t.UpToDate = t.SHA256 == expectedHash
	return t
}

// Install writes the embedded SKILL.md to each target.
func Install(targets []Target) ([]Target, error) {
	content, hash, err := EmbeddedContent()
	if err != nil {
		return nil, err
	}
	updated := make([]Target, 0, len(targets))
	for _, t := range targets {
		if err := os.MkdirAll(t.Dir, 0o755); err != nil {
			return updated, fmt.Errorf("create skill dir %s: %w", t.Dir, err)
		}
		if err := os.WriteFile(t.SkillFile, content, 0o644); err != nil {
			return updated, fmt.Errorf("write skill %s: %w", t.SkillFile, err)
		}
		t.Installed = true
		t.UpToDate = true
		t.SHA256 = hash
		updated = append(updated, t)
	}
	return updated, nil
}

// Update refreshes only already-installed skill targets that are out of date.
func Update(targets []Target) ([]Target, error) {
	var toUpdate []Target
	for _, t := range targets {
		if t.Installed && !t.UpToDate {
			toUpdate = append(toUpdate, t)
		}
	}
	if len(toUpdate) == 0 {
		return nil, nil
	}
	return Install(toUpdate)
}

// Remove deletes installed gobag skill directories for each target.
func Remove(targets []Target) ([]Target, error) {
	var removed []Target
	for _, t := range targets {
		if !t.Installed {
			continue
		}
		if err := os.RemoveAll(t.Dir); err != nil {
			return removed, fmt.Errorf("remove skill dir %s: %w", t.Dir, err)
		}
		t.Installed = false
		t.UpToDate = false
		t.SHA256 = ""
		removed = append(removed, t)
	}
	return removed, nil
}
