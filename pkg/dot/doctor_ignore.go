package dot

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yaklabco/dot/internal/manifest"
)

// IgnoredLink describes a symlink the user acknowledged and wants doctor to ignore.
type IgnoredLink = manifest.IgnoredLink

func (s *DoctorService) relativeIgnorePath(path string) (string, error) {
	if filepath.IsAbs(path) {
		rel, err := filepath.Rel(s.targetDir, path)
		if err != nil {
			return "", err
		}
		path = rel
	}
	if !filepath.IsLocal(path) || filepath.Clean(path) == "." {
		return "", fmt.Errorf("provide a symlink path inside target %q, for example .nix-profile", s.targetDir)
	}
	return filepath.Clean(path), nil
}

func validateIgnorePattern(pattern string) error {
	pattern = strings.TrimPrefix(pattern, "target:")
	if _, err := filepath.Match(pattern, ""); err != nil || strings.TrimSpace(pattern) == "" || pattern == "!" {
		return fmt.Errorf("invalid ignore pattern %q, use a glob such as Code/*", pattern)
	}
	return nil
}

// IgnoreLink adds a symlink to the ignore list.
func (s *DoctorService) IgnoreLink(ctx context.Context, linkPath, reason string) error {
	linkPath, err := s.relativeIgnorePath(linkPath)
	if err != nil {
		return err
	}
	targetPath, err := s.getTargetPath()
	if err != nil {
		return err
	}

	manifestResult := s.manifestSvc.Load(ctx, targetPath)
	if !manifestResult.IsOk() {
		return manifestResult.UnwrapErr()
	}
	m := manifestResult.Unwrap()

	// Read link target
	fullPath := filepath.Join(s.targetDir, linkPath)
	target, err := s.fs.ReadLink(ctx, fullPath)
	if err != nil {
		return fmt.Errorf("cannot read link: %w", err)
	}

	m.AddIgnoredLink(linkPath, target, reason)

	if s.config.DryRun {
		return nil
	}
	s.logger.Info(ctx, "ignored_link", "path", linkPath, "target", target)

	return s.manifestSvc.Save(ctx, targetPath, m)
}

// IgnorePattern adds a glob pattern to ignore list.
func (s *DoctorService) IgnorePattern(ctx context.Context, pattern string) error {
	if err := validateIgnorePattern(pattern); err != nil {
		return err
	}
	targetPath, err := s.getTargetPath()
	if err != nil {
		return err
	}

	manifestResult := s.manifestSvc.Load(ctx, targetPath)
	if !manifestResult.IsOk() {
		return manifestResult.UnwrapErr()
	}
	m := manifestResult.Unwrap()

	m.AddIgnoredPattern(pattern)

	if s.config.DryRun {
		return nil
	}
	s.logger.Info(ctx, "ignored_pattern", "pattern", pattern)

	return s.manifestSvc.Save(ctx, targetPath, m)
}

// UnignorePattern removes a glob pattern from the ignore list.
func (s *DoctorService) UnignorePattern(ctx context.Context, pattern string) error {
	targetPath, err := s.getTargetPath()
	if err != nil {
		return err
	}

	manifestResult := s.manifestSvc.Load(ctx, targetPath)
	if !manifestResult.IsOk() {
		return manifestResult.UnwrapErr()
	}
	m := manifestResult.Unwrap()

	if !m.RemoveIgnoredPattern(pattern) {
		return fmt.Errorf("pattern not in ignore list: %s", pattern)
	}

	if s.config.DryRun {
		return nil
	}
	s.logger.Info(ctx, "unignored_pattern", "pattern", pattern)

	return s.manifestSvc.Save(ctx, targetPath, m)
}

// UnignoreLink removes a symlink from ignore list.
func (s *DoctorService) UnignoreLink(ctx context.Context, linkPath string) error {
	linkPath, err := s.relativeIgnorePath(linkPath)
	if err != nil {
		return err
	}
	targetPath, err := s.getTargetPath()
	if err != nil {
		return err
	}

	manifestResult := s.manifestSvc.Load(ctx, targetPath)
	if !manifestResult.IsOk() {
		return manifestResult.UnwrapErr()
	}
	m := manifestResult.Unwrap()

	if !m.RemoveIgnoredLink(linkPath) {
		return fmt.Errorf("link not in ignore list: %s", linkPath)
	}

	if s.config.DryRun {
		return nil
	}
	s.logger.Info(ctx, "unignored_link", "path", linkPath)

	return s.manifestSvc.Save(ctx, targetPath, m)
}

// ListIgnored returns all ignored links and patterns.
func (s *DoctorService) ListIgnored(ctx context.Context) (map[string]manifest.IgnoredLink, []string, error) {
	targetPath, err := s.getTargetPath()
	if err != nil {
		return nil, nil, err
	}

	manifestResult := s.manifestSvc.Load(ctx, targetPath)
	if !manifestResult.IsOk() {
		return nil, nil, manifestResult.UnwrapErr()
	}
	m := manifestResult.Unwrap()

	if m.Doctor == nil {
		return make(map[string]manifest.IgnoredLink), []string{}, nil
	}

	patterns := slices.Clone(m.Doctor.IgnoredPatterns)
	for _, p := range m.Doctor.IgnoredTargetPatterns {
		patterns = append(patterns, "target:"+p)
	}
	return m.Doctor.IgnoredLinks, patterns, nil
}
