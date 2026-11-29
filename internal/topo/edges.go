package topo

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
)

// Edges returns the interactions that start at a component of app,
// sorted by From, To, Type and deduplicated.
func Edges(app *model.App, r collect.Resources, cfg config.Config) []model.Edge {
	return edges(owners(app), r, cfg)
}

// owners maps each component Key to the app holding it.
func owners(apps ...*model.App) map[string]*model.App {
	owner := map[string]*model.App{}
	for _, a := range apps {
		for _, c := range a.Components {
			owner[c.Key()] = a
		}
	}
	return owner
}

// edges returns the interactions starting at any component in owner, sorted and
// deduplicated, in one pass over the cluster: a pass per app is quadratic.
func edges(owner map[string]*model.App, r collect.Resources, cfg config.Config) []model.Edge {
	in := func(key string) bool { return owner[key] != nil }
	var out []model.Edge
	add := func(from, to string, t model.EdgeType) {
		out = append(out, model.Edge{From: from, To: to, Type: t, Inferred: t == model.EdgeCalls})
	}
	ws := workloads(r)
	byNS := byNamespace(ws)
	svcs := map[string]corev1.Service{} // "ns/name"
	for _, s := range r.Services {
		svcs[s.Namespace+"/"+s.Name] = s
	}

	for _, ing := range r.Ingresses {
		if from := "Ingress/" + ing.Namespace + "/" + ing.Name; in(from) {
			for _, svc := range ingressServices(ing) {
				add(from, "Service/"+ing.Namespace+"/"+svc, model.EdgeRoutes)
				_, ok := svcs[ing.Namespace+"/"+svc]
				out[len(out)-1].Dangling = !ok
			}
		}
	}
	for _, rt := range r.Routes {
		if from := rt.Kind + "/" + rt.Namespace + "/" + rt.Name; in(from) {
			for _, k := range routeServices(rt) {
				add(from, "Service/"+k, model.EdgeRoutes)
				// another namespace's Service may just not be collected (-n), so only the route's own is checked
				_, ok := svcs[k]
				out[len(out)-1].Dangling = !ok && strings.HasPrefix(k, rt.Namespace+"/")
			}
		}
	}
	for _, s := range r.Services {
		if from := "Service/" + s.Namespace + "/" + s.Name; in(from) {
			for _, w := range byNS[s.Namespace] {
				if w.selects(s.Namespace, podSelector(s)) {
					add(from, w.key(), model.EdgeSelects)
					out[len(out)-1].ClosedPorts = closedPorts(s, w)
				}
			}
		}
	}
	for _, h := range r.HPAs {
		if from := "HorizontalPodAutoscaler/" + h.Namespace + "/" + h.Name; in(from) {
			ref := h.Spec.ScaleTargetRef
			to := ref.Kind + "/" + h.Namespace + "/" + ref.Name
			add(from, to, model.EdgeScales)
			out[len(out)-1].Dangling = !slices.ContainsFunc(ws, func(w workload) bool { return w.key() == to })
		}
	}
	for _, w := range ws {
		if !in(w.key()) {
			continue
		}
		for _, c := range w.refs() {
			add(w.key(), c.Key(), model.EdgeMounts)
		}
		if !cfg.InferCalls {
			continue
		}
		var texts [][2]string // {env name, text}; the name is empty for an arg (env names are required)
		for _, ct := range slices.Concat(w.template.Spec.InitContainers, w.template.Spec.Containers) {
			for _, a := range ct.Args {
				texts = append(texts, [2]string{"", a})
			}
			for _, e := range ct.Env {
				texts = append(texts, [2]string{e.Name, e.Value})
			}
		}
		for _, nt := range texts {
			env, t := nt[0], nt[1]
			// a match is a whole host token name[.ns...]: look its Service up instead of trying every Service
			for _, tok := range strings.FieldsFunc(t, func(c rune) bool { return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.') }) {
				name, rest, _ := strings.Cut(tok, ".")
				ns, _, _ := strings.Cut(rest, ".")
				for _, k := range []string{w.Namespace + "/" + name, ns + "/" + name} {
					s, ok := svcs[k]
					// a workload naming its own Service (OTEL_SERVICE_NAME=api) is not a call
					// an env value that is only the name is a call in DB_HOST=postgres, a setting in POSTGRES_DB=kates
					bare := env != "" && strings.TrimSpace(t) == s.Name && !hostEnv.MatchString(strings.ToUpper(env))
					if ok && !bare && !w.selects(s.Namespace, podSelector(s)) && refersTo(t, w.Namespace, s.Name, s.Namespace) {
						add(w.key(), "Service/"+k, model.EdgeCalls)
					}
				}
			}
		}
	}

	podsIn := func(ns string, ls *metav1.LabelSelector) []string {
		sel, err := metav1.LabelSelectorAsSelector(ls)
		if err != nil {
			return nil
		}
		var keys []string
		for _, w := range byNS[ns] {
			if sel.Matches(labels.Set(w.template.Labels)) {
				keys = append(keys, w.key())
			}
		}
		return keys
	}
	// peers is what a policy peer picks: podSelector pods in the policy's own namespace, or (with
	// a namespaceSelector) in every namespace it matches, all their pods when podSelector is unset.
	// An ipBlock peer picks no workload: its CIDRs differ per cluster and would only be compare noise.
	peers := func(ns string, p networkingv1.NetworkPolicyPeer) []string {
		if p.NamespaceSelector == nil {
			if p.PodSelector == nil {
				return nil
			}
			return podsIn(ns, p.PodSelector)
		}
		sel, err := metav1.LabelSelectorAsSelector(p.NamespaceSelector)
		if err != nil {
			return nil
		}
		pods := cmp.Or(p.PodSelector, &metav1.LabelSelector{})
		var keys []string
		for _, n := range r.Namespaces { // shortcut: with -n only that namespace is collected, so peers elsewhere are not seen
			if sel.Matches(labels.Set(n.Labels)) {
				keys = append(keys, podsIn(n.Name, pods)...)
			}
		}
		return keys
	}
	allow := func(srcs, dsts []string) {
		for _, src := range srcs {
			if in(src) {
				for _, dst := range dsts {
					if src != dst { // pods reaching their own peers is not an interaction
						add(src, dst, model.EdgeAllows)
					}
				}
			}
		}
	}
	// a rule with no peers allows everyone: edges from every workload would say nothing, so none
	for _, np := range r.NetworkPolicies {
		selected := podsIn(np.Namespace, &np.Spec.PodSelector)
		for _, rule := range np.Spec.Ingress {
			for _, p := range rule.From {
				allow(peers(np.Namespace, p), selected)
			}
		}
		for _, rule := range np.Spec.Egress {
			for _, p := range rule.To {
				allow(selected, peers(np.Namespace, p))
			}
		}
	}

	slices.SortFunc(out, func(a, b model.Edge) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Type, b.Type))
	})
	return slices.CompactFunc(out, func(a, b model.Edge) bool { return a.From == b.From && a.To == b.To && a.Type == b.Type })
}

