package topo

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/bmscomp/kubectl-topo/internal/collect"
	"github.com/bmscomp/kubectl-topo/internal/config"
	"github.com/bmscomp/kubectl-topo/internal/model"
)

// Edges returns the interactions that start at a component of app,
// sorted by From, To, Type and deduplicated.
func Edges(app *model.App, r collect.Resources, cfg config.Config) []model.Edge {
	in := map[string]bool{}
	for _, c := range app.Components {
		in[c.Key()] = true
	}
	var out []model.Edge
	add := func(from, to string, t model.EdgeType) {
		out = append(out, model.Edge{From: from, To: to, Type: t, Inferred: t == model.EdgeCalls})
	}
	ws := workloads(r)

	for _, ing := range r.Ingresses {
		if from := "Ingress/" + ing.Namespace + "/" + ing.Name; in[from] {
			for _, svc := range ingressServices(ing) {
				add(from, "Service/"+ing.Namespace+"/"+svc, model.EdgeRoutes)
			}
		}
	}
	for _, s := range r.Services {
		if from := "Service/" + s.Namespace + "/" + s.Name; in[from] {
			for _, w := range ws {
				if w.selects(s.Namespace, s.Spec.Selector) {
					add(from, w.key(), model.EdgeSelects)
				}
			}
		}
	}
	for _, h := range r.HPAs {
		if from := "HorizontalPodAutoscaler/" + h.Namespace + "/" + h.Name; in[from] {
			ref := h.Spec.ScaleTargetRef
			add(from, ref.Kind+"/"+h.Namespace+"/"+ref.Name, model.EdgeScales)
		}
	}
	for _, w := range ws {
		if !in[w.key()] {
			continue
		}
		for _, c := range w.refs() {
			add(w.key(), c.Key(), model.EdgeMounts)
		}
		if !cfg.InferCalls {
			continue
		}
		var texts []string
		for _, ct := range slices.Concat(w.template.Spec.InitContainers, w.template.Spec.Containers) {
			texts = append(texts, ct.Args...)
			for _, e := range ct.Env {
				texts = append(texts, e.Value)
			}
		}
		for _, s := range r.Services {
			if w.selects(s.Namespace, s.Spec.Selector) {
				continue // a workload naming its own Service (OTEL_SERVICE_NAME=api) is not a call
			}
			if slices.ContainsFunc(texts, func(t string) bool { return refersTo(t, w.Namespace, s.Name, s.Namespace) }) {
				add(w.key(), "Service/"+s.Namespace+"/"+s.Name, model.EdgeCalls)
			}
		}
	}

	podsIn := func(ns string, ls *metav1.LabelSelector) []string {
		sel, err := metav1.LabelSelectorAsSelector(ls)
		if err != nil {
			return nil
		}
		var keys []string
		for _, w := range ws {
			if w.Namespace == ns && sel.Matches(labels.Set(w.template.Labels)) {
				keys = append(keys, w.key())
			}
		}
		return keys
	}
	for _, np := range r.NetworkPolicies {
		if np.Namespace != app.Namespace {
			continue // peers are same-namespace and every source is in app.Namespace, so a foreign policy adds nothing
		}
		dsts := podsIn(np.Namespace, &np.Spec.PodSelector)
		for _, rule := range np.Spec.Ingress {
			for _, peer := range rule.From {
				// shortcut: only same-namespace podSelector peers; namespaceSelector and ipBlock peers are skipped, match namespace labels if cross-namespace policies matter.
				if peer.PodSelector == nil || peer.NamespaceSelector != nil {
					continue
				}
				for _, src := range podsIn(np.Namespace, peer.PodSelector) {
					if in[src] {
						for _, dst := range dsts {
							add(src, dst, model.EdgeAllows)
						}
					}
				}
			}
		}
	}

	slices.SortFunc(out, func(a, b model.Edge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Type, b.Type))
	})
	return slices.Compact(out)
}

// refersTo reports whether text names Service name in namespace ns as a whole host token
// (name, name.ns, name.ns.svc[.cluster.local], with optional scheme:// or :port),
// seen from namespace from: a bare name only resolves inside its own namespace.
func refersTo(text, from, name, ns string) bool {
	if !strings.Contains(text, name) {
		return false // cheap check first: compiling a regexp per workload × Service is slow on big clusters
	}
	nsPart := `(\.` + regexp.QuoteMeta(ns) + `(\.svc(\.cluster\.local)?)?)`
	if ns == from {
		nsPart += "?"
	}
	return regexp.MustCompile(`(^|[/@:=\s])` + regexp.QuoteMeta(name) + nsPart + `([:/\s]|$)`).MatchString(text)
}
