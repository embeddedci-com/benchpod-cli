package main

import (
	"bytes"
	"fmt"
	"io"
	"os"

	"github.com/spf13/cobra"

	"github.com/embeddedci-com/benchpod-cli/internal/seq"
)

func newSeqShowCmd(g *globalFlags) *cobra.Command {
	var jsonOut bool
	cmd := &cobra.Command{
		Use:   "show FILE.seq.json.gz",
		Short: "Print a saved sequence run, like `seq run` prints a live one (offline)",
		Long: "Read a run the Python SDK saved (SequenceResult.save(), or the seq/<n>-<name>.seq.json.gz files\n" +
			"of a pytest run folder) and print it the way `seq run` printed it: the steps table, the tasks,\n" +
			"monitors and safe state, the faults with their file lines, the checks, and the verdict. It reads\n" +
			"the file only: no pod, no connection, no login. --json prints the saved document as it is.\n\n" +
			"The exit code is 0 for any readable file, whatever the run's verdict: this is a viewer. Use\n" +
			"--json and a JSON tool to test a field in a script.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			out, closeOut, err := resolveOutput(g.outputFilename)
			if err != nil {
				return fmt.Errorf("seq show: open output: %w", err)
			}
			defer closeOut()
			return runSeqShow(args[0], jsonOut, out)
		},
	}
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print the saved document (decompressed) as JSON, unchanged")
	return cmd
}

func runSeqShow(path string, jsonOut bool, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("seq show: %w", err)
	}
	defer f.Close()
	run, err := seq.ReadSaved(f)
	if err != nil {
		return fmt.Errorf("seq show: %s: %w", path, err)
	}
	if jsonOut {
		fmt.Fprintln(out, string(bytes.TrimSpace(run.Doc)))
		return nil
	}
	file := run.File
	if file == "" {
		file = path
	}
	run.Result.Render(out, file, run.Where(), false)
	// The file says what the SDK's fault policy made of the run; the table above judged it by the
	// default policy. Say so when the two differ (a project that turned a fault into a warning).
	if v, _ := run.Result.Verdict(); run.Verdict != "" && run.Verdict != v {
		line := "recorded verdict: " + run.Verdict
		if run.VerdictReason != "" {
			line += " (" + run.VerdictReason + ")"
		}
		fmt.Fprintln(out, line)
	}
	if run.Attempts > 0 {
		fmt.Fprintf(out, "retried: %s earlier are in the file (see --json)\n", plural(run.Attempts, "attempt", "attempts"))
	}
	return nil
}
