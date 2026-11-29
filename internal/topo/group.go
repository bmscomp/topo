// Package topo turns collected resources into apps, components and edges.
package topo

import (
	"cmp"
	"maps"
	"slices"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
)

// workload is any pod-owning resource, flattened to what grouping and edges need.
type workload struct {
	kind string
	metav1.ObjectMeta
	template corev1.PodTemplateSpec
	replicas int32
	claims   []corev1.PersistentVolumeClaim // StatefulSet volumeClaimTemplates
}

func workloads(r collect.Resources) []workload {
	var ws []workload
	for _, d := range r.Deployments {
		ws = append(ws, workload{"Deployment", d.ObjectMeta, d.Spec.Template, replicas(d.Spec.Replicas), nil})
	}
	for _, s := range r.StatefulSets {
		ws = append(ws, workload{"StatefulSet", s.ObjectMeta, s.Spec.Template, replicas(s.Spec.Replicas), s.Spec.VolumeClaimTemplates})
	}
	for _, d := range r.DaemonSets {
		// 0, not status.desiredNumberScheduled: that is the node count and would differ across clusters
		ws = append(ws, workload{"DaemonSet", d.ObjectMeta, d.Spec.Template, 0, nil})
	}
	for _, c := range r.CronJobs {
		ws = append(ws, workload{"CronJob", c.ObjectMeta, c.Spec.JobTemplate.Spec.Template, 0, nil})
	}
	for _, j := range r.Jobs {
		ws = append(ws, workload{"Job", j.ObjectMeta, j.Spec.Template, 0, nil})
	}
	for _, ro := range r.Rollouts { // its pods sit behind ReplicaSets, which are not listed
		ws = append(ws, workload{"Rollout", ro.ObjectMeta, ro.Spec.Template, replicas(ro.Spec.Replicas), nil})
	}
	// one workload per operator resource owning pods, read from its alphabetically first pod, with
	// only the labels all its pods share so a failover (cnpg.io/instanceRole) does not change the graph
	// shortcut: that pod's spec stands for all, so its admission-injected volumes (kube-root-ca.crt)
	// show up and its siblings' per-pod PVCs do not, and a Service on a per-pod label
	// (strimzi.io/pod-name) gets no selects edge, read the owner custom resource if that matters.
	owner := func(p corev1.Pod) string {
		o := metav1.GetControllerOf(&p) // never nil: Pods holds only OperatorOwned ones
		return p.Namespace + "/" + o.Kind + "/" + o.Name
	}
	pods := slices.SortedFunc(slices.Values(r.Pods), func(a, b corev1.Pod) int {
		return cmp.Or(cmp.Compare(owner(a), owner(b)), cmp.Compare(a.Name, b.Name))
	})
	for i, p := range pods {
		if i > 0 && owner(p) == owner(pods[i-1]) {
			ws[len(ws)-1].replicas++
			maps.DeleteFunc(ws[len(ws)-1].template.Labels, func(k, v string) bool { return p.Labels[k] != v })
			continue
		}
		o := metav1.GetControllerOf(&p)
		m := metav1.ObjectMeta{Name: o.Name, Namespace: p.Namespace, Labels: p.Labels, Annotations: p.Annotations}
		ws = append(ws, workload{o.Kind, m, corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: maps.Clone(p.Labels)}, Spec: p.Spec}, 1, nil})
	}
	return ws
}

// byNamespace indexes ws by namespace: a selector or policy only picks pods of its own.
func byNamespace(ws []workload) map[string][]workload {
	m := map[string][]workload{}
	for _, w := range ws {
		m[w.Namespace] = append(m[w.Namespace], w)
	}
	return m
}

// replicas defaults an unset spec.replicas to 1, as the API server does.
func replicas(p *int32) int32 {
	if p == nil {
		return 1
	}
	return *p
}

// key is the workload's Component.Key().
func (w workload) key() string { return w.kind + "/" + w.Namespace + "/" + w.Name }

func (w workload) component() model.Component {
	c := model.Component{Kind: w.kind, Name: w.Name, Namespace: w.Namespace, Replicas: w.replicas}
	// main containers first, the one kubectl.kubernetes.io/default-container names before them:
	// ClassifyRoles reads the role from Images[0]
	cts := slices.Concat(w.template.Spec.Containers, w.template.Spec.InitContainers)
	if name := w.template.Annotations["kubectl.kubernetes.io/default-container"]; name != "" {
		if i := slices.IndexFunc(cts, func(ct corev1.Container) bool { return ct.Name == name }); i > 0 {
			cts = slices.Concat(cts[i:i+1], cts[:i], cts[i+1:])
		}
	}
	for _, ct := range cts {
		if img := model.NormalizeImage(ct.Image).String(); !slices.Contains(c.Images, img) {
			c.Images = append(c.Images, img)
		}
		for _, p := range ct.Ports {
			c.Ports = append(c.Ports, p.ContainerPort)
		}
	}
	return c
}

