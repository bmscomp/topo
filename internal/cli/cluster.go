package cli

import (
	"github.com/spf13/cobra"

	"github.com/bmscomp/kubectl-topo/internal/render"
)

func (o *root) clusterCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "cluster",
		Short: "Show nodes, namespaces and the app count per namespace",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, format, err := o.current(cmd)
			if err != nil {
				return err
			}
			return render.Render(o.streams.Out, s, format)
		},
	}
}