// closedPorts returns the target ports of s that w's containers do not declare, by number or by
// name; nil when w declares no port at all, since declaring container ports is optional.
func closedPorts(s corev1.Service, w workload) []string {
	var declared []corev1.ContainerPort
	for _, ct := range slices.Concat(w.template.Spec.Containers, w.template.Spec.InitContainers) { // native sidecars are init containers
		declared = append(declared, ct.Ports...)
	}
	if len(declared) == 0 {
		return nil
	}
	var closed []string
	for _, p := range s.Spec.Ports {
		t := p.TargetPort
		if t.Type == intstr.Int && t.IntVal == 0 {
			t = intstr.FromInt32(p.Port) // unset: the API server defaults it to the Service port
		}
		open := slices.ContainsFunc(declared, func(c corev1.ContainerPort) bool {
			return t.Type == intstr.String && c.Name == t.StrVal || t.Type == intstr.Int && c.ContainerPort == t.IntVal
		})
		if !open && !slices.Contains(closed, t.String()) {
			closed = append(closed, t.String())
		}
	}
	return closed
}

// hostEnv matches env var names whose value is a host, so a value that is only a Service name is a call.
// shortcut: substring match, so SECURITY_* passes via URI; match whole _-separated words if that misfires.
var hostEnv = regexp.MustCompile(`HOST|ADDR|URL|URI|ENDPOINT|SERVER|BROKER|BOOTSTRAP`)

// refersTo reports whether text names Service name in namespace ns as a whole host token
// (name, name.ns, name.ns.svc[.cluster.local], after start, //, @, =, a comma, a quote or
// a space, before :port, /, a comma, a quote, a space or the end), seen from namespace
// from: a bare name only resolves inside its own namespace. A URL path (/api/) or scheme
// (redis://) is not a host.
func refersTo(text, from, name, ns string) bool {
	nsPart := `(\.` + regexp.QuoteMeta(ns) + `(\.svc(\.cluster\.local)?)?)`
	if ns == from {
		nsPart += "?"
	}
	return regexp.MustCompile(`(^|//|[@=,"'\s])` + regexp.QuoteMeta(name) + nsPart + `(:\d|[/,"'\s]|$)`).MatchString(text)
}
