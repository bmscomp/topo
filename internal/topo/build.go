package topo

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/bmscomp/topo/internal/collect"
	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
)

// Build turns collected resources into a Snapshot: apps sorted by namespace and name,
// components by Key, each with edges, roles and pattern.
func Build(r collect.Resources, cfg config.Config) model.Snapshot {
	// every list non-nil, so -o json/yaml print [] rather than null
	s := model.Snapshot{
		SchemaVersion: model.SchemaVersion,
		Cluster:       model.ClusterInfo{Context: r.Context, Version: r.Version, Nodes: []model.Node{}, Namespaces: []string{}},
		Apps:          []model.App{},
		Warnings:      []string{},
	}
	for _, n := range r.Nodes {
		s.Cluster.Nodes = append(s.Cluster.Nodes, node(n))
	}
	for _, ns := range r.Namespaces {
		s.Cluster.Namespaces = append(s.Cluster.Namespaces, ns.Name)
	}
	// default/kubernetes is the API server on every cluster, not an app or a call target
	r.Services = slices.DeleteFunc(slices.Clone(r.Services), func(s corev1.Service) bool {
		return s.Namespace == "default" && s.Name == "kubernetes"
	})
	apps := GroupApps(r, cfg)
	owner := owners(slices.Collect(maps.Values(apps))...)
	for _, e := range edges(owner, r, cfg) {
		owner[e.From].Edges = append(owner[e.From].Edges, e)
	}
	for _, app := range apps {
		ClassifyRoles(app, cfg)
		app.Pattern = Pattern(*app)
		slices.SortFunc(app.Components, func(a, b model.Component) int { return cmp.Compare(a.Key(), b.Key()) })
		s.Apps = append(s.Apps, *app)
	}
	slices.SortFunc(s.Apps, func(a, b model.App) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	return s
}

func node(n corev1.Node) model.Node {
	var roles []string
	for k := range n.Labels {
		if role, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok {
			roles = append(roles, role)
		}
	}
	slices.Sort(roles)
	return model.Node{
		Name:           n.Name,
		Role:           strings.Join(roles, ","),
		Arch:           n.Labels["kubernetes.io/arch"],
		OS:             n.Labels["kubernetes.io/os"],
		KubeletVersion: n.Status.NodeInfo.KubeletVersion,
		Ready: slices.ContainsFunc(n.Status.Conditions, func(c corev1.NodeCondition) bool {
			return c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue
		}),
	}
}
