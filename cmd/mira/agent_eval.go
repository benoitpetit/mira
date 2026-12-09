package main

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/spf13/cobra"
)

func newAgentEvalCmd() *cobra.Command {
	var manifestPath string
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "eval",
		Short: "Evaluate the capture decision policy against built-in fixtures",
		Long: `Runs the multi-signal capture decision over fixed examples and prints the
explicit decision for each one plus aggregate precision/recall counts. The
command is read-only: it never writes memories and does not need the daemon.`,
		Example: `  mira agent eval
  mira agent eval --json
  mira agent eval --manifest .mira/agent.yaml`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			manifest := agentinstall.DefaultManifest("eval", ".")
			source := "defaults (no manifest found)"
			if manifestPath != "" {
				path, err := resolveAgentManifest(manifestPath)
				if err != nil {
					return err
				}
				loaded, err := agentinstall.LoadManifest(path)
				if err != nil {
					return fmt.Errorf("load agent manifest: %w", err)
				}
				manifest = loaded
				source = path
			} else if path, err := resolveAgentManifest(""); err == nil {
				loaded, err := agentinstall.LoadManifest(path)
				if err != nil {
					return fmt.Errorf("load agent manifest: %w", err)
				}
				manifest = loaded
				source = path
			}

			result := agentbridge.RunCaptureEval(agentbridge.CapturePolicyFromManifest(manifest))
			if asJSON {
				encoded, err := json.MarshalIndent(result, "", "  ")
				if err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), string(encoded))
				if failures := result.EvalFailures(); failures != "" {
					return fmt.Errorf("%s", failures)
				}
				return nil
			}

			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "capture eval — manifest: %s\n\n", source)
			w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(w, "CASE\tEXPECTED\tACTUAL\tCONF\tTTL\tSTATUS")
			for _, c := range result.Cases {
				expected := c.ExpectedAction
				if c.ExpectedType != "" {
					expected += "/" + c.ExpectedType
				}
				if c.ExpectedProposal {
					expected += "/proposed"
				}
				actual := c.ActualAction
				if c.ActualType != "" {
					actual += "/" + c.ActualType
				}
				if c.ActualProposal {
					actual += "/proposed"
				}
				status := "ok"
				if !c.Correct {
					status = "MISMATCH"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%.2f\t%dh\t%s\n", c.Name, expected, actual, c.Confidence, c.TTLHours, status)
			}
			w.Flush()
			fmt.Fprintf(out, "\n%d/%d correct | false positives: %d | false negatives: %d | durable: %d/%d | proposed: %d/%d | skipped: %d/%d | avg confidence: %.2f\n",
				result.Correct, result.Total, result.FalsePositives, result.FalseNegatives,
				result.DurableCorrect, result.DurableTotal, result.ProposedCorrect, result.ProposedTotal,
				result.SkippedCorrect, result.SkippedTotal, result.AverageConfidence)
			if failures := result.EvalFailures(); failures != "" {
				return fmt.Errorf("%s", failures)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&manifestPath, "manifest", "", "path to .mira/agent.yaml (defaults to the project manifest when present)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "emit machine-readable JSON")
	return cmd
}
