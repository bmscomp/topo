package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/bmscomp/topo/internal/check"
	"github.com/bmscomp/topo/internal/model"
)

func (o *root) checkCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check [A]",
		Short: "Report edges to missing objects, Services selecting nothing or closed ports, and :latest images; exit 1 on any",
		Long: "Check the --context cluster, or A: a kube context name or a snapshot file, read as compare reads its sides.\n" +
			"Rules: dangling-edge, service-selects-nothing, service-port-closed, image-latest. Exit 0 when clean, 1 on any finding, 2 on error.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var s model.Snapshot
			cfg, format, err := o.load()
			if err == nil && len(args) == 1 {
				if s, err = o.side(cmd.Context(), cfg, args[0]); err != nil {
					err = fmt.Errorf("%s: %w", args[0], err)
				}
			} else if err == nil {
				s, format, err = o.current(cmd)
			}
			if err != nil {
				return err
			}
			f := check.Run(s)
			if err := o.render(f, format); err != nil {
				return err
			}
			if len(f) > 0 {
				return ErrFindings
			}
			return nil
		},
	}
}
