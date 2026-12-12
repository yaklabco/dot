// Package shellquote formats POSIX shell arguments in suggested commands.
package shellquote

import (
	"regexp"
	"strings"
)

var plain = regexp.MustCompile("^[a-zA-Z0-9_./@%+,=-]+$")

// Arg quotes one literal argument.
func Arg(s string) string {
	if plain.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// Join formats a command from its individual arguments.
func Join(args ...string) string {
	words := make([]string, len(args))
	for i, arg := range args {
		words[i] = Arg(arg)
	}
	return strings.Join(words, " ")
}

// PackageCommand keeps repairs on the installation that was inspected.
func PackageCommand(action, pkg, packageDir, targetDir string) string {
	args := []string{"dot", action}
	if !strings.HasPrefix(pkg, "-") {
		args = append(args, pkg)
	}
	if packageDir != "" {
		args = append(args, "--dir", packageDir)
	}
	if targetDir != "" {
		args = append(args, "--target", targetDir)
	}
	if strings.HasPrefix(pkg, "-") {
		args = append(args, "--", pkg)
	}
	return Join(args...)
}
