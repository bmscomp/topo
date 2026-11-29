// Package compare diffs two Snapshots and decides whether their applications are iso.
package compare

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/bmscomp/topo/internal/config"
	"github.com/bmscomp/topo/internal/model"
)

type GapKind string

const (
	MissingInA GapKind = "missing_in_a"
	MissingInB GapKind = "missing_in_b"
	Changed    GapKind = "changed"
)

// Gap is one difference; Scope is "cluster", "app", "component", "image", "role", "exposure",
// "edge", "pattern", "replicas" or (with CompareOptions.Ports) "ports".
type Gap struct {
	Scope string  `json:"scope"`
	Path  string  `json:"path"`
	Kind  GapKind `json:"kind"`
	A     string  `json:"a"`
	B     string  `json:"b"`

	Reason string `json:"reason,omitempty"` // set on an accepted gap: the reason of the CompareOptions.Accept it matched
}

type Report struct {
	Iso      bool           `json:"iso"`
	Gaps     []Gap          `json:"gaps"`
	Summary  map[string]int `json:"summary"`            // Scope → gap count
	Accepted []Gap          `json:"accepted,omitempty"` // gaps matching CompareOptions.Accept: not in Gaps, Summary or iso
}

// Diff compares a and b. Cluster gaps are reported but only app-level gaps break iso.
func Diff(a, b model.Snapshot, o config.CompareOptions) Report {
	r := Report{Gaps: []Gap{}, Summary: map[string]int{}} // [] not null in json: jq '.gaps[]'
	r.changed("cluster", "version", a.Cluster.Version, b.Cluster.Version)
	r.changed("cluster", "nodes", strconv.Itoa(len(a.Cluster.Nodes)), strconv.Itoa(len(b.Cluster.Nodes)))
	r.changed("cluster", "arch", archs(a.Cluster), archs(b.Cluster))
	appsA, appsB := apps(a, b, o.MatchByName)
	for _, k := range union(appsA, appsB) {
		x, inA := appsA[k]
		y, inB := appsB[k]
		if r.both("app", k, inA, inB) {
			r.diffApp(k, x, y, o)
		}
	}
	r.Gaps = slices.DeleteFunc(r.Gaps, func(g Gap) bool {
		i := slices.IndexFunc(o.Accept, func(a config.Accept) bool {
			ok, _ := path.Match(a.Path, g.Path) // config.Load rejected bad globs
			return ok && (a.Scope == "" || a.Scope == g.Scope)
		})
		if i < 0 {
			return false
		}
		g.Reason = o.Accept[i].Reason
		r.Accepted = append(r.Accepted, g)
		if r.Summary[g.Scope]--; r.Summary[g.Scope] == 0 {
			delete(r.Summary, g.Scope)
		}
		return true
	})
	r.Iso = len(r.Gaps) == r.Summary["cluster"]
	return r
}

func (r *Report) diffApp(k string, x, y model.App, o config.CompareOptions) {
	r.changed("pattern", k, x.Pattern, y.Pattern)
	ca, cb := components(x, o.IgnoreKinds), components(y, o.IgnoreKinds)
	// An HPA writes its target's replicas; the HPA and its scales edge are compared instead.
	scaled := map[string]bool{}
	for _, e := range slices.Concat(x.Edges, y.Edges) {
		if e.Type == model.EdgeScales {
			to, _ := short(e.To)
			scaled[to] = true
		}
	}
	for _, ck := range union(ca, cb) {
		c, inA := ca[ck]
		d, inB := cb[ck]
		p := k + "/" + ck
		if !r.both("component", p, inA, inB) {
			continue
		}
		if !slices.EqualFunc(c.Images, d.Images, func(s, t string) bool {
			return model.NormalizeImage(s).Equal(model.NormalizeImage(t), o.IgnoreTags)
		}) {
			r.add(Gap{Scope: "image", Path: p, Kind: Changed, A: strings.Join(c.Images, ","), B: strings.Join(d.Images, ",")})
		}
		r.changed("role", p, cmp.Or(string(c.Role), "-"), cmp.Or(string(d.Role), "-"))
		r.changed("exposure", p, cmp.Or(c.Exposure, "-"), cmp.Or(d.Exposure, "-"))
		if o.Ports {
			r.changed("ports", p, ports(c), ports(d))
		}
		if !o.IgnoreReplicas && !scaled[ck] {
			r.changed("replicas", p, strconv.Itoa(int(c.Replicas)), strconv.Itoa(int(d.Replicas)))
		}
	}
	ea, eb := edges(x, o.IgnoreKinds), edges(y, o.IgnoreKinds)
	for _, ek := range union(ea, eb) {
		r.both("edge", k+"/"+ek, ea[ek], eb[ek])
	}
}

