package main

import (
	"encoding/json"
	"fmt"

	"github.com/microsoft/waza/internal/harbor"
	"github.com/spf13/cobra"
)

func newHarborGradeCommand() *cobra.Command {
	var workspace, reward string
	cmd := &cobra.Command{
		Use: "harbor <waza-export.json>", Short: "Run an exported Harbor task's filesystem verifier",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return harbor.Verify(cmd.Context(), args[0], workspace, reward)
		},
	}
	cmd.Flags().StringVar(&workspace, "workspace", "/app", "Task workspace")
	cmd.Flags().StringVar(&reward, "reward", "/logs/verifier/reward.json", "Labeled Harbor reward JSON destination")
	return cmd
}

func printHarborWarnings(cmd *cobra.Command, data []byte) error {
	var meta harbor.Metadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return err
	}
	for _, deferred := range meta.DeferredGraders {
		if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: task %s: deferred grader %v: %s\n", meta.TaskID, deferred.Grader["name"], deferred.Reason); err != nil {
			return err
		}
	}
	if len(meta.Graders) == 0 {
		_, err := fmt.Fprintf(cmd.ErrOrStderr(), "warning: task %s has no filesystem graders; aggregate reward will be 0 until host-side grading\n", meta.TaskID)
		return err
	}
	return nil
}
