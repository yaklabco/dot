package doctor

import (
	"path/filepath"
	"strings"
)

// PatternCategory describes type of symlink based on its target.
type PatternCategory struct {
	Name        string
	Description string
	Patterns    []string // Glob patterns for targets
	Confidence  string   // "high", "medium", "low"
}

// DefaultPatternCategories returns hardcoded system patterns.
func DefaultPatternCategories() []PatternCategory {
	return []PatternCategory{
		{
			Name:        "cargo",
			Description: "Rust/Cargo managed binaries",
			Patterns:    []string{"*/.cargo/bin/*", "*/cargo/bin/*"},
			Confidence:  "high",
		},
		{
			Name:        "npm",
			Description: "NPM/Node managed tools",
			Patterns:    []string{"*/.npm/*", "*/node_modules/*", "*/.nvm/*"},
			Confidence:  "high",
		},
		{
			Name:        "system",
			Description: "System package manager",
			Patterns:    []string{"/usr/bin/*", "/usr/local/bin/*", "/opt/*"},
			Confidence:  "high",
		},
		{
			Name:        "vscode",
			Description: "VSCode managed extensions",
			Patterns:    []string{"*/.vscode/*", "*/.vscode-server/*"},
			Confidence:  "high",
		},
		{
			Name:        "flatpak",
			Description: "Flatpak managed applications",
			Patterns:    []string{"*/.local/share/flatpak/*"},
			Confidence:  "high",
		},
		{
			Name:        "nix",
			Description: "Nix/home-manager managed",
			Patterns:    []string{"*/nix/store/*", "*/nix/profiles/*", "*/nix/var/*"},
			Confidence:  "high",
		},
		{
			Name:        "jetbrains",
			Description: "JetBrains IDE managed",
			Patterns:    []string{"*/.local/share/JetBrains/*"},
			Confidence:  "high",
		},
	}
}

// CategorizeSymlink returns category for a symlink target, or nil if unknown.
func CategorizeSymlink(target string, categories []PatternCategory) *PatternCategory {
	for i, cat := range categories {
		if MatchingTargetPattern(target, cat.Patterns) != "" {
			return &categories[i]
		}
	}
	return nil
}

// MatchingTargetPattern finds the same destination rule used during classification.
func MatchingTargetPattern(target string, patterns []string) string {
	path := filepath.ToSlash(target)
	for _, pattern := range patterns {
		// Built-in rules such as */.cargo/bin/* denote complete directory
		// components at any depth. The destination can have nested children.
		if strings.HasPrefix(pattern, "*/") && strings.HasSuffix(pattern, "/*") && len(pattern) > 3 {
			if strings.Contains(path, pattern[1:len(pattern)-1]) {
				return pattern
			}
			continue
		}
		if ok, _ := filepath.Match(pattern, target); ok {
			return pattern
		}
	}
	return ""
}