// refs returns the ConfigMaps, Secrets and PVCs the pod template references.
func (w workload) refs() []model.Component {
	var out []model.Component
	ref := func(kind, name string) {
		if name != "" {
			out = append(out, model.Component{Kind: kind, Name: name, Namespace: w.Namespace})
		}
	}
	spec := w.template.Spec
	for _, v := range spec.Volumes {
		if v.ConfigMap != nil {
			ref("ConfigMap", v.ConfigMap.Name)
		}
		if v.Secret != nil {
			ref("Secret", v.Secret.SecretName)
		}
		if v.PersistentVolumeClaim != nil {
			ref("PersistentVolumeClaim", v.PersistentVolumeClaim.ClaimName)
		}
		if v.Projected != nil {
			for _, s := range v.Projected.Sources {
				if s.ConfigMap != nil {
					ref("ConfigMap", s.ConfigMap.Name)
				}
				if s.Secret != nil {
					ref("Secret", s.Secret.Name)
				}
			}
		}
	}
	for _, ct := range slices.Concat(spec.InitContainers, spec.Containers) {
		for _, e := range ct.EnvFrom {
			if e.ConfigMapRef != nil {
				ref("ConfigMap", e.ConfigMapRef.Name)
			}
			if e.SecretRef != nil {
				ref("Secret", e.SecretRef.Name)
			}
		}
		for _, e := range ct.Env {
			if f := e.ValueFrom; f != nil {
				if f.ConfigMapKeyRef != nil {
					ref("ConfigMap", f.ConfigMapKeyRef.Name)
				}
				if f.SecretKeyRef != nil {
					ref("Secret", f.SecretKeyRef.Name)
				}
			}
		}
	}
	for _, c := range w.claims {
		ref("PersistentVolumeClaim", c.Name)
	}
	return out
}

// selects reports whether the non-empty selector picks w's pods in namespace ns.
// A plain map match, not labels.SelectorFromSet: building a selector per Service×workload pair was half of Build.
func (w workload) selects(ns string, selector map[string]string) bool {
	if len(selector) == 0 || w.Namespace != ns {
		return false
	}
	for k, v := range selector {
		if got, ok := w.template.Labels[k]; !ok || got != v { // a key must be present, even for an empty value
			return false
		}
	}
	return true
}

// podSelector is the Service's pod selector; Kubernetes ignores it on ExternalName Services.
func podSelector(s corev1.Service) map[string]string {
	if s.Spec.Type == corev1.ServiceTypeExternalName {
		return nil
	}
	return s.Spec.Selector
}

// ingressServices returns the Service names an Ingress routes to.
func ingressServices(ing networkingv1.Ingress) []string {
	var names []string
	if b := ing.Spec.DefaultBackend; b != nil && b.Service != nil {
		names = append(names, b.Service.Name)
	}
	for _, rule := range ing.Spec.Rules {
		if rule.HTTP == nil {
			continue
		}
		for _, p := range rule.HTTP.Paths {
			if p.Backend.Service != nil {
				names = append(names, p.Backend.Service.Name)
			}
		}
	}
	return names
}

// routeServices returns the "ns/name" of the Services a Gateway API route sends traffic to;
// backends of another kind (a ServiceImport) are not Services.
func routeServices(rt collect.Route) []string {
	var keys []string
	for _, rule := range rt.Spec.Rules {
		for _, b := range rule.BackendRefs {
			if b.Group == "" && cmp.Or(b.Kind, "Service") == "Service" {
				keys = append(keys, cmp.Or(b.Namespace, rt.Namespace)+"/"+b.Name)
			}
		}
	}
	return keys
}

// appName is the value of the first GroupBy key found (labels before annotations
// for the same key), else "ns:<namespace>" so unlabeled resources are never dropped.
func appName(m metav1.ObjectMeta, keys []string) string {
	for _, k := range keys {
		for _, kv := range []map[string]string{m.Labels, m.Annotations} {
			if v := kv[k]; v != "" {
				return v
			}
		}
	}
	return "ns:" + m.Namespace
}

