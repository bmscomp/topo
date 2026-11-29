// Package check finds defects a Snapshot already shows: edges to objects that do not exist,
// Services that select nothing or route to ports their pods do not declare, and images on :latest.
package check

import (
	"cmp"
	"slices"
	"strings"

	"github.com/bmscomp/topo/internal/model"
)

// Finding is one defect; Object is "Kind/name" inside App ("namespace/name").
type Finding struct {
	Rule   string `json:"rule"`
	App    string `json:"app"`
	Object string `json:"object"`
	Detail string `json:"detail"`
}

// Run returns the findings of s sorted by app, object and rule; [] when there are none.
// shortcut: a kind skipped for lack of RBAC (see s.Warnings) makes Services look unselected,
// and a Service on a per-pod operator label (strimzi.io/pod-name) gets no selects edge; add a
// way to silence a finding when that noise matters.
func Run(s model.Snapshot) []Finding {
	out := []Finding{}
	for _, a := range s.Apps {
		app := a.Namespace + "/" + a.Name
		add := func(rule, key, detail string) {
			kind, rest, _ := strings.Cut(key, "/")
			_, name, _ := strings.Cut(rest, "/")
			out = append(out, Finding{Rule: rule, App: app, Object: kind + "/" + name, Detail: detail})
		}
		selects := map[string]bool{} // Service key → selects at least one workload
		for _, e := range a.Edges {
			if e.Dangling {
				add("dangling-edge", e.From, string(e.Type)+" to "+e.To+", which does not exist")
			}
			if e.Type == model.EdgeSelects {
				selects[e.From] = true
			}
			for _, p := range e.ClosedPorts {
				add("service-port-closed", e.From, "targetPort "+p+" is not a container port of "+e.To)
			}
		}
		for _, c := range a.Components {
			// a Service without a selector is RoleExternal: it selects nothing by design
			if c.Kind == "Service" && c.Role != model.RoleExternal && !selects[c.Key()] {
				add("service-selects-nothing", c.Key(), "its selector matches no workload")
			}
			for _, ref := range c.Images {
				if img := model.NormalizeImage(ref); img.Digest == "" && img.Tag == "latest" {
					add("image-latest", c.Key(), img.String())
				}
			}
		}
	}
	slices.SortFunc(out, func(x, y Finding) int {
		return cmp.Or(cmp.Compare(x.App, y.App), cmp.Compare(x.Object, y.Object), cmp.Compare(x.Rule, y.Rule), cmp.Compare(x.Detail, y.Detail))
	})
	return out
}
