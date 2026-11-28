package cli

import (
	"github.com/spf13/cobra"

	"github.com/bmscomp/kubectl-topo/internal/render"
)

func (o *root) appsCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "apps",
		Short: "List the apps with their pattern, components, entrypoints and images",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if all {
				*o.flags.Namespace = ""
			}
			s, format, err := o.current(cmd)
			if err != nil {
				return err
			}
			return render.Render(o.streams.Out, s.Apps, format)
		},
	}
	cmd.Flags().BoolVarP(&all, "all-namespaces", "A", false, "list the apps of all namespaces, the default unless -n is given")
	return cmd
}