// GroupApps assigns every workload and its related resources to an app, keyed "ns/appName".
func GroupApps(r collect.Resources, cfg config.Config) map[string]*model.App {
	apps := map[string]*model.App{}
	seen := map[string]bool{}    // "appKey|componentKey"
	owner := map[string]string{} // component Key → app name
	add := func(name string, c model.Component) {
		key := c.Namespace + "/" + name
		if apps[key] == nil {
			apps[key] = &model.App{Name: name, Namespace: c.Namespace, Edges: []model.Edge{}}
		}
		// every component passes here: non-nil lists print [] rather than null in -o json/yaml
		if c.Images == nil {
			c.Images = []string{}
		}
		if c.Ports == nil {
			c.Ports = []int32{}
		}
		if !seen[key+"|"+c.Key()] {
			seen[key+"|"+c.Key()] = true
			apps[key].Components = append(apps[key].Components, c)
		}
		owner[c.Key()] = name
	}
	excluded := func(ns string) bool { return slices.Contains(cfg.ExcludeNamespaces, ns) }

	ws := workloads(r)
	for _, w := range ws {
		if excluded(w.Namespace) {
			continue
		}
		name := appName(w.ObjectMeta, cfg.GroupBy)
		add(name, w.component())
		for _, c := range w.refs() {
			add(name, c)
		}
	}
	byNS := byNamespace(ws)
	routed := map[string]bool{} // "ns/svc" an Ingress routes to, whichever app the Ingress lands in
	for _, ing := range r.Ingresses {
		for _, svc := range ingressServices(ing) {
			routed[ing.Namespace+"/"+svc] = true
		}
	}
	gatewayed := map[string]bool{} // "ns/svc" a Gateway API route sends traffic to
	for _, rt := range r.Routes {
		for _, k := range routeServices(rt) {
			gatewayed[k] = true
		}
	}
	for _, s := range r.Services {
		if excluded(s.Namespace) {
			continue
		}
		name := ""
		for _, w := range byNS[s.Namespace] {
			if w.selects(s.Namespace, podSelector(s)) {
				name = owner[w.key()]
				break
			}
		}
		if name == "" {
			name = appName(s.ObjectMeta, cfg.GroupBy)
		}
		c := model.Component{Kind: "Service", Name: s.Name, Namespace: s.Namespace}
		if t := s.Spec.Type; t == corev1.ServiceTypeLoadBalancer || t == corev1.ServiceTypeNodePort {
			c.Exposure = string(t) // ClassifyRoles carries it to the selected workloads
		} else if routed[s.Namespace+"/"+s.Name] {
			c.Exposure = "ingress"
		} else if gatewayed[s.Namespace+"/"+s.Name] {
			c.Exposure = "gateway"
		}
		if len(podSelector(s)) == 0 {
			c.Role = model.RoleExternal // ExternalName or no selector (manual Endpoints)
		}
		for _, p := range s.Spec.Ports {
			c.Ports = append(c.Ports, p.Port)
		}
		add(name, c)
	}
	for _, ing := range r.Ingresses {
		if excluded(ing.Namespace) {
			continue
		}
		name := ""
		for _, svc := range ingressServices(ing) {
			if name = owner["Service/"+ing.Namespace+"/"+svc]; name != "" {
				break
			}
		}
		if name == "" {
			name = appName(ing.ObjectMeta, cfg.GroupBy)
		}
		add(name, model.Component{Kind: "Ingress", Name: ing.Name, Namespace: ing.Namespace})
	}
	for _, rt := range r.Routes {
		if excluded(rt.Namespace) {
			continue
		}
		name := ""
		for _, k := range routeServices(rt) {
			if name = owner["Service/"+k]; name != "" {
				break
			}
		}
		if name == "" {
			name = appName(rt.ObjectMeta, cfg.GroupBy)
		}
		add(name, model.Component{Kind: rt.Kind, Name: rt.Name, Namespace: rt.Namespace})
	}
	for _, h := range r.HPAs {
		if excluded(h.Namespace) {
			continue
		}
		ref := h.Spec.ScaleTargetRef
		name := owner[ref.Kind+"/"+h.Namespace+"/"+ref.Name]
		if name == "" {
			name = appName(h.ObjectMeta, cfg.GroupBy)
		}
		add(name, model.Component{Kind: "HorizontalPodAutoscaler", Name: h.Name, Namespace: h.Namespace})
	}
	return apps
}
