package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/bmscomp/topo/internal/compare"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
	"github.com/bmscomp/topo/internal/watermark"
)

func (o *root) compareCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "compare A B",
		Short: "Compare two clusters, each a kube context name or a snapshot file; exit 1 when not iso",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, format, err := o.load()
			if err != nil {
				return err
			}
			var sides [2]model.Snapshot
			for i, arg := range args {
				if sides[i], err = o.side(cmd.Context(), cfg, arg); err != nil {
					return fmt.Errorf("%s: %w", arg, err)
				}
			}
			if a, b := sides[0].SchemaVersion, sides[1].SchemaVersion; a != b {
				fmt.Fprintf(o.streams.ErrOut, "Warning: %s and %s were written by different kubectl-topo versions (snapshot schema %d and %d): some gaps may come from topo changes, not the clusters\n",
					args[0], args[1], a, b)
			}
			opts := cfg.Compare
			for name, p := range map[string]*bool{"ignore-tags": &opts.IgnoreTags, "ignore-replicas": &opts.IgnoreReplicas, "match-by-name": &opts.MatchByName} {
				if cmd.Flags().Changed(name) {
					*p, _ = cmd.Flags().GetBool(name)
				}
			}
			r := compare.Diff(sides[0], sides[1], opts)
			if err := o.render(r, format); err != nil {
				return err
			}
			if !r.Iso {
				return ErrNotIso
			}
			return nil
		},
	}
	cmd.Flags().Bool("ignore-tags", false, "compare images by repository only")
	cmd.Flags().Bool("ignore-replicas", false, "do not compare replicas")
	cmd.Flags().Bool("match-by-name", false, "match apps by name, ignoring their namespace")
	return cmd
}

// side reads arg as a snapshot JSON file when that file exists, else collects the kube context it names;
// a missing arg that looks like a path (a separator or .json) and names no kube context is an error.
func (o *root) side(ctx context.Context, cfg config.Config, arg string) (model.Snapshot, error) {
	if _, err := os.Stat(arg); err != nil {
		if strings.ContainsAny(arg, "/"+string(os.PathSeparator)) || strings.HasSuffix(arg, ".json") {
			// EKS names its contexts arn:...:cluster/NAME, so a path-like name may still be a context
			if raw, err := o.flags.ToRawKubeConfigLoader().RawConfig(); err == nil && raw.Contexts[arg] == nil {
				return model.Snapshot{}, errors.New("snapshot file does not exist")
			}
		}
		return o.snapshot(ctx, cfg, arg)
	}
	b, err := os.ReadFile(arg)
	if err != nil {
		return model.Snapshot{}, err
	}
	// a file without a watermark still loads: snapshots from older topo versions, or stripped by an editor
	if err := watermark.Verify(b); errors.Is(err, watermark.ErrModified) {
		return model.Snapshot{}, err
	}
	// strict decode: an app or compare JSON, or any other object, must not load as an empty Snapshot;
	// a snapshot from a newer topo decodes leniently instead, its new fields ignored
	var head struct {
		SchemaVersion int `json:"schemaVersion"`
	}
	_ = json.Unmarshal(b, &head) // a malformed file fails the decode below
	var s model.Snapshot
	dec := json.NewDecoder(bytes.NewReader(b))
	if head.SchemaVersion <= model.SchemaVersion {
		dec.DisallowUnknownFields()
	} else {
		fmt.Fprintf(o.streams.ErrOut, "Warning: %s was written by a newer kubectl-topo (snapshot schema %d, this one reads %d): fields it does not know are ignored\n",
			arg, head.SchemaVersion, model.SchemaVersion)
	}
	if err := dec.Decode(&s); err != nil {
		return model.Snapshot{}, fmt.Errorf("not a snapshot file: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return model.Snapshot{}, errors.New("not a snapshot file: trailing data after the JSON object")
	}
	if s.Cluster.Version == "" && len(s.Apps) == 0 {
		return model.Snapshot{}, errors.New("not a snapshot file: no cluster version and no apps")
	}
	if ns := *o.flags.Namespace; ns != "" { // -n cuts a file to that namespace, as it does a live context
		s.Apps = slices.DeleteFunc(s.Apps, func(a model.App) bool { return a.Namespace != ns })
		s.Cluster.Namespaces = slices.DeleteFunc(s.Cluster.Namespaces, func(n string) bool { return n != ns })
	}
	return s, nil
}
