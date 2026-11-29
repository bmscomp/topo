// Package render writes the cluster view, apps, one app or a compare Report
// as table, tree, json, yaml, mermaid or dot.
package render

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"sigs.k8s.io/yaml"

	"github.com/bmscomp/topo/internal/check"
	"github.com/bmscomp/topo/internal/compare"
	"github.com/bmscomp/topo/internal/model"
)

var formats = []string{"table", "tree", "json", "yaml", "mermaid", "dot"}

// Render writes v in format. v is a model.Snapshot (cluster view), a []model.App
// (apps list), a model.App (one app), a compare.Report or []check.Finding (table only, besides json and yaml).
func Render(w io.Writer, v any, format string) error {
	switch format {
	case "json":
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s\n", b)
		return err
	case "yaml":
		b, err := yaml.Marshal(v)
		if err != nil {
			return err
		}
		_, err = w.Write(b)
		return err
	case "table", "tree", "mermaid", "dot":
	default:
		return fmt.Errorf("unknown output format %q, valid formats: %s", format, strings.Join(formats, ", "))
	}
	tw := tabwriter.NewWriter(w, 0, 8, 3, ' ', 0) // lines without tabs (tree, mermaid, dot) pass through
	switch v := v.(type) {
	case model.Snapshot:
		cluster(tw, v, format)
	case []model.App:
		apps(tw, v, format)
	case model.App:
		app(tw, v, format)
	case compare.Report:
		report(tw, v, format)
	case []check.Finding:
		if format != "table" {
			return fmt.Errorf("check writes table, json or yaml, not %s", format)
		}
		if len(v) == 0 {
			fmt.Fprintln(tw, "No findings.")
		} else {
			fmt.Fprintln(tw, "RULE\tAPP\tOBJECT\tDETAIL")
		}
		for _, f := range v {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", f.Rule, f.App, f.Object, f.Detail)
		}
	default:
		return fmt.Errorf("cannot render %T", v)
	}
	return tw.Flush()
}

func cluster(w io.Writer, s model.Snapshot, format string) {
	count := map[string]int{}
	for _, a := range s.Apps {
		count[a.Namespace]++
	}
	// apps' namespaces too: the namespace list may be forbidden or filtered
	nss := slices.Compact(slices.Sorted(slices.Values(slices.AppendSeq(slices.Clone(s.Cluster.Namespaces), maps.Keys(count)))))
	node := func(n model.Node) []any {
		status := "Ready"
		if !n.Ready {
			status = "NotReady"
		}
		return []any{n.Name, dash(n.Role), n.Arch, n.OS, n.KubeletVersion, status}
	}
	switch format {
	case "table":
		fmt.Fprintf(w, "CONTEXT:\t%s\nVERSION:\t%s\n\n", dash(s.Cluster.Context), dash(s.Cluster.Version))
		fmt.Fprintln(w, "NODE\tROLE\tARCH\tOS\tKUBELET\tSTATUS")
		for _, n := range s.Cluster.Nodes {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", node(n)...)
		}
		fmt.Fprintln(w, "\nNAMESPACE\tAPPS")
		for _, ns := range nss {
			fmt.Fprintf(w, "%s\t%d\n", ns, count[ns])
		}
	case "tree":
		nodes, namespaces := tree{label: "nodes"}, tree{label: "namespaces"}
		for _, n := range s.Cluster.Nodes {
			nodes.kids = append(nodes.kids, tree{label: fmt.Sprintf("%s %s %s/%s %s %s", node(n)...)})
		}
		for _, ns := range nss {
			t := tree{label: ns}
			for _, a := range s.Apps {
				if a.Namespace == ns {
					t.kids = append(t.kids, tree{label: a.Name + " (" + a.Pattern + ")"})
				}
			}
			namespaces.kids = append(namespaces.kids, t)
		}
		tree{label: dash(s.Cluster.Context) + " (" + dash(s.Cluster.Version) + ")", kids: []tree{nodes, namespaces}}.print(w)
	case "mermaid", "dot":
		apps(w, s.Apps, format)
	}
}

