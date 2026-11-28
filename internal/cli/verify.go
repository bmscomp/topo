package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/bmscomp/topo/internal/watermark"
)

func (o *root) verifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "verify FILE...",
		Short: "Check that report files are unchanged since kubectl topo wrote them; exit 1 when one is not",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			failed := false
			for _, path := range args {
				b, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				status := "unchanged since kubectl-topo wrote it"
				if err := watermark.Verify(b); err != nil {
					status, failed = err.Error(), true
				}
				fmt.Fprintf(o.streams.Out, "%s: %s\n", path, status)
			}
			if failed {
				return ErrNotVerified
			}
			return nil
		},
	}
}
