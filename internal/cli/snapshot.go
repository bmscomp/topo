package cli

import (
	"github.com/spf13/cobra"

	"github.com/bmscomp/kubectl-topo/internal/render"
)

func (o *root) snapshotCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "snapshot",
		Short: "Write the full Snapshot as JSON, for an offline compare",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, _, err := o.current(cmd)
			if err != nil {
				return err
			}
			return render.Render(o.streams.Out, s, "json") // always JSON: it is what compare reads
		},
	}
}