func apps(w io.Writer, as []model.App, format string) {
	switch format {
	case "table":
		fmt.Fprintln(w, "NAMESPACE\tNAME\tPATTERN\tCOMPONENTS\tENTRYPOINTS\tIMAGES")
		for _, a := range as {
			var entry, images []string
			for _, c := range a.Components {
				if c.Role == model.RoleEntrypoint || c.Role == model.RoleFrontend {
					entry = append(entry, c.Name)
				}
				images = append(images, c.Images...)
			}
			slices.Sort(images)
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", a.Namespace, a.Name, a.Pattern, len(a.Components), list(entry), list(slices.Compact(images)))
		}
	case "tree":
		for _, a := range as {
			appTree(a).print(w)
		}
	case "mermaid":
		// apps stack top to bottom; without "direction LR" mermaid turns each one top to bottom
		fmt.Fprintln(w, mermaidHead+"graph LR")
		for _, a := range as {
			sg := id(a.Namespace + "/" + a.Name)
			fmt.Fprintf(w, "  subgraph %s [\"%s\"]\n    direction LR\n", sg, quote(a.Namespace+"/"+a.Name+" ("+a.Pattern+")"))
			mermaidNodes(w, a, "    ")
			fmt.Fprintf(w, "  end\n  style %s fill:none,stroke:#c5ccd4\n", sg) // no fill: readable in light and dark themes
		}
		// edges after every subgraph: mermaid puts a node in the first subgraph that mentions it
		mermaidEdges(w, as)
	case "dot":
		fmt.Fprintln(w, "digraph {\n"+dotHead)
		seen := map[string]bool{} // Graphviz warns on a node in two clusters; a shared ConfigMap stays in its first app
		for _, a := range as {
			fmt.Fprintf(w, "  subgraph %s {\n    label=%s\n    style=\"rounded,filled\" fillcolor=\"#f6f7f9\" color=\"#c5ccd4\" labeljust=l\n", dotQuote("cluster_"+a.Namespace+"/"+a.Name), dotQuote(a.Namespace+"/"+a.Name+" ("+a.Pattern+")"))
			dotNodes(w, a, "    ", seen)
			fmt.Fprintln(w, "  }")
		}
		// edges after every subgraph, as for mermaid
		for _, a := range as {
			dotEdges(w, a)
		}
		fmt.Fprintln(w, "}")
	}
}

