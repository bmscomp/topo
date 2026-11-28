package topo

import (
	"regexp"
	"slices"

	"github.com/bmscomp/kubectl-topo/internal/config"
	"github.com/bmscomp/kubectl-topo/internal/model"
)

func isWorkload(kind string) bool {
	switch kind {
	case "Deployment", "StatefulSet", "DaemonSet", "CronJob", "Job":
		return true
	}
	return false
}

// ClassifyRoles sets every component's Role and the Exposure of Services and workloads.
// app.Edges must already be set: exposure and Service selection are read from them.
func ClassifyRoles(app *model.App, cfg config.Config) {
	res := map[model.Role][]*regexp.Regexp{}
	for role, ps := range cfg.RolePatterns {
		for _, p := range ps {
			res[role] = append(res[role], regexp.MustCompile(p)) // config.Load rejects invalid patterns
		}
	}
	matches := func(c model.Component, role model.Role) bool {
		return slices.ContainsFunc(res[role], func(re *regexp.Regexp) bool { return slices.ContainsFunc(c.Images, re.MatchString) })
	}

	routed := map[string]bool{}         // Service keys an Ingress routes to
	selectedBy := map[string][]string{} // workload key → Services selecting it
	selecting := map[string]bool{}      // Services with a selects edge
	for _, e := range app.Edges {
		switch e.Type {
		case model.EdgeRoutes:
			routed[e.To] = true
		case model.EdgeSelects:
			selectedBy[e.To] = append(selectedBy[e.To], e.From)
			selecting[e.From] = true
		}
	}
	exposure := map[string]string{} // Service key → exposure; LoadBalancer/NodePort come from GroupApps
	for i := range app.Components {
		if c := &app.Components[i]; c.Kind == "Service" {
			if c.Exposure == "" && routed[c.Key()] {
				c.Exposure = "ingress"
			}
			exposure[c.Key()] = c.Exposure
		}
	}

	for i := range app.Components {
		c := &app.Components[i]
		switch {
		case isWorkload(c.Kind):
			for _, s := range selectedBy[c.Key()] {
				if exposure[s] != "" {
					c.Exposure = exposure[s]
					break
				}
			}
			switch {
			case matches(*c, model.RoleDatabase):
				c.Role = model.RoleDatabase
			case matches(*c, model.RoleCache):
				c.Role = model.RoleCache
			case matches(*c, model.RoleQueue):
				c.Role = model.RoleQueue
			case c.Exposure != "" && matches(*c, model.RoleFrontend):
				c.Role = model.RoleFrontend
			case c.Exposure != "":
				c.Role = model.RoleEntrypoint
			case c.Kind == "CronJob" || c.Kind == "Job":
				c.Role = model.RoleJob
			case len(selectedBy[c.Key()]) == 0:
				c.Role = model.RoleWorker
			default:
				c.Role = model.RoleBackend
			}
		case c.Kind == "Service" && !selecting[c.Key()]:
			// No selects edge: no selector (ExternalName, manual Endpoints) or backends we do not list.
			c.Role = model.RoleExternal
		case c.Kind == "ConfigMap" || c.Kind == "Secret":
			c.Role = model.RoleConfig
		case c.Kind == "PersistentVolumeClaim":
			c.Role = model.RoleStorage
		}
	}
}

// Pattern infers the app's architecture from its workload roles and edges.
func Pattern(app model.App) string {
	roles := map[string]model.Role{} // workload key → role
	count := map[model.Role]int{}
	for _, c := range app.Components {
		if isWorkload(c.Kind) {
			roles[c.Key()] = c.Role
			count[c.Role]++
		}
	}
	tier := func(r model.Role) bool { return r == model.RoleBackend || r == model.RoleEntrypoint }
	// callsBetween counts calls edges from a backend/entrypoint workload to a Service selecting another one.
	callsBetween := func() int {
		selects := map[string][]string{} // Service key → workloads it selects
		for _, e := range app.Edges {
			if e.Type == model.EdgeSelects {
				selects[e.From] = append(selects[e.From], e.To)
			}
		}
		n := 0
		for _, e := range app.Edges {
			if e.Type == model.EdgeCalls && tier(roles[e.From]) &&
				slices.ContainsFunc(selects[e.To], func(w string) bool { return tier(roles[w]) }) {
				n++
			}
		}
		return n
	}
	switch {
	case len(roles) == 1:
		return "monolith"
	case count[model.RoleQueue] > 0 && count[model.RoleWorker] > 0:
		return "event-driven"
	case count[model.RoleBackend]+count[model.RoleEntrypoint] >= 4 && callsBetween() >= 3:
		return "microservices"
	case count[model.RoleEntrypoint]+count[model.RoleFrontend] > 0 && count[model.RoleBackend] > 0 && count[model.RoleDatabase] > 0:
		return "n-tier"
	}
	return "custom"
}
