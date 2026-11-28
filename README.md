# kubectl-topo

A kubectl plugin that shows the topology of a cluster and of the applications deployed on it:
their components, images, interactions, roles and inferred architecture, for one app or for
all of them. It also compares two clusters and tells you whether they are iso, listing every gap.

It is read-only. It only lists resources and never reads Secrets.

## Install

With [krew](https://krew.sigs.k8s.io/), from the manifest in this repository:

```sh
kubectl krew install --manifest=.krew.yaml
```

From source (Go 1.27.4+), put the `kubectl-topo` binary anywhere on your `PATH`:

```sh
go install github.com/bmscomp/kubectl-topo/cmd/kubectl-topo@latest
# or
make build && mv kubectl-topo /usr/local/bin/
```

kubectl finds the plugin by its `kubectl-` prefix, so `kubectl topo --help` then works.

## Commands

```
kubectl topo cluster                         # nodes, namespaces, app count per namespace
kubectl topo apps   [-n NS | -A]             # all apps: name, ns, pattern, #components, images
kubectl topo app NAME [-n NS]                # one app: components, images, edges, roles, pattern
kubectl topo snapshot > prod.json            # full Snapshot as JSON, for offline compare
kubectl topo compare A B                     # A/B = kube context name OR snapshot file path
```

Common flags:

| Flag | Meaning |
| --- | --- |
| `-o table\|tree\|json\|yaml\|mermaid` | output format; default is the config's `output`, else `table`. `snapshot` always writes JSON |
| `--config PATH` | config file (see [Configuration](#configuration)) |
| `--context`, `--kubeconfig`, `-n`, `--as`, ... | the usual kubectl connection flags |

`apps` lists every namespace unless `-n` is given. `app NAME` fails with the list of
available apps when NAME does not exist, and asks for `-n` when NAME is in several namespaces.

Examples:

```sh
kubectl topo apps -n shop
kubectl topo app shop -n shop -o mermaid      # paste into any Mermaid viewer
kubectl topo --context prod snapshot > prod.json
kubectl topo compare prod.json staging        # a saved snapshot against a live context
```

### How apps are built

- **Grouping.** Every workload (Deployment, StatefulSet, DaemonSet, CronJob, Job, or an operator's
  custom resource such as a StrimziPodSet that owns pods directly, read from its unfinished pods) belongs to the app
  named by the first `groupBy` label or annotation it carries. A workload with none of them is
  grouped as app `ns:<namespace>`, so operator-created or unlabeled workloads are never dropped.
  Services, Ingresses, HPAs, ConfigMaps, Secrets (names only) and PVCs join the app of the
  workloads they select, route to, scale or are mounted by.
- **Interactions** (edges): `routes` (Ingress to Service), `selects` (Service to workload),
  `mounts` (workload to ConfigMap, Secret or PVC), `scales` (HPA to workload), `allows`
  (NetworkPolicy), and `calls` (workload to Service), inferred from Service names found in
  container env values and args. An env value that is only a Service name counts as a call only
  when the variable's name contains `HOST`, `ADDR`, `URL`, `URI`, `ENDPOINT`, `SERVER`, `BROKER`
  or `BOOTSTRAP` (`DB_HOST=postgres` is a call, `POSTGRES_DB=kates` is not). A Service without a selector, or of type ExternalName, becomes an
  `external` component.
- **Roles:** `database`, `cache`, `queue` and `frontend` come from the main container image's repository (not its tag)
  matching `rolePatterns` (`frontend` only for exposed workloads); otherwise a workload is an
  `entrypoint` (exposed by an Ingress, LoadBalancer or NodePort), `job`, `worker` (no Service
  selects it) or `backend`. ConfigMaps and Secrets are `config`, PVCs `storage`.
- **Pattern:** `monolith` (one workload), `event-driven` (a queue and a worker),
  `microservices` (4+ backends or entrypoints with 3+ calls between them), `n-tier`
  (entrypoint or frontend and a database, with or without a backend), else `custom`.

### Compare

`compare A B` reads each side as a snapshot JSON file when a file with that path exists,
otherwise as the name of a kube context; a missing path with a `/` or a `.json` suffix that names
no kube context is an error. `-n NS` compares only that namespace, snapshot files included.
It reports gaps by scope: `cluster`, `app`,
`component`, `image`, `role`, `exposure`, `edge`, `pattern` and `replicas`. Cluster gaps
(version, node count, architectures) are shown but do not break iso; every other gap does.

| Flag | Meaning |
| --- | --- |
| `--ignore-tags` | compare images by repository only |
| `--ignore-replicas` | do not compare replicas (replicas of HPA-scaled workloads are never compared) |
| `--match-by-name` | match apps by name, ignoring their namespace (`shop-prod` vs `shop-staging`) |

These flags override the config's `compare` section. Images compare equal across spellings
(`nginx`, `nginx:latest`, `docker.io/library/nginx:latest`); `@sha256:` images compare by digest.

Exit codes, for CI: `0` iso, `1` not iso, `2` error.

## Configuration

The config file is `--config PATH`, else `$XDG_CONFIG_HOME/kubectl-topo/config.yaml`, else
`~/.config/kubectl-topo/config.yaml`. A missing file at a default location is not an error: the
built-in defaults apply. A `--config PATH` that does not exist is an error (exit code `2`).
A file only needs the keys it changes; lists replace the default list, and `rolePatterns` replaces
only the roles it names.

| Key | Default | Meaning |
| --- | --- | --- |
| `groupBy` | see below | ordered label/annotation keys naming a workload's app; the first one present wins |
| `excludeNamespaces` | `kube-system`, `kube-public`, `kube-node-lease` | namespaces whose resources are left out of apps |
| `rolePatterns` | see below | role to image regexes; only `database`, `cache`, `queue` and `frontend` are read |
| `inferCalls` | `true` | infer `calls` edges from Service names in container env and args |
| `output` | `table` | default output format |
| `compare.ignoreTags` | `false` | as `--ignore-tags` |
| `compare.ignoreReplicas` | `false` | as `--ignore-replicas` |
| `compare.matchByName` | `false` | as `--match-by-name` |
| `compare.ignoreKinds` | `[]` | component kinds (for example `HorizontalPodAutoscaler`) left out of compare, with their edges |

A full example, showing every key with its default value except `compare.ignoreKinds`:

```yaml
groupBy:
  - app.kubernetes.io/part-of
  - meta.helm.sh/release-name
  - app.kubernetes.io/instance
  - app.kubernetes.io/name
  - app
excludeNamespaces:
  - kube-system
  - kube-public
  - kube-node-lease
rolePatterns:
  database: ["postgres|mysql|mariadb|mongo|cassandra|cockroach"]
  cache: ["redis|memcached|valkey"]
  queue: ["kafka|rabbitmq|nats|pulsar|activemq"]
  frontend: ["nginx|httpd|envoy|traefik|haproxy"]
inferCalls: true
output: table
compare:
  ignoreTags: false
  ignoreReplicas: false
  matchByName: false
  ignoreKinds:
    - HorizontalPodAutoscaler
```

## RBAC

kubectl-topo needs `get` and `list` on exactly these kinds, and nothing on Secrets:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: kubectl-topo-reader
rules:
  - apiGroups: [""]
    resources: [nodes, namespaces, services, pods]
    verbs: [get, list]
  - apiGroups: [apps]
    resources: [deployments, statefulsets, daemonsets]
    verbs: [get, list]
  - apiGroups: [batch]
    resources: [cronjobs, jobs]
    verbs: [get, list]
  - apiGroups: [networking.k8s.io]
    resources: [ingresses, networkpolicies]
    verbs: [get, list]
  - apiGroups: [autoscaling]
    resources: [horizontalpodautoscalers]
    verbs: [get, list]
```

Bind it cluster-wide, or per namespace with a RoleBinding and use `-n`:

```sh
kubectl create clusterrolebinding kubectl-topo-reader --clusterrole=kubectl-topo-reader --user=alice
kubectl create rolebinding kubectl-topo-reader -n shop --clusterrole=kubectl-topo-reader --user=alice
```

A kind you may not list is skipped with a warning on stderr, and the rest is still shown
(exit `0`). With a RoleBinding only, nodes and namespaces are skipped that way.

## Testing

```sh
make test                         # unit tests: go vet and go test, no cluster needed
make integration                  # the binary against a kind cluster it creates and deletes; needs Docker, kind and kubectl
```

`make integration` never reads your kubeconfig. Set `TOPO_IT_KEEP=1` to keep its `topo-it` cluster for debugging.

## Development

```sh
make build                        # ./kubectl-topo
make release VERSION=v0.1.0       # dist/kubectl-topo_<os>_<arch>.tar.gz for darwin, linux, windows x amd64, arm64
```

`make release` prints the sha256 of each archive. Upload the archives to the GitHub release
`VERSION`, then set `spec.version`, each `uri` and each `sha256` in `.krew.yaml` to match.
Test the manifest locally with:

```sh
kubectl krew install --manifest=.krew.yaml --archive=dist/kubectl-topo_darwin_arm64.tar.gz
```
