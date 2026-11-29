// Package cli wires the kubectl-topo cobra commands.
package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"k8s.io/cli-runtime/pkg/genericiooptions"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/render"
	"github.com/bmscomp/topo/internal/topo"
	"github.com/bmscomp/topo/internal/watermark"
)

// ErrNotIso is what compare returns when the two sides are not iso; main exits 1 on it.
var ErrNotIso = errors.New("not iso")

// ErrFindings is what check returns when it finds a defect; main exits 1 on it.
var ErrFindings = errors.New("findings")

// ErrNotVerified is what verify returns when a file is unsigned or modified; main exits 1 on it.
var ErrNotVerified = errors.New("not verified")

type root struct {
	streams    genericiooptions.IOStreams
	flags      *genericclioptions.ConfigFlags
	newClient  func(context string) (kubernetes.Interface, error)
	newDynamic func(context string) (dynamic.Interface, error) // nil: custom resources are not read
	configPath string
	output     string
}

// NewRoot builds the kubectl-topo command. newClient makes the clientset of a kube context
// ("" is the current one) and newDynamic its dynamic client, for custom resources. A nil
// newClient builds both from the kubeconfig flags, whatever newDynamic is; with a newClient,
// a nil newDynamic reads no custom resources.
func NewRoot(streams genericiooptions.IOStreams, newClient func(context string) (kubernetes.Interface, error), newDynamic func(context string) (dynamic.Interface, error)) *cobra.Command {
	o := &root{streams: streams, flags: genericclioptions.NewConfigFlags(false), newClient: newClient, newDynamic: newDynamic}
	if o.newClient == nil {
		config := func(name string) (*rest.Config, error) {
			*o.flags.Context = name // compare reads two contexts through the same flags
			return o.flags.ToRESTConfig()
		}
		o.newClient = func(name string) (kubernetes.Interface, error) {
			cfg, err := config(name)
			if err != nil {
				return nil, err
			}
			return kubernetes.NewForConfig(cfg)
		}
		o.newDynamic = func(name string) (dynamic.Interface, error) {
			cfg, err := config(name)
			if err != nil {
				return nil, err
			}
			return dynamic.NewForConfig(cfg)
		}
	}
	cmd := &cobra.Command{
		Use:           "kubectl-topo",
		Short:         "Show the topology of a cluster and its apps, and compare two clusters",
		Annotations:   map[string]string{cobra.CommandDisplayNameAnnotation: "kubectl topo"},
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.SetOut(streams.Out)
	cmd.SetErr(streams.ErrOut)
	o.flags.AddFlags(cmd.PersistentFlags())
	cmd.PersistentFlags().StringVarP(&o.output, "output", "o", "", "output format: table|tree|json|yaml|mermaid|dot (default: the config's output, else table)")
	cmd.PersistentFlags().StringVar(&o.configPath, "config", "", "config file (default $XDG_CONFIG_HOME/kubectl-topo/config.yaml)")
	cmd.Flags().Bool("version", false, "version for kubectl topo") // cobra's default takes -v, kubectl's verbosity habit
	cmd.AddCommand(o.clusterCmd(), o.appsCmd(), o.appCmd(), o.snapshotCmd(), o.compareCmd(), o.checkCmd(), o.verifyCmd())
	return cmd
}

// render writes v in format to stdout, watermarked unless stdout is a terminal,
// where trailing whitespace could wrap into a visible blank line.
func (o *root) render(v any, format string) error {
	if f, ok := o.streams.Out.(*os.File); ok {
		if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
			return render.Render(f, v, format)
		}
	}
	var b bytes.Buffer
	if err := render.Render(&b, v, format); err != nil {
		return err
	}
	_, err := o.streams.Out.Write(watermark.Sign(b.Bytes()))
	return err
}

// load reads the config and returns it with the output format: -o, else the config's.
func (o *root) load() (config.Config, string, error) {
	cfg, err := config.Load(o.configPath)
	return cfg, cmp.Or(o.output, cfg.Output), err
}

// current loads the config and the Snapshot of the --context cluster.
func (o *root) current(cmd *cobra.Command) (model.Snapshot, string, error) {
	cfg, format, err := o.load()
	if err != nil {
		return model.Snapshot{}, "", err
	}
	s, err := o.snapshot(cmd.Context(), cfg, *o.flags.Context)
	return s, format, err
}

// snapshot collects the cluster of kube context name and builds its Snapshot;
// forbidden kinds are warned about on stderr and kept in Snapshot.Warnings.
func (o *root) snapshot(ctx context.Context, cfg config.Config, name string) (model.Snapshot, error) {
	cs, err := o.newClient(name)
	if err != nil {
		return model.Snapshot{}, err
	}
	var dyn dynamic.Interface
	if o.newDynamic != nil {
		if dyn, err = o.newDynamic(name); err != nil {
			return model.Snapshot{}, err
		}
	}
	r, warnings, err := collect.Collect(ctx, cs, dyn, *o.flags.Namespace)
	if err != nil {
		return model.Snapshot{}, err
	}
	if *o.flags.Namespace != "" {
		cfg.ExcludeNamespaces = nil // -n kube-system asks for that namespace, excluded or not
	}
	for _, w := range warnings {
		fmt.Fprintln(o.streams.ErrOut, "Warning:", w)
	}
	if name == "" { // the current context: name it from the kubeconfig
		raw, err := o.flags.ToRawKubeConfigLoader().RawConfig()
		if err != nil {
			return model.Snapshot{}, err
		}
		name = raw.CurrentContext
	}
	r.Context = name
	s := topo.Build(r, cfg)
	s.Warnings = append(s.Warnings, warnings...) // keeps Build's [] when there are none
	return s, nil
}
