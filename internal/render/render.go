// Package render writes the cluster view, apps, one app or a compare Report
// as table, tree, json, yaml, mermaid or dot.
package render

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"sigs.k8s.io/yaml"

	"github.com/bmscomp/topo/internal/compare"
	"github.com/bmscomp/topo/internal/model"
)

var formats = []string{"table", "tree", "json", "yaml", "mermaid", "dot"}

// Render writes v in format. v is a model.Snapshot (cluster view), a []model.App
// (apps list), a model.App (one app) or a compare.Report.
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
		fmt.Fprintln(w, "graph LR")
		for _, a := range as {
			fmt.Fprintf(w, "  subgraph %s [\"%s\"]\n", id(a.Namespace+"/"+a.Name), quote(a.Namespace+"/"+a.Name+" ("+a.Pattern+")"))
			mermaidNodes(w, a, "    ")
			fmt.Fprintln(w, "  end")
		}
		// edges after every subgraph: mermaid puts a node in the first subgraph that mentions it
		for _, a := range as {
			mermaidEdges(w, a)
		}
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
		fmt.Fprintln(w, "graph LR")
		mermaidNodes(w, a, "  ")
		mermaidEdges(w, a)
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
	switch format {
	case "table":
		fmt.Fprintln(w, "SCOPE\tPATH\tKIND\tA\tB")
		for _, g := range r.Gaps {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", g.Scope, g.Path, g.Kind, dash(g.A), dash(g.B))
		}
		fmt.Fprintf(w, "\nISO: %s\n", iso)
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
		// A Report holds only the gaps, so each side shows the gaps present on it.
		fmt.Fprintln(w, "graph LR")
		for _, side := range []string{"A", "B"} {
			fmt.Fprintf(w, "  subgraph %s\n", side)
			for i, g := range r.Gaps {
				missing, v := compare.MissingInA, g.A
				if side == "B" {
					missing, v = compare.MissingInB, g.B
				}
				if g.Kind == missing {
					continue
				}
				l := g.Scope + " " + g.Path
				if v != "" {
					l += "<br/>" + v
				}
				fmt.Fprintf(w, "    %s%d[\"%s\"]:::gap\n", side, i, quote(l))
			}
			fmt.Fprintln(w, "  end")
		}
		fmt.Fprintln(w, "  classDef gap fill:#fdd,stroke:#c00,color:#600")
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

func mermaidNodes(w io.Writer, a model.App, indent string) {
	for _, c := range a.Components {
		fmt.Fprintf(w, "%s%s[\"%s\"]\n", indent, id(c.Key()), quote(label(c, "<br/>")))
	}
}

func mermaidEdges(w io.Writer, a model.App) {
	for _, e := range a.Edges {
		arrow := "-->"
		if e.Inferred {
			arrow = "-.->"
		}
		fmt.Fprintf(w, "  %s %s|%s| %s\n", id(e.From), arrow, e.Type, id(e.To))
	}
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
	if e.Inferred {
		return string(e.Type) + " (inferred)"
	}
	return string(e.Type)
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
