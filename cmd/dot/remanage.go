package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/spf13/cobra"

	"github.com/yaklabco/dot/pkg/dot"
)

// newRemanageCommand creates the remanage command.
func newRemanageCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remanage PACKAGE [PACKAGE...]",
		Short: "Reinstall packages with incremental updates",
		Long: `Reconcile each package with its source files. Keep correct links,
repair missing links and retire removed or ignored paths.`,
		Args:              argsWithUsage(cobra.MinimumNArgs(1)),
		RunE:              runRemanage,
		ValidArgsFunction: packageCompletion(true), // Complete with installed packages
	}

	return cmd
}

func runRemanage(cmd *cobra.Command, args []string) error {
	cfg, err := buildConfigWithCmd(cmd)
	if err != nil {
		return err
	}
	client, err := dot.NewClient(cfg)
	if err != nil {
		return err
	}
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.DryRun {
		plan, err := client.PlanRemanage(ctx, args...)
		if err != nil {
			printCommandError(cmd, err)
			return err
		}
		if !cfg.Quiet {
			reportReservedPackages(cmd, plan)
			reportScan(cmd, cfg, plan)
			renderRefresh(cmd.OutOrStdout(), plan)
		}
		return nil
	}
	changed, err := client.RemanageWithResult(ctx, args...)
	var unchanged dot.ErrNoChanges
	if err != nil && !errors.As(err, &unchanged) {
		printCommandError(cmd, err)
		return err
	}
	if cfg.Quiet || cfg.Batch {
		return nil
	}
	if err != nil {
		formatNoChangesMessage(cmd.OutOrStdout(), len(unchanged.Packages), shouldUseColor())
	} else {
		formatSuccessMessage(cmd.OutOrStdout(), "remanaged", len(changed), shouldUseColor())
	}
	return nil
}

func renderRefresh(w io.Writer, plan dot.Plan) {
	fmt.Fprintln(w, "Dry run. No changes applied.")
	actions := make(map[string][]string)
	for _, op := range plan.Operations {
		switch typed := op.(type) {
		case dot.LinkDelete:
			actions["Retire"] = append(actions["Retire"], typed.Target.String())
		case dot.LinkCreate:
			label := "Add"
			if slices.Contains(plan.Metadata.RepairedLinks, typed.Target.String()) {
				label = "Repair"
			}
			actions[label] = append(actions[label], typed.Target.String()+" -> "+typed.Source.String())
		case dot.FileBackup:
			actions["Back up"] = append(actions["Back up"], typed.Source.String()+" -> "+typed.Backup.String())
		case dot.FileDelete:
			actions["Replace"] = append(actions["Replace"], typed.Path.String())
		}
	}
	for _, links := range plan.PackageSkippedLinks {
		actions["Unchanged"] = append(actions["Unchanged"], links...)
	}
	actions["Refresh content hash"] = plan.Metadata.ContentChanges
	for _, label := range []string{"Retire", "Back up", "Replace", "Add", "Repair", "Unchanged", "Refresh content hash"} {
		slices.Sort(actions[label])
		for _, path := range actions[label] {
			fmt.Fprintln(w, label, path)
		}
	}
	if len(plan.Metadata.ChangedPackages) == 0 {
		fmt.Fprintln(w, "No changes detected.")
	}
}
