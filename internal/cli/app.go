package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bmscomp/kubectl-topo/internal/model"
	"github.com/bmscomp/kubectl-topo/internal/render"
)

func (o *root) appCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "app NAME",
		Short: "Show one app: components, images, interactions, roles and pattern",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, format, err := o.current(cmd)
			if err != nil {
				return err
			}
			var found []model.App
			var names []string
			for _, a := range s.Apps {
				if a.Name == args[0] {
					found = append(found, a)
				}
				names = append(names, a.Name)
			}
			switch len(found) {
			case 0:
				if len(names) == 0 {
					return fmt.Errorf("app %q not found; there are no apps", args[0])
				}
				slices.Sort(names)
				return fmt.Errorf("app %q not found; available: %s", args[0], strings.Join(slices.Compact(names), ", "))
			case 1:
				return render.Render(o.streams.Out, found[0], format)
			}
			return fmt.Errorf("app %q is in %d namespaces; pick one with -n", args[0], len(found))
		},
	}
}