func app(w io.Writer, a model.App, format string) {
	switch format {
	case "table":
		fmt.Fprintf(w, "APP:\t%s/%s\nPATTERN:\t%s\n\n", a.Namespace, a.Name, a.Pattern)
		fmt.Fprintln(w, "KIND\tNAME\tROLE\tIMAGES\tREPLICAS\tEXPOSURE")
		for _, c := range a.Components {
			replicas := "-" // only these kinds have spec.replicas; an operator's (StrimziPodSet) has its pod count
			if c.Kind == "Deployment" || c.Kind == "StatefulSet" || c.Replicas > 0 {
				replicas = strconv.Itoa(int(c.Replicas))
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", c.Kind, c.Name, dash(string(c.Role)), list(c.Images), replicas, dash(c.Exposure))
		}
		if len(a.Edges) > 0 {
			fmt.Fprintln(w, "\nINTERACTIONS")
			fmt.Fprintln(w, "FROM\t→\tTO\tTYPE")
		}
		for _, e := range a.Edges {
			fmt.Fprintf(w, "%s\t→\t%s\t%s\n", short(a, e.From), short(a, e.To), edgeType(e))
		}
	case "tree":
		appTree(a).print(w)
	case "mermaid":
		fmt.Fprintln(w, mermaidHead+"graph LR")
		mermaidNodes(w, a, "  ")
		mermaidEdges(w, []model.App{a})
	case "dot":
		fmt.Fprintf(w, "digraph %s {\n%s\n  label=%s labelloc=t labeljust=l\n", dotQuote(a.Namespace+"/"+a.Name), dotHead, dotQuote(a.Namespace+"/"+a.Name+" ("+a.Pattern+")"))
		dotNodes(w, a, "  ", map[string]bool{})
		dotEdges(w, a)
		fmt.Fprintln(w, "}")
	}
}

func report(w io.Writer, r compare.Report, format string) {
	iso := "no"
	if r.Iso {
		iso = "yes"
	}
	switch n := len(r.Accepted); n {
	case 0:
	case 1:
		iso += " (1 gap accepted)"
	default:
		iso += fmt.Sprintf(" (%d gaps accepted)", n)
	}
	switch format {
	case "table":
		if len(r.Gaps) > 0 {
			fmt.Fprintln(w, "SCOPE\tPATH\tKIND\tA\tB")
			for _, g := range r.Gaps {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", g.Scope, g.Path, g.Kind, dash(g.A), dash(g.B))
			}
			fmt.Fprintln(w)
		}
		fmt.Fprintf(w, "ISO: %s\n", iso)
	case "tree":
		t := tree{label: "ISO: " + iso}
		for _, g := range r.Gaps {
			i := slices.IndexFunc(t.kids, func(k tree) bool { return k.label == g.Scope })
			if i < 0 {
				i = len(t.kids)
				t.kids = append(t.kids, tree{label: g.Scope})
			}
			l := g.Path + " " + string(g.Kind)
			if g.Kind == compare.Changed {
				l += ": " + g.A + " → " + g.B
			}
			t.kids[i].kids = append(t.kids[i].kids, tree{label: l})
		}
		t.print(w)
	case "mermaid":
		// A Report holds only the gaps. Gap i is row i: A on the left, B on the right, linked by
		// an invisible edge; the side without it shows a dashed "not in" slot.
		fmt.Fprintln(w, mermaidHead+"graph LR")
		for _, side := range []string{"A", "B"} {
			fmt.Fprintf(w, "  subgraph %s\n", side)
			for i, g := range r.Gaps {
				kind, v, class := "changed", g.A, "changed"
				if side == "B" {
					v = g.B
				}
				switch g.Kind {
				case compare.MissingInA:
					kind, class = "only in B", "only"
				case compare.MissingInB:
					kind, class = "only in A", "only"
				}
				l := "<b>" + g.Scope + " · " + kind + "</b><br/>" + g.Path
				if v != "" {
					l += "<br/>" + v
				}
				if g.Kind == compare.MissingInA && side == "A" || g.Kind == compare.MissingInB && side == "B" {
					l, class = "<b>"+g.Scope+" · not in "+side+"</b><br/>"+g.Path, "absent"
				}
				fmt.Fprintf(w, "    %s%d[\"%s\"]:::%s\n", side, i, quote(l), class)
			}
			fmt.Fprintln(w, "  end")
		}
		for i := range r.Gaps {
			fmt.Fprintf(w, "  A%d ~~~ B%d\n", i, i)
		}
		fmt.Fprintln(w, `  style A fill:none,stroke:#c5ccd4
  style B fill:none,stroke:#c5ccd4
  classDef changed fill:#fdf0cf,stroke:#a8791d,color:#4d3708
  classDef only fill:#fbe3e1,stroke:#b5443b,color:#5c1d18
  classDef absent fill:none,stroke:#a3adb8,stroke-dasharray:4 3,color:#7b8794`)
	case "dot":
		// top to bottom, so A and B sit side by side; gap i is row i on both sides, held in order by
		// invisible edges, and the side without it shows a dashed "not in" slot
		fmt.Fprintln(w, "digraph {\n  graph [fontname=\""+dotFont+"\" fontsize=12]\n  node [fontname=\""+dotFont+"\" fontsize=11 shape=box style=\"rounded,filled\" fillcolor=\"#fbe3e1\" color=\"#b5443b\" fontcolor=\"#5c1d18\"]")
		for _, side := range []string{"A", "B"} {
			fmt.Fprintf(w, "  subgraph cluster_%s {\n    label=%s style=rounded color=\"#c5ccd4\"\n", side, side)
			for i, g := range r.Gaps {
				kind, v, style := "changed", g.A, ` fillcolor="#fdf0cf" color="#a8791d" fontcolor="#4d3708"`
				if side == "B" {
					v = g.B
				}
				switch g.Kind {
				case compare.MissingInA:
					kind, style = "only in B", ""
				case compare.MissingInB:
					kind, style = "only in A", ""
				}
				l := g.Scope + " · " + kind + "\n" + g.Path
				if v != "" {
					l += "\n" + v
				}
				if g.Kind == compare.MissingInA && side == "A" || g.Kind == compare.MissingInB && side == "B" {
					l, style = "not in "+side, ` style="rounded,dashed" color="#a3adb8" fontcolor="#7b8794"`
				}
				fmt.Fprintf(w, "    %s%d [label=%s%s]\n", side, i, dotQuote(l), style)
				if i > 0 {
					fmt.Fprintf(w, "    %s%d -> %s%d [style=invis]\n", side, i-1, side, i)
				}
			}
			if len(r.Gaps) == 0 {
				fmt.Fprintf(w, "    %s_none [style=invis]\n", side) // Graphviz drops a cluster with no nodes
			}
			fmt.Fprintln(w, "  }")
		}
		fmt.Fprintln(w, "}")
	}
}

// appTree is the app with its components, each with its outgoing interactions.
func appTree(a model.App) tree {
	t := tree{label: a.Namespace + "/" + a.Name + " (" + a.Pattern + ")"}
	for _, c := range a.Components {
		k := tree{label: label(c, " ")}
		for _, e := range a.Edges {
			if e.From == c.Key() {
				k.kids = append(k.kids, tree{label: edgeType(e) + " → " + short(a, e.To)})
			}
		}
		t.kids = append(t.kids, k)
	}
	return t
}

// mermaidHead keeps edges straight, lines wide enough not to break an image, and edge labels on white.
const mermaidHead = `%%{init: {"flowchart": {"curve": "linear", "wrappingWidth": 400}, "themeVariables": {"edgeLabelBackground": "#ffffff"}}}%%
`

func mermaidNodes(w io.Writer, a model.App, indent string) {
	// nodes in the order the edges name them, unlinked ones last
	first := map[string]int{}
	for _, e := range linked(a.Edges) {
		for _, k := range []string{e.From, e.To} {
			if _, ok := first[k]; !ok {
				first[k] = len(first)
			}
		}
	}
	pos := func(c model.Component) int {
		if i, ok := first[c.Key()]; ok {
			return i
		}
		return len(first)
	}
	cs := slices.Clone(a.Components)
	slices.SortStableFunc(cs, func(x, y model.Component) int { return pos(x) - pos(y) })
	for _, c := range cs {
		shape, class := mermaidShape[c.Role], string(c.Role)
		if c.Role == "" {
			class = "plain"
		}
		if shape[0] == "" {
			shape = [2]string{`("`, `")`} // workloads
		}
		// plain lines: GitHub strips <small> after mermaid sized the box for it, clipping the text
		l := "<b>" + c.Name + "</b><br/>" + cmp.Or(shortKind[c.Kind], c.Kind)
		if c.Role != "" {
			l += " · " + string(c.Role)
		}
		for _, img := range c.Images {
			l += "<br/>" + img
		}
		fmt.Fprintf(w, "%s%s%s%s%s:::%s\n", indent, id(c.Key()), shape[0], quote(l), shape[1], class)
	}
}

// mermaidEdges writes the edges of every app, then colors them by type.
func mermaidEdges(w io.Writer, as []model.App) {
	byType := map[model.EdgeType][]string{}
	n := 0
	for _, a := range as {
		for _, e := range linked(a.Edges) {
			arrow := "-->"
			if e.Inferred {
				arrow = "-.->"
			}
			fmt.Fprintf(w, "  %s %s|%s| %s\n", id(e.From), arrow, e.Type, id(e.To))
			byType[e.Type] = append(byType[e.Type], strconv.Itoa(n))
			n++
		}
	}
	for _, t := range []model.EdgeType{model.EdgeRoutes, model.EdgeSelects, model.EdgeCalls, model.EdgeMounts, model.EdgeScales, model.EdgeAllows} {
		if len(byType[t]) > 0 {
			fmt.Fprintf(w, "  linkStyle %s %s\n", strings.Join(byType[t], ","), mermaidEdge[t])
		}
	}
	fmt.Fprintln(w, mermaidClasses)
}

// linked orders edges by connected group, groups as their first edge comes. Mermaid hands
// dagre the nodes in edge order, so a group starts side by side and its edges do not cross others.
func linked(es []model.Edge) []model.Edge {
	up := map[string]string{}
	root := func(k string) string {
		for up[k] != "" {
			k = up[k]
		}
		return k
	}
	for _, e := range es {
		if a, b := root(e.From), root(e.To); a != b {
			up[b] = a
		}
	}
	first := map[string]int{}
	for i, e := range es {
		if _, ok := first[root(e.From)]; !ok {
			first[root(e.From)] = i
		}
	}
	out := slices.Clone(es)
	slices.SortStableFunc(out, func(x, y model.Edge) int { return first[root(x.From)] - first[root(y.From)] })
	return out
}

// shortKind keeps the widest kinds from widening their boxes.
var shortKind = map[string]string{"HorizontalPodAutoscaler": "HPA", "PersistentVolumeClaim": "PVC"}

// mermaidShape draws what a component is, as dotRole does; workloads are rounded.
var mermaidShape = map[model.Role][2]string{
	model.RoleJob:      {`[["`, `"]]`},
	model.RoleDatabase: {`[("`, `")]`},
	model.RoleCache:    {`[("`, `")]`},
	model.RoleStorage:  {`[("`, `")]`},
	model.RoleQueue:    {`>"`, `"]`},
	model.RoleConfig:   {`[/"`, `"/]`},
	model.RoleExternal: {`(["`, `"])`},
	"":                 {`["`, `"]`},
}

// mermaidClasses colors components by role, as dotRole does.
const mermaidClasses = `  classDef entrypoint fill:#dbe7f5,stroke:#3d6a99,color:#1f2933
  classDef frontend fill:#dbe7f5,stroke:#3d6a99,color:#1f2933
  classDef backend fill:#dcefe4,stroke:#3b7a57,color:#1f2933
  classDef worker fill:#f8ead6,stroke:#9a6a24,color:#1f2933
  classDef job fill:#f8ead6,stroke:#9a6a24,color:#1f2933
  classDef database fill:#e6e0f2,stroke:#5e4b8b,color:#1f2933
  classDef cache fill:#f6dfe6,stroke:#94455e,color:#1f2933
  classDef storage fill:#e9e9e9,stroke:#6b6b6b,color:#1f2933
  classDef queue fill:#d9eeee,stroke:#2f7373,color:#1f2933
  classDef config fill:#fbf6dc,stroke:#8f8240,color:#1f2933
  classDef external fill:#ffffff,stroke:#7b8794,stroke-dasharray:5 3,color:#52606d
  classDef plain fill:#ffffff,stroke:#a3adb8,color:#52606d`

// mermaidEdge colors an interaction by type; calls are dotted as they are inferred.
var mermaidEdge = map[model.EdgeType]string{
	model.EdgeRoutes:  "stroke:#3d6a99,stroke-width:1.5px,color:#3d6a99",
	model.EdgeSelects: "stroke:#7b8794,color:#52606d",
	model.EdgeCalls:   "stroke:#3d6a99,stroke-width:1.5px,color:#3d6a99",
	model.EdgeMounts:  "stroke:#b8ad73,color:#6e6330",
	model.EdgeScales:  "stroke:#9a6a24,color:#7a5418",
	model.EdgeAllows:  "stroke:#3b7a57,color:#3b7a57",
}

func dotNodes(w io.Writer, a model.App, indent string, seen map[string]bool) {
	for _, c := range a.Components {
		if seen[c.Key()] {
			continue
		}
		seen[c.Key()] = true
		fmt.Fprintf(w, "%s%s [label=%s%s]\n", indent, dotQuote(c.Key()), dotQuote(label(c, "\n")), dotRole[c.Role])
	}
}

func dotEdges(w io.Writer, a model.App) {
	for _, e := range a.Edges {
		style := dotEdge[e.Type]
		if e.Inferred {
			style += " style=dashed"
		}
		fmt.Fprintf(w, "  %s -> %s [label=%s%s]\n", dotQuote(e.From), dotQuote(e.To), dotQuote(string(e.Type)), style)
	}
}

// dotHead sets the shared look: workloads default to a rounded slate box, dotRole overrides by role.
const dotHead = `  rankdir=LR nodesep=0.3 ranksep=0.6
  graph [fontname="` + dotFont + `" fontsize=12]
  node [fontname="` + dotFont + `" fontsize=11 shape=box style="rounded,filled" fillcolor="#e8edf3" color="#5b6b7f" fontcolor="#1f2933"]
  edge [fontname="` + dotFont + `" fontsize=10 color="#7b8794" fontcolor="#3e4c59" arrowsize=0.7]`

// dotFont falls back to Arial, then any sans-serif, where Helvetica is missing.
const dotFont = "Helvetica,Arial,sans-serif"

// dotRole draws what a component is: data as cylinders, queues as pipes, config as notes,
// external as a dashed outline, and Services/Ingress/HPA (no role) as light outlines.
var dotRole = map[model.Role]string{
	model.RoleEntrypoint: ` fillcolor="#dbe7f5" color="#3d6a99"`,
	model.RoleFrontend:   ` fillcolor="#dbe7f5" color="#3d6a99"`,
	model.RoleBackend:    ` fillcolor="#dcefe4" color="#3b7a57"`,
	model.RoleWorker:     ` fillcolor="#f8ead6" color="#9a6a24"`,
	model.RoleJob:        ` fillcolor="#f8ead6" color="#9a6a24" peripheries=2`,
	model.RoleDatabase:   ` shape=cylinder style=filled fillcolor="#e6e0f2" color="#5e4b8b"`,
	model.RoleCache:      ` shape=cylinder style=filled fillcolor="#f6dfe6" color="#94455e"`,
	model.RoleStorage:    ` shape=cylinder style=filled fillcolor="#e9e9e9" color="#6b6b6b"`,
	model.RoleQueue:      ` shape=cds margin="0.35,0.08" style=filled fillcolor="#d9eeee" color="#2f7373"`,
	model.RoleConfig:     ` shape=note style=filled fillcolor="#fbf6dc" color="#8f8240"`,
	model.RoleExternal:   ` style="rounded,dashed" color="#7b8794" fontcolor="#52606d"`,
	"":                   ` style=rounded color="#a3adb8" fontcolor="#52606d"`,
}

// dotEdge colors an interaction by type; calls are dashed as they are inferred.
var dotEdge = map[model.EdgeType]string{
	model.EdgeCalls:  ` color="#3d6a99" fontcolor="#3d6a99" penwidth=1.3`,
	model.EdgeRoutes: ` color="#3d6a99" fontcolor="#3d6a99" penwidth=1.3`,
	model.EdgeMounts: ` color="#8f8240" fontcolor="#6e6330" style=dotted`,
	model.EdgeScales: ` color="#9a6a24" fontcolor="#7a5418" arrowhead=empty`,
	model.EdgeAllows: ` color="#3b7a57" fontcolor="#3b7a57" arrowhead=onormal`,
}

// label is "Kind/name", then "(role)" and the images, joined by sep.
func label(c model.Component, sep string) string {
	parts := []string{c.Kind + "/" + c.Name}
	if c.Role != "" {
		parts = append(parts, "("+string(c.Role)+")")
	}
	return strings.Join(append(parts, c.Images...), sep)
}

func edgeType(e model.Edge) string {
	s := string(e.Type)
	if e.Inferred {
		s += " (inferred)"
	}
	if e.Dangling {
		s += " (target missing)"
	}
	if len(e.ClosedPorts) > 0 {
		s += " (closed port " + strings.Join(e.ClosedPorts, ",") + ")"
	}
	return s
}

// short drops the app's namespace from a "Kind/namespace/name" key; other namespaces stay.
func short(a model.App, key string) string {
	if kind, rest, _ := strings.Cut(key, "/"); strings.HasPrefix(rest, a.Namespace+"/") {
		return kind + "/" + strings.TrimPrefix(rest, a.Namespace+"/")
	}
	return key
}

// id is a mermaid node id for key: letters and digits stay, every other byte
// (also "_") becomes "_" and two hex digits, so distinct keys get distinct ids.
func id(key string) string {
	var b strings.Builder
	for _, c := range []byte(key) {
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "_%02x", c)
		}
	}
	return b.String()
}

// quote escapes s for a double-quoted mermaid label.
func quote(s string) string { return strings.ReplaceAll(s, `"`, "#quot;") }

// dotQuote is s as a double-quoted Graphviz id; a newline becomes a line break in a label.
func dotQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func list(ss []string) string { return dash(strings.Join(ss, ",")) }

type tree struct {
	label string
	kids  []tree
}

// print writes t as a box-drawn tree.
func (t tree) print(w io.Writer) {
	fmt.Fprintln(w, t.label)
	t.printKids(w, "")
}

func (t tree) printKids(w io.Writer, prefix string) {
	for i, k := range t.kids {
		branch, indent := "├── ", "│   "
		if i == len(t.kids)-1 {
			branch, indent = "└── ", "    "
		}
		fmt.Fprintln(w, prefix+branch+k.label)
		k.printKids(w, prefix+indent)
	}
}
