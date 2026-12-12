package main

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/yaklabco/dot/internal/bootstrap"
)

func completeValues(values ...string) cobra.CompletionFunc {
	return func(_ *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
		var matches []string
		for _, v := range values {
			if strings.HasPrefix(v, prefix) {
				matches = append(matches, v)
			}
		}
		return matches, cobra.ShellCompDirectiveNoFileComp
	}
}

func registerOptionCompletions(cmd *cobra.Command) {
	formats := []string{"text", "json", "yaml", "table"}
	if cmd.Name() == "init" {
		formats = []string{"yaml", "json", "toml"}
	} else if cmd.Parent() != nil && cmd.Parent().Name() == "config" {
		formats = formats[:3]
	}
	for name, complete := range map[string]cobra.CompletionFunc{
		"format":          completeValues(formats...),
		"color":           completeValues("auto", "always", "never"),
		"sort":            completeValues("name", "links", "date"),
		"mode":            completeValues("fast", "deep"),
		"scan-mode":       completeValues("off", "scoped", "deep"),
		"scope":           completeValues("user", "repo"),
		"conflict-policy": completeValues("backup", "fail", "skip", "overwrite"),
		"layout":          completeValues("auto", "prefixed", "full-tree"),
		"profile":         completeProfiles,
	} {
		if cmd.LocalFlags().Lookup(name) != nil || cmd.PersistentFlags().Lookup(name) != nil {
			if err := cmd.RegisterFlagCompletionFunc(name, complete); err != nil {
				panic(err)
			}
		}
	}
	for _, sub := range cmd.Commands() {
		registerOptionCompletions(sub)
	}
}

func completeProfiles(cmd *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
	cfg, err := buildConfigWithCmd(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	b, err := bootstrap.Load(context.Background(), cfg.FS, filepath.Join(cfg.PackageDir, ".dotbootstrap.yaml"))
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names := make([]string, 0, len(b.Profiles))
	for name := range b.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return completeValues(names...)(cmd, args, prefix)
}
