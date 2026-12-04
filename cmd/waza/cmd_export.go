package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/microsoft/waza/internal/harbor"
	"github.com/spf13/cobra"
)

func newExportCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "export", Short: "Export evals to external evaluation frameworks"}
	var opts harbor.Options
	child := &cobra.Command{
		Use: "harbor <eval.yaml>", Short: "Compile an eval into a self-contained Harbor dataset",
		Long: `Export single-turn eval tasks, fixtures and skills to Harbor.
Filesystem graders run inside the task; trajectory graders are deferred with
warnings and preserved for host-side import. Text and JSON-schema graders need
--output-file to read an artifact rather than the unavailable final agent message.
The verifier must be a static Linux waza binary from this revision; on Linux
the current executable is used by default. Cross-compile with CGO_ENABLED=0
and -tags copilot_no_inprocess, as in the repository's standard CLI build.
Custom program dependencies must be available in the generated image.
Unsupported execution features fail explicitly; existing output is never replaced.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.VerifierBinary == "" {
				var err error
				opts.VerifierBinary, err = os.Executable()
				if err != nil {
					return err
				}
			}
			meta, err := harbor.Export(args[0], opts)
			if err != nil {
				return err
			}
			for _, task := range meta.Tasks {
				data, err := os.ReadFile(filepath.Join(opts.OutDir, task, harbor.MetadataFile))
				if err != nil {
					return err
				}
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Exported %s\n", task); err != nil {
					return err
				}
				if err := printHarborWarnings(cmd, data); err != nil {
					return err
				}
			}
			return nil
		},
	}
	child.Flags().StringVar(&opts.OutDir, "out", "", "New dataset directory (must not exist)")
	child.Flags().StringVar(&opts.ContextDir, "context-dir", "", "Fixtures directory (default: task context_dir or eval-adjacent fixtures/)")
	child.Flags().StringVar(&opts.VerifierBinary, "verifier-binary", "", "Static Linux waza executable from this revision (default: current executable)")
	child.Flags().StringVar(&opts.OutputFile, "output-file", "", "Workspace-relative artifact for text/JSON-schema grading")
	child.Flags().StringVar(&opts.SolutionsDir, "solutions-dir", "", "Reference solutions: <directory>/<task-id>/solve.sh and supporting files")
	child.Flags().BoolVar(&opts.FilesystemPrograms, "filesystem-programs", false, "Opt program graders into filesystem-only verification without actor transcript context")
	_ = child.MarkFlagRequired("out")
	cmd.AddCommand(child)
	return cmd
}