func (r *Report) add(g Gap) {
	r.Gaps = append(r.Gaps, g)
	r.Summary[g.Scope]++
}

func (r *Report) changed(scope, path, a, b string) {
	if a != b {
		r.add(Gap{Scope: scope, Path: path, Kind: Changed, A: a, B: b})
	}
}

// both records a missing gap unless path is on both sides, and reports whether it is.
func (r *Report) both(scope, path string, inA, inB bool) bool {
	if !inA {
		r.add(Gap{Scope: scope, Path: path, Kind: MissingInA})
	} else if !inB {
		r.add(Gap{Scope: scope, Path: path, Kind: MissingInB})
	}
	return inA && inB
}

// union returns the sorted keys present in a or b, so gap order is deterministic.
func union[V any](a, b map[string]V) []string {
	ks := slices.AppendSeq(slices.Collect(maps.Keys(a)), maps.Keys(b))
	slices.Sort(ks)
	return slices.Compact(ks)
}

// apps keys the apps of a and b by "namespace/name". With matchByName the key is the
// name alone when it occurs at most once in each snapshot; a name repeated on either
// side keeps "namespace/name" on both, so no app is dropped or split. When each side
// has exactly one unlabeled "ns:<namespace>" app the other side lacks (shop-prod vs
// shop-staging), both are keyed "ns:" so they pair.
func apps(a, b model.Snapshot, matchByName bool) (map[string]model.App, map[string]model.App) {
	ca, cb := names(a), names(b)
	la, lb := unmatched(a, cb), unmatched(b, ca)
	key := func(s model.Snapshot, lone string) map[string]model.App {
		m := map[string]model.App{}
		for _, x := range s.Apps {
			k := x.Namespace + "/" + x.Name
			switch {
			case !matchByName || ca[x.Name] > 1 || cb[x.Name] > 1:
			case la != "" && lb != "" && x.Name == lone:
				k = "ns:"
			default:
				k = x.Name
			}
			m[k] = x
		}
		return m
	}
	return key(a, la), key(b, lb)
}

// names counts the apps of s by name.
func names(s model.Snapshot) map[string]int {
	c := map[string]int{}
	for _, x := range s.Apps {
		c[x.Name]++
	}
	return c
}

// unmatched returns the name of the only unlabeled app of s whose name other lacks, or "".
func unmatched(s model.Snapshot, other map[string]int) string {
	n := ""
	for _, x := range s.Apps {
		if strings.HasPrefix(x.Name, "ns:") && other[x.Name] == 0 {
			if n != "" {
				return ""
			}
			n = x.Name
		}
	}
	return n
}

// components keys an app's components by "Kind/name".
func components(app model.App, ignoreKinds []string) map[string]model.Component {
	m := map[string]model.Component{}
	for _, c := range app.Components {
		if !slices.Contains(ignoreKinds, c.Kind) {
			m[c.Kind+"/"+c.Name] = c
		}
	}
	return m
}

// edges keys an app's edges by "Kind/name→Kind/name type", namespaces dropped.
func edges(app model.App, ignoreKinds []string) map[string]bool {
	m := map[string]bool{}
	for _, e := range app.Edges {
		from, fromKind := short(e.From)
		to, toKind := short(e.To)
		if !slices.Contains(ignoreKinds, fromKind) && !slices.Contains(ignoreKinds, toKind) {
			m[from+"→"+to+" "+string(e.Type)] = true
		}
	}
	return m
}

// short turns a "Kind/namespace/name" key into "Kind/name" and also returns the kind.
func short(key string) (string, string) {
	kind, rest, _ := strings.Cut(key, "/")
	_, name, _ := strings.Cut(rest, "/")
	return kind + "/" + name, kind
}

// ports is c's ports sorted and joined by ",", "-" when it has none: declaration order is not a difference.
func ports(c model.Component) string {
	var ss []string
	for _, p := range slices.Sorted(slices.Values(c.Ports)) {
		ss = append(ss, strconv.Itoa(int(p)))
	}
	return cmp.Or(strings.Join(ss, ","), "-")
}

// archs is the sorted, deduplicated node architectures joined by ",".
func archs(c model.ClusterInfo) string {
	var as []string
	for _, n := range c.Nodes {
		as = append(as, n.Arch)
	}
	slices.Sort(as)
	return strings.Join(slices.Compact(as), ",")
}
