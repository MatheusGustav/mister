package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"

	"github.com/spf13/cobra"

	"github.com/MatheusGustav/mister/internal/browser"
)

const browserWorkerCommand = "screenshot-worker"

// newBrowserWorkerCommand is the process the browser runs in, started by the
// Mister itself. It takes the screenshots asked on stdin and answers on stdout.
func newBrowserWorkerCommand() *cobra.Command {
	var raw string
	cmd := &cobra.Command{
		Use:    browserWorkerCommand,
		Short:  "Processo do navegador, aberto pelo próprio Mister",
		Hidden: true,
		Args:   noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var cfg browser.WorkerConfig
			if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
				return fmt.Errorf("lendo a configuração do processo do navegador: %w", err)
			}
			return browser.Serve(cmd.Context(), cfg, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&raw, "config", "{}", "configuração em JSON")
	return cmd
}

// browserWorker returns the command that starts the browser's worker: this
// same binary, with the hidden subcommand.
func browserWorker(cfg browser.WorkerConfig) (func() *exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("descobrindo o executável do Mister: %w", err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	return func() *exec.Cmd {
		return exec.Command(self, browserWorkerCommand, "--config", string(raw))
	}, nil
}
