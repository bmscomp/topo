# Using kubectl-topo well

This guide is for someone who has `kubectl topo` installed and wants useful answers from their
own clusters. [overview.md](overview.md) explains the idea and the problem it solves,
[examples.md](examples.md) walks through complete scenarios, and the [README](../README.md) is the
reference for every command, flag and config key.

The commands run against the two kind clusters, `prod` and `staging`, described in
[the examples' setup](examples.md#the-setup). The examples show their full output, so this guide
links to it rather than repeating it. Exit codes are given in the text.

- [A first session on an unknown cluster](#a-first-session-on-an-unknown-cluster)
- [Pick the output for the job](#pick-the-output-for-the-job)
- [Get the grouping right](#get-the-grouping-right)
- [Tune namespaces and roles](#tune-namespaces-and-roles)
- [Read interactions critically](#read-interactions-critically)
- [Make snapshots a habit](#make-snapshots-a-habit)
- [Choose compare options](#choose-compare-options)
- [Use the exit code in CI](#use-the-exit-code-in-ci)
- [Run with least privilege](#run-with-least-privilege)

## A first session on an unknown cluster

Start wide and narrow down: the cluster, then its apps, then one app.

```sh
kubectl topo cluster
kubectl topo apps -A
kubectl topo app shop -n shop
```

[Example 1](examples.md#1-what-is-running-on-this-cluster) shows the first two on prod, and
[example 2](examples.md#2-what-does-the-shop-app-look-like-and-how-do-its-parts-talk) the third.

`cluster` confirms what you are connected to and shows where the apps are. The `kube-*`
namespaces show `0` because they are excluded by default.

In `apps`, read the `NAME` column first. `shop` came from a label. A name of the form
`ns:<namespace>` means the workloads there carry none of the labels topo groups by; see
[Get the grouping right](#get-the-grouping-right). `ns:local-path-storage` is kind's storage
provisioner, which is cluster plumbing, not an app; [hide it](#excludenamespaces).

Pass `-n` to `app` when you know the namespace. Without it, `app` reads every namespace to find the name,
which is slower on a large cluster, and it fails when the name exists in more than one namespace.
A wrong name exits `2` and lists the apps that exist:

```text
$ kubectl topo app nosuch -n shop
Error: app "nosuch" not found; available: shop
```

## Pick the output for the job

`-o` takes `table` (the default), `tree`, `json`, `yaml`, `mermaid` or `dot`. Set `output` in the
[config](../README.md#configuration) to change the default.

**table** is for reading at a terminal: one row per component, then the interactions.

**tree** answers "what does this talk to": each component with its outgoing edges under it
([example 2](examples.md#2-what-does-the-shop-app-look-like-and-how-do-its-parts-talk)).

**mermaid** is for diagrams in docs, wikis and pull requests. Inferred calls are dotted (`-.->`),
everything else is solid (`-->`). Put the output between `` ```mermaid `` fences in a Markdown
file, issue or PR description and GitHub draws it, as in [example 3](examples.md#3-draw-it).
Shapes and colours follow the role, as in dot: data stores are cylinders, queues flags, config
slanted, external Services dashed pills. `apps -o mermaid` draws every app as a subgraph, and
`compare -o mermaid` puts A and B side by side, one row per gap, with a dashed "not in" slot on the
side that lacks it.

**dot** is the same graph for [Graphviz](https://graphviz.org/), for diagrams too big for Mermaid
or wanted as SVG or PNG: `kubectl topo apps -o dot | dot -Tsvg > apps.svg`. The shape says what a
component is: databases, caches and volumes are cylinders, queues are pipes, ConfigMaps and
Secrets are notes, external Services have a dashed outline, and Services, Ingresses and
autoscalers are pale so the workloads stand out. Requests (`routes`, `calls`) are blue, inferred
calls dashed, mounts dotted. Every app is a box. `compare -o dot` puts A and B side by side, one
row per gap: changed in amber, a gap on one side only in red with a dashed "not in" slot opposite.

**json** and **yaml** are for scripts. In them, edges name their ends as `Kind/namespace/name`;
the table and tree drop the app's own namespace. Some queries that are handy on a new cluster:

```sh
# the inferred calls of one app (output in example 2)
kubectl topo app shop -n shop -o json | jq -c '.edges[] | select(.inferred)'
# every image the apps run, once each
kubectl topo apps -o json | jq -r '.[].components[].images[]' | sort -u
# namespaces whose workloads carry no grouping label
kubectl topo apps -o json | jq -r '.[] | select(.name | startswith("ns:")) | .namespace'
```

`snapshot` always writes JSON, whatever `-o` says.

## Get the grouping right

Roles, patterns and compare all work per app, so wrong grouping gives wrong answers everywhere
else. This is the setting that matters most.

topo names a workload's app after the first `groupBy` key it finds on the workload's own
metadata, and the workload's Services, Ingresses, HPAs, ConfigMaps, Secrets and PVCs follow it
([the rules](overview.md#grouping-into-apps)). The defaults include `meta.helm.sh/release-name`,
an annotation Helm puts on everything it installs. Labels only on the pod template do not count:
put them on the Deployment, StatefulSet, DaemonSet, CronJob or Job itself.

A workload with none of the keys lands in app `ns:<namespace>`, together with every other
unlabeled workload of that namespace. It is never dropped, but the name tells you nothing.

There are two fixes. The lasting one is to label the workload, which also helps every other tool
that reads these labels:

```sh
kubectl label deployment lonely -n misc app.kubernetes.io/part-of=toolbox
```

[Example 4](examples.md#4-workloads-named-nsnamespace-and-how-to-group-them) shows `lonely` as
`ns:misc` before that label and as `toolbox` after it.

The other, when your organization has its own label, is to put that label first in `groupBy`.
Lists replace the default list, so repeat the defaults you still want:

```yaml
groupBy:
  - example.com/product
  - app.kubernetes.io/part-of
  - meta.helm.sh/release-name
  - app.kubernetes.io/instance
  - app.kubernetes.io/name
  - app
```

Order matters, because the first key found wins. A fine-grained key ahead of a coarse one splits a
product into one app per component: with `app.kubernetes.io/name` before `part-of`, shop falls
apart into seven `monolith` apps and a `custom` one
([example 4](examples.md#4-workloads-named-nsnamespace-and-how-to-group-them)).

`ns:<namespace>` is a fair name when one namespace really is one app, such as an operator in its
own namespace. Leave those alone.

## Tune namespaces and roles

### excludeNamespaces

Leave cluster plumbing out of `apps` and `compare`. Lists replace the default list, so repeat the
three defaults:

```yaml
excludeNamespaces:
  - kube-system
  - kube-public
  - kube-node-lease
  - local-path-storage
```

With that, `ns:local-path-storage` is gone from `apps -A`
([example 4](examples.md#4-workloads-named-nsnamespace-and-how-to-group-them)). `-n` overrides
the list: `kubectl topo apps -n kube-system` shows that namespace although it is excluded.

A config file only needs the keys it changes, and a misspelled key is an error (exit `2`), as is a
`--config` path that does not exist. Without `--config`, topo reads
`$XDG_CONFIG_HOME/kubectl-topo/config.yaml`, or `~/.config/kubectl-topo/config.yaml` when
`XDG_CONFIG_HOME` is unset, if that file exists.

### rolePatterns

The roles `database`, `cache`, `queue` and `frontend` come from regexes matched against the
repository of the workload's main container image (the one the
`kubectl.kubernetes.io/default-container` annotation names, else the first): registry and path, not the tag
(`docker.io/library/postgres`, not `postgres:16`). Only those four keys are read; any other key is
ignored. A role you set replaces that role's list and leaves the other three at their defaults.
`frontend` applies only to exposed workloads.

The default patterns are unanchored, so `postgres` also matches `postgres-exporter`. To anchor the
database pattern and add an internal image:

```yaml
rolePatterns:
  database:
    - '/(postgres|postgresql|mysql|mariadb|mongo|cassandra|cockroach)$'
    - '^registry\.example\.com/platform/ledger-db$'
```

A workload whose image matches none of the patterns is `entrypoint` when an Ingress, LoadBalancer
or NodePort Service exposes it, `job` for a CronJob or Job, `worker` when no Service selects it,
else `backend`. When one of those is wrong, look at the workload's Services and Ingresses, not at
`rolePatterns`.

## Read interactions critically

`routes`, `selects`, `mounts`, `scales` and `allows` are facts about the specs. `calls` is a guess
from Service names found in literal container env values and args, and every format marks it:
`(inferred)` in tables and trees, dotted in mermaid, dashed in dot, `"inferred": true` in JSON and YAML.
[Edges](overview.md#edges) has what each type is read from and the matching rules, including the
bare-name rule that makes `DB_HOST=postgres` a call and `POSTGRES_DB=postgres` not.

Read `calls` with that in mind:

- **Missing calls are normal.** A host set in a ConfigMap or Secret, a config file, the container
  command or the code is not seen. No `calls` edge proves nothing.
- **Some calls are wrong.** Any arg or URL host that matches a Service name in the namespace
  counts: `--queue=orders` is a call to Service `orders` if one exists.

When `calls` are more noise than signal, turn them off:

```yaml
inferCalls: false
```

This removes every `calls` edge, and with them the `microservices` pattern, which needs calls
between backends.

## Make snapshots a habit

A snapshot is the topology topo built (apps, components, edges, roles and patterns) written as
JSON. `compare` reads it in place of a live context, so you can compare against a cluster as it was.

```sh
kubectl topo --context prod snapshot > prod.json
```

Take one per release, right after the deploy, and keep it with the release: commit it next to the
manifests in the deploy repository, or attach it to the release. It holds names, images, replicas
and ports. It names Secrets and ConfigMaps but holds none of their data.

Right after it is taken, `compare prod.json prod` is iso and exits `0`. Run it again later and it
lists what drifted since the release, and exits `1`;
[example 6](examples.md#6-what-changed-since-the-last-release) shows both. Three habits keep
snapshots trustworthy:

- **Take them with the config you compare with.** A snapshot stores the built apps, not the raw
  resources, so a later change to `groupBy`, `excludeNamespaces`, `rolePatterns` or `inferCalls`
  applies only to the live side and shows up as gaps. After changing the config, take new
  snapshots.
- **Take them with an identity that can list everything.** A kind skipped for lack of permission
  is missing from the snapshot for good, and `compare` does not repeat the snapshot's warnings.
  Check when you take it: `jq .warnings prod.json` should print `[]`.
- **Mixed topo versions work, newer to older within limits.** A snapshot carries a
  `schemaVersion`. A topo reading a snapshot from a newer topo ignores the fields it does not know
  and warns on stderr; a snapshot from an older topo (v0.3 and earlier wrote no `schemaVersion`)
  loads as before. topo v0.3 and earlier refuse snapshots that carry the field, so upgrade the
  reading side first.
- **Name them `*.json`.** `compare` reads an argument as a file when the file exists, else as a
  context name. A missing name that ends in `.json` or contains a `/` is an error (exit `2`)
  rather than a confusing context lookup, unless a kube context has that exact name.

`compare` also refuses JSON that is not a snapshot, such as the output of `app -o json`.
[Example 7](examples.md#7-stop-a-deploy-when-environments-drift) shows both errors.

Whoever can write a snapshot can change what `compare` checks against. topo hides a watermark in
every file it writes, and `compare` refuses a snapshot edited since (exit `2`). A file without a
watermark still loads, since older topo versions wrote none and an editor that strips trailing
whitespace removes it. To require one, verify first:

```sh
kubectl topo verify prod.json && kubectl topo compare prod.json prod
```

`verify` exits `1` when the file was edited or has no watermark. With the default key, anyone who
reads topo's source can recompute the watermark after an edit. Share a secret in
`KUBECTL_TOPO_KEY` between the job that takes snapshots and every job that runs `verify` or
`compare` on them: `compare` checks the watermark with that key and refuses a snapshot signed with
a different one (exit `2`). Or sign
snapshots, for example with `cosign sign-blob`, when they travel between people who do not share
that secret.

## Choose compare options

By default, compare is strict. It checks every app, component, image, role, exposure, edge,
pattern and replica count; `compare prod staging` in
[example 5](examples.md#5-is-staging-the-same-as-prod) finds six gaps. Cluster differences
(version, node count, architectures) are listed but never make `ISO: no` on their own, and the
replicas of a workload an HPA scales are never compared. Relax only what differs on purpose:

| Situation | Option |
| --- | --- |
| staging runs newer versions than prod | `--ignore-tags`: images compare by repository, ignoring tags and digests |
| staging runs fewer replicas | `--ignore-replicas` |
| one namespace per environment (`shop-prod`, `shop-staging`) | `--match-by-name` |
| a kind exists only in some environments, such as HPAs only in prod | `compare.ignoreKinds` in the config |
| one known difference, such as a CronJob that runs in prod only | `compare.accept` in the config |
| you only care about, or may only read, one namespace | `-n NS` |

Example 5 runs `-n shop` and `--ignore-tags --ignore-replicas` on the same pair. `-n` also cuts
snapshot files to that namespace.

Apps pair by `namespace/name`, so when each environment has its own namespace nothing pairs: every
app is an `app` gap and the real differences are hidden. `--match-by-name` pairs apps by name
alone and brings them back
([When staging uses another namespace](examples.md#when-staging-uses-another-namespace)).

When both environments share one cluster, snapshot each namespace and compare the files:

```sh
kubectl topo -n shop-prod snapshot > shop-prod.json
kubectl topo -n shop-staging snapshot > shop-staging.json
kubectl topo compare shop-prod.json shop-staging.json --match-by-name
```

Comparing the context with itself does not work: each side holds both namespaces, every app pairs
with itself, and the result is always iso.

`compare.ignoreKinds` has no flag. It leaves out the components of those kinds and every edge to
or from them:

```yaml
compare:
  ignoreKinds:
    - HorizontalPodAutoscaler
```

`compare.accept` is narrower: it lets named gaps through, each with the reason it is intended. A
`path` is a gap path as compare prints it, where `*` matches one `/`-separated segment, so an
edge path needs one `*` on each side of the arrow's target:

```yaml
compare:
  accept:
    - scope: component # optional: without it, any scope
      path: shop/shop/CronJob/report
      reason: the report job runs in prod only
    - path: shop/shop/CronJob/report→*/*
      reason: and so do its edges
```

An accepted gap does not break iso. It leaves the table, counted on the last line
(`ISO: yes (2 gaps accepted)`), and moves to the `accepted` list in `-o json`, with its reason.
An entry that matches no gap is not reported, so drop it once the difference is gone.

Put the options you always want in the config's `compare` section. A flag given on the command line
overrides it ([reference](../README.md#compare)).

## Use the exit code in CI

`compare` exits `0` when iso, `1` when not, and `2` on error: a bad config, a missing snapshot or
an unreachable cluster. `verify` exits `0` when every file is unchanged, `1` when one was edited or
has no watermark, and `2` when a file cannot be read. `check` exits `0` when clean, `1` on any
finding and `2` on error. The other commands exit `0` or `2`.
[Example 7](examples.md#7-stop-a-deploy-when-environments-drift) gates a deploy on it.

Two traps:

- **Pipes.** A pipe reports its last command's status, so
  `kubectl topo compare prod staging -o json | jq '{iso, summary}'` exits `0` with `"iso": false`.
  Use `set -o pipefail`, or write the report to a file before reading it with jq.
- **Warnings.** A kind the CI identity may not list is skipped with a warning on stderr, not an
  error, so the run still exits `0` or `1` on a partial picture. Give CI the full
  [ClusterRole](#run-with-least-privilege), and treat a warning as a failure.

A generic step:

```sh
rc=0
kubectl topo compare snapshots/prod.json prod > gaps.txt 2> stderr.txt || rc=$?
cat stderr.txt
if grep -q '^Warning:' stderr.txt; then rc=2; fi   # a skipped kind: do not trust the result
case $rc in
  0) echo "prod matches the release snapshot" ;;
  1) echo "prod drifted from the release snapshot:"; cat gaps.txt ;;
  *) echo "compare failed" ;;
esac
exit "$rc"
```

A GitHub Actions job that checks prod against the snapshot of the deployed release every weekday
morning. It expects the kubeconfig, with a context named `prod`, in a `PROD_KUBECONFIG` secret.
GitHub's Ubuntu runners already have kubectl:

```yaml
name: topology drift
on:
  schedule:
    - cron: "0 6 * * 1-5"
  workflow_dispatch:
jobs:
  drift:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v5
      - name: Install kubectl-topo
        run: |
          mkdir -p "$RUNNER_TEMP/bin"
          curl -fsSL https://github.com/bmscomp/topo/releases/download/v0.3.1/kubectl-topo_linux_amd64.tar.gz \
            | tar -xz -C "$RUNNER_TEMP/bin"
          echo "$RUNNER_TEMP/bin" >> "$GITHUB_PATH"
      - name: Compare prod with the release snapshot
        env:
          KUBECONFIG_DATA: ${{ secrets.PROD_KUBECONFIG }}
          # KUBECTL_TOPO_KEY: ${{ secrets.KUBECTL_TOPO_KEY }}  # if the snapshot was written with a key
        run: |
          printf '%s' "$KUBECONFIG_DATA" > "$RUNNER_TEMP/kubeconfig"
          export KUBECONFIG="$RUNNER_TEMP/kubeconfig"
          kubectl topo compare snapshots/prod.json prod
```

The step fails on exit `1` or `2`, and the gap table is in the job log. It does not treat warnings
as failures; if the kubeconfig's identity has less than the README ClusterRole, replace the last
line with the generic step above.

To gate a promotion instead, compare the prod snapshot with staging and relax what differs on
purpose, for example `kubectl topo compare snapshots/prod.json staging --ignore-tags`.

## Run with least privilege

topo only lists resources. The [README ClusterRole](../README.md#rbac) covers every kind it
reads and grants nothing on Secrets or ConfigMaps: their names come from the pod templates that
reference them.
Bound cluster-wide with a ClusterRoleBinding, everything works.

Bound to one namespace with a RoleBinding, pass `-n`. The cluster-scoped kinds are then skipped
with a warning, and the app is complete. Here the same ClusterRole is bound with a RoleBinding in
`shop`:

```text
$ kubectl topo apps -n shop --as system:serviceaccount:shop:alice
Warning: skipping nodes: nodes is forbidden: User "system:serviceaccount:shop:alice" cannot list resource "nodes" in API group "" at the cluster scope
Warning: skipping namespaces: namespaces is forbidden: User "system:serviceaccount:shop:alice" cannot list resource "namespaces" in API group "" at the cluster scope
NAMESPACE   NAME   PATTERN        COMPONENTS   ENTRYPOINTS   IMAGES
shop        shop   event-driven   18           frontend      docker.io/library/nginx:1.27,docker.io/library/postgres:16,docker.io/library/rabbitmq:3,docker.io/library/redis:7,ghcr.io/acme/api:2.1,ghcr.io/acme/report:2.1,ghcr.io/acme/worker:2.1
```

Those two warnings are expected for such a user. `cluster -n shop` still shows the version, with
an empty node table and only `shop` in the namespace list. Without `-n`, every list is
cluster-wide and every kind is skipped: `apps -A` prints 12 warnings and an empty table, and still
exits `0`.

A `skipping <kind>` warning means that kind is missing, and so is everything built from it, not
only its own rows. Without Ingresses there are no `routes` edges and no `ingress` exposure, so
shop's frontend would become a `backend`. Without pods, workloads run by operators (a
StrimziPodSet, a CloudNativePG cluster) disappear. A `namespace "x" not found` warning means `-n`
names a namespace that does not exist.

To check what a narrower identity will see before handing it out, run topo with `--as`, as above.
