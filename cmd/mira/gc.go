package main

import (
	"context"
	"fmt"

	"github.com/benoitpetit/mira/internal/app"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/spf13/cobra"
)

type gcArchiveExecutor interface {
	Execute(context.Context) (*interactors.ArchiveMemoriesOutput, error)
	Preview(context.Context) (*interactors.ArchiveMemoriesOutput, error)
}

func executeGC(ctx context.Context, archive gcArchiveExecutor, apply bool) (*interactors.ArchiveMemoriesOutput, error) {
	if apply {
		return archive.Execute(ctx)
	}
	return archive.Preview(ctx)
}

func newGCCmd() *cobra.Command {
	var apply, dryRun bool
	cmd := &cobra.Command{
		Use:   "gc",
		Short: "Preview or archive expired session notes and debug logs",
		Long: `Previews memories eligible for archival without changing data by default.
Pass --apply to mark eligible records archived. Archived records are retained
and can be restored; MIRA does not delete them.`,
		Example: `  mira gc
  mira gc --apply`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if apply && dryRun {
				return fmt.Errorf("--apply and --dry-run cannot be used together")
			}
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			applyStoragePath(cfg)
			input := struct {
				Apply bool `json:"apply"`
			}{Apply: apply}
			var output interactors.ArchiveMemoriesOutput
			if handled, err := runDaemonOperation(cmd.Context(), cfg, "gc", input, &output); err != nil {
				return fmt.Errorf("gc: %w", err)
			} else if handled {
				printGCResult(&output, apply)
				return nil
			}
			application, err := app.NewApplication(cfg)
			if err != nil {
				return fmt.Errorf("gc: failed to initialize application: %w", err)
			}
			defer application.Close()
			result, err := executeGC(cmd.Context(), application.ArchiveMemoriesUC(), apply)
			if err != nil {
				return fmt.Errorf("gc: %w", err)
			}
			printGCResult(result, apply)
			return nil
		},
	}
	cmd.Flags().BoolVar(&apply, "apply", false, "apply the archival transitions")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "preview candidates without changing memory state (the default)")
	return cmd
}

func printGCResult(output *interactors.ArchiveMemoriesOutput, applied bool) {
	if output == nil || output.Result == nil {
		fmt.Println("No archive candidates.")
		return
	}
	result := output.Result
	verb := "Would archive"
	if applied {
		verb = "Archived"
	}
	fmt.Printf("%s %d session notes and %d debug logs (%d estimated tokens). Archived records are retained.\n",
		verb, result.SessionNotes, result.DebugLogs, result.TokensArchived)
}
