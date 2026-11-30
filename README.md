# topo

**See the architecture of every app on a Kubernetes cluster, and whether another cluster runs the same one.**

[![CI](https://github.com/bmscomp/topo/actions/workflows/ci.yml/badge.svg)](https://github.com/bmscomp/topo/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/bmscomp/topo)](https://github.com/bmscomp/topo/releases)
[![Go](https://img.shields.io/github/go-mod/go-version/bmscomp/topo)](go.mod)
[![License](https://img.shields.io/github/license/bmscomp/topo)](LICENSE)

topo is a kubectl plugin, run as `kubectl topo`, that shows what runs on a cluster as
applications, not as a list of resources.

`kubectl get` lists Deployments, Services and ConfigMaps by kind and name. Nothing in that list
says which of them form one application, which component talks to which, or whether staging still
looks like prod. topo reads the cluster and answers those three questions
([more on the problem](docs/overview.md#the-problem)).

- **Apps, not resources.** Workloads and the Services, Ingresses, HPAs, ConfigMaps, Secrets
  (names only) and PVCs around them are grouped into apps by their labels. Show one app or all.
- **Components.** Each one with its role (frontend, backend, database, cache, queue, worker,
  job, ...), images, replicas and exposure.
- **Interactions.** Routes, selects, mounts, scales, NetworkPolicy allows, and calls inferred
  from container env and args.
- **Architecture.** A pattern per app: monolith, n-tier, microservices or event-driven.
- **Compare.** Two clusters, live or from saved snapshots: iso or not, with every gap listed and
  exit codes for CI.
- **Output.** table, tree, json, yaml, mermaid and Graphviz dot.
- **Read-only.** It only lists resources and never reads Secrets.

Contents: [Documentation](#documentation) · [Install](#install) · [Quick start](#quick-start) ·
[Example output](#example-output) · [Commands](#commands) ·
[How apps are built](#how-apps-are-built) · [Compare](#compare) · [Check](#check) · [Verify](#verify) ·
[Configuration](#configuration) · [RBAC](#rbac) · [Testing](#testing) ·
[Development](#development) · [License](#license)

## Documentation

- [Overview](docs/overview.md): the problem topo solves, the model it builds and where that model stops
- [Guide](docs/guide.md): how to get good results on your own clusters
- [Examples](docs/examples.md): seven tasks with real output, from a first look at a cluster to a CI gate

## Install

With [krew](https://krew.sigs.k8s.io/), from the krew index:

```sh
kubectl krew install topo
kubectl krew upgrade topo # later, for a new release
```

The index takes a new release once a pull request there is merged. To install the latest release before
then, use its manifest:

```sh
kubectl krew install --manifest-url=https://raw.githubusercontent.com/bmscomp/topo/main/.krew.yaml
```

From source (Go 1.27.4+), put the `kubectl-topo` binary anywhere on your `PATH`:

```sh
go install github.com/bmscomp/topo/cmd/kubectl-topo@latest
# or
make build && mv kubectl-topo /usr/local/bin/
```

Or download the archive for your OS and architecture from the
[releases](https://github.com/bmscomp/topo/releases) (`kubectl-topo_<os>_<arch>.tar.gz`, for
darwin, linux and windows on amd64 and arm64) and put the `kubectl-topo` binary on your `PATH`.

kubectl finds the plugin by its `kubectl-` prefix, so `kubectl topo --help` then works, and
`kubectl topo --version` prints the installed version.

## Quick start

Try it on a throwaway [kind](https://kind.sigs.k8s.io/) cluster with the sample `shop` app from
this repository (a frontend, an API, a worker, Postgres, Redis and RabbitMQ):

```sh
kind create cluster --name topo-demo
kubectl apply -f testdata/shop.yaml
kubectl topo cluster
kubectl topo apps
kubectl topo app shop -n shop
kind delete cluster --name topo-demo
```

## Example output

`kubectl topo app shop -n shop` (abridged):

```
APP:       shop/shop
PATTERN:   event-driven

KIND                      NAME         ROLE       IMAGES                          REPLICAS   EXPOSURE
CronJob                   report       job        ghcr.io/acme/report:2.1         -          -
Deployment                api          backend    ghcr.io/acme/api:2.1            2          -
Deployment                frontend     frontend   docker.io/library/nginx:1.27    2          ingress
Deployment                redis        cache      docker.io/library/redis:7       1          -
Deployment                worker       worker     ghcr.io/acme/worker:2.1         3          -
Ingress                   web          -          -                               -          -
Service                   payments     external   -                               -          -
StatefulSet               postgres     database   docker.io/library/postgres:16   1          -
StatefulSet               rabbitmq     queue      docker.io/library/rabbitmq:3    1          -
...

INTERACTIONS
FROM                          →   TO                           TYPE
Deployment/api                →   Service/payments             calls (inferred)
Deployment/api                →   Service/postgres             calls (inferred)
Deployment/worker             →   Service/rabbitmq             calls (inferred)
HorizontalPodAutoscaler/api   →   Deployment/api               scales
Ingress/web                   →   Service/frontend             routes
Service/frontend              →   Deployment/frontend          selects
StatefulSet/postgres          →   PersistentVolumeClaim/data   mounts
...
```

The same app with `-o mermaid`, which GitHub and most Markdown viewers draw (trimmed to the
long-running workloads and their main edges):

```mermaid
%%{init: {"flowchart": {"curve": "linear", "wrappingWidth": 400}, "themeVariables": {"edgeLabelBackground": "#ffffff"}}}%%
graph LR
  Deployment_2fshop_2fapi("<b>api</b><br/>Deployment · backend<br/>ghcr.io/acme/api:2.1"):::backend
  Service_2fshop_2fpayments(["<b>payments</b><br/>Service · external"]):::external
  Service_2fshop_2fpostgres["<b>postgres</b><br/>Service"]:::plain
  Service_2fshop_2fredis["<b>redis</b><br/>Service"]:::plain
  HorizontalPodAutoscaler_2fshop_2fapi["<b>api</b><br/>HPA"]:::plain
  StatefulSet_2fshop_2fpostgres[("<b>postgres</b><br/>StatefulSet · database<br/>docker.io/library/postgres:16")]:::database
  Deployment_2fshop_2fredis[("<b>redis</b><br/>Deployment · cache<br/>docker.io/library/redis:7")]:::cache
  Deployment_2fshop_2fworker("<b>worker</b><br/>Deployment · worker<br/>ghcr.io/acme/worker:2.1"):::worker
  Service_2fshop_2frabbitmq["<b>rabbitmq</b><br/>Service"]:::plain
  StatefulSet_2fshop_2frabbitmq>"<b>rabbitmq</b><br/>StatefulSet · queue<br/>docker.io/library/rabbitmq:3"]:::queue
  Ingress_2fshop_2fweb["<b>web</b><br/>Ingress"]:::plain
  Service_2fshop_2ffrontend["<b>frontend</b><br/>Service"]:::plain
  Deployment_2fshop_2ffrontend("<b>frontend</b><br/>Deployment · frontend<br/>docker.io/library/nginx:1.27"):::frontend
  Deployment_2fshop_2fapi -.->|calls| Service_2fshop_2fpayments
  Deployment_2fshop_2fapi -.->|calls| Service_2fshop_2fpostgres
  Deployment_2fshop_2fapi -.->|calls| Service_2fshop_2fredis
  HorizontalPodAutoscaler_2fshop_2fapi -->|scales| Deployment_2fshop_2fapi
  Service_2fshop_2fpostgres -->|selects| StatefulSet_2fshop_2fpostgres
  Service_2fshop_2fredis -->|selects| Deployment_2fshop_2fredis
  Deployment_2fshop_2fworker -.->|calls| Service_2fshop_2frabbitmq
  Service_2fshop_2frabbitmq -->|selects| StatefulSet_2fshop_2frabbitmq
  Ingress_2fshop_2fweb -->|routes| Service_2fshop_2ffrontend
  Service_2fshop_2ffrontend -->|selects| Deployment_2fshop_2ffrontend
  linkStyle 8 stroke:#3d6a99,stroke-width:1.5px,color:#3d6a99
  linkStyle 4,5,7,9 stroke:#7b8794,color:#52606d
  linkStyle 0,1,2,6 stroke:#3d6a99,stroke-width:1.5px,color:#3d6a99
  linkStyle 3 stroke:#9a6a24,color:#7a5418
  classDef entrypoint fill:#dbe7f5,stroke:#3d6a99,color:#1f2933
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
  classDef plain fill:#ffffff,stroke:#a3adb8,color:#52606d
```

`kubectl topo compare prod staging`:

```
SCOPE       PATH                                               KIND           A                      B
cluster     version                                            changed        v1.31.0                v1.32.0
image       shop/shop/Deployment/api                           changed        ghcr.io/acme/api:2.1   ghcr.io/acme/api:2.2
component   shop/shop/Deployment/redis                         missing_in_b   -                      -
edge        shop/shop/Service/redis→Deployment/redis selects   missing_in_b   -                      -

ISO: no
```

## Commands

```
kubectl topo cluster                         # nodes, namespaces, app count per namespace
kubectl topo apps   [-n NS | -A]             # all apps: ns, name, pattern, #components, entrypoints, images
kubectl topo app NAME [-n NS]                # one app: components, images, edges, roles, pattern
kubectl topo snapshot > prod.json            # full Snapshot as JSON, for offline compare
kubectl topo compare A B                     # A/B = kube context name OR snapshot file path
kubectl topo check [A]                       # edges to missing objects, unselected Services, closed ports, :latest images
kubectl topo verify FILE...                  # check that saved output is unchanged since topo wrote it
```

Common flags:

| Flag | Meaning |
| --- | --- |
| `-o table\|tree\|json\|yaml\|mermaid\|dot` | output format; default is the config's `output`, else `table`. `snapshot` always writes JSON |
| `--config PATH` | config file (see [Configuration](#configuration)) |
| `--context`, `--kubeconfig`, `-n`, `--as`, ... | the usual kubectl connection flags |

`apps` lists every namespace unless `-n` is given. `app NAME` fails with the list of
available apps when NAME does not exist, and asks for `-n` when NAME is in several namespaces.

Examples:

```sh
kubectl topo apps -n shop
kubectl topo app shop -n shop -o mermaid      # paste into any Mermaid viewer
kubectl topo apps -o dot | dot -Tsvg > apps.svg   # draw every app with Graphviz
kubectl topo --context prod snapshot > prod.json
kubectl topo compare prod.json staging        # a saved snapshot against a live context
```

### How apps are built

- **Grouping.** Every workload (Deployment, StatefulSet, DaemonSet, CronJob, Job, Argo Rollout, or an operator's
  custom resource such as a StrimziPodSet that owns pods directly, read from its unfinished pods) belongs to the app
  named by the first `groupBy` label or annotation it carries. A workload with none of them is
  grouped as app `ns:<namespace>`, so unlabeled workloads are never dropped. Bare pods (no
  controller) and pods behind a ReplicaSet that another custom resource owns
  are not shown; see [what topo reads](docs/overview.md#what-it-reads).
  Services, Ingresses, Gateway API HTTPRoutes and GRPCRoutes, HPAs, ConfigMaps, Secrets (names
  only) and PVCs join the app of the workloads they select, route to, scale or are mounted by.
  Rollouts and routes are read only where their CRDs are installed.
- **Interactions** (edges): `routes` (Ingress, HTTPRoute or GRPCRoute to Service), `selects` (Service to workload),
  `mounts` (workload to ConfigMap, Secret or PVC), `scales` (HPA to workload), `allows`
  (workload to workload, from a NetworkPolicy ingress `from` or egress `to` peer: a `podSelector`
  in the policy's namespace, a `namespaceSelector`, or both; `ipBlock` peers and rules with no
  peers give no edge), and `calls` (workload to Service), inferred from Service names found in
  container env values and args. An env value that is only a Service name counts as a call only
  when the variable's name contains `HOST`, `ADDR`, `URL`, `URI`, `ENDPOINT`, `SERVER`, `BROKER`
  or `BOOTSTRAP` (`DB_HOST=postgres` is a call, `POSTGRES_DB=kates` is not). A Service without a selector (an ExternalName Service, or one with manual
  Endpoints) becomes an `external` component.
- **Roles:** `database`, `cache`, `queue` and `frontend` come from the main container image's registry and repository
  (the container `kubectl.kubernetes.io/default-container` names, else the first one)
  (`docker.io/library/postgres`, not its tag) matching `rolePatterns` (`frontend` only for exposed workloads); otherwise a workload is an
  `entrypoint` (exposed by an Ingress, LoadBalancer or NodePort), `job`, `worker` (no Service
  selects it) or `backend`. ConfigMaps and Secrets are `config`, PVCs `storage`.
- **Pattern:** `monolith` (one workload), `event-driven` (a queue and a worker),
  `microservices` (4+ backends or entrypoints with 3+ calls between them), `n-tier`
  (entrypoint or frontend and a database, with or without a backend), else `custom`.

### Compare

`compare A B` reads each side as a snapshot JSON file when a file with that path exists,
otherwise as the name of a kube context; a missing path with a `/` or a `.json` suffix that names
no kube context is an error. A snapshot file whose [watermark](#verify) does not match is refused
(exit `2`); one without a watermark still loads. A snapshot from a newer topo loads with a
warning, its unknown fields ignored (topo v0.3 and earlier cannot read snapshots from later
versions). `-n NS` compares only that namespace, snapshot files included.
It reports gaps by scope: `cluster`, `app`,
`component`, `image`, `role`, `exposure`, `edge`, `pattern`, `replicas` and, with `compare.ports`
in the config, `ports`. Cluster gaps
(version, node count, architectures) are shown but do not break iso; every other gap does.

| Flag | Meaning |
| --- | --- |
| `--ignore-tags` | compare images by repository only |
| `--ignore-replicas` | do not compare replicas (replicas of HPA-scaled workloads are never compared) |
| `--match-by-name` | match apps by name, ignoring their namespace (`shop-prod` vs `shop-staging`) |

These flags override the config's `compare` section. Images compare equal across spellings
(`nginx`, `nginx:latest`, `docker.io/library/nginx:latest`); `@sha256:` images compare by digest.

Exit codes, for CI: `0` iso, `1` not iso, `2` error.

### Check

`check [A]` reads the `--context` cluster, or A as `compare` reads a side (a kube context or a
snapshot file), and reports four defects the topology already shows:

| Rule | Finding |
| --- | --- |
| `dangling-edge` | an Ingress routes to a Service, or an HPA scales a workload, that does not exist |
| `service-selects-nothing` | a Service has a selector but no workload matches it |
| `service-port-closed` | a Service's `targetPort` (a number, or a name) is not a container port of a workload it selects; not checked for a workload that declares no ports |
| `image-latest` | an image has no tag, or the tag `latest`, and no digest |

Output is `table`, `json` (a list, `[]` when clean) or `yaml`. Exit codes: `0` clean, `1` any
finding, `2` error. A kind skipped for lack of permission makes Services look unselected, and a
Service selecting a per-pod operator label (`strimzi.io/pod-name`) has no `selects` edge, so it is
reported too. Snapshots from topo v0.3 and earlier carry no dangling flag, so `dangling-edge`
finds nothing in them.

### Verify

When stdout is not a terminal (a file or a pipe), `cluster`, `apps`, `app`, `snapshot` and
`compare` hide a watermark in their output (`verify`'s own output carries none):
128 spaces and tabs at the end of the last line, encoding an HMAC-SHA256 of everything before it.
JSON, YAML and Mermaid readers skip that whitespace, and nothing shows when the file is printed.
`verify FILE...` prints, for each file, whether it is unchanged since topo wrote it, was modified,
or carries no watermark. It exits `0` when every file is unchanged and `1` otherwise. If a file
cannot be read, verify stops there and exits `2`: files after it are not checked.

By default the HMAC key is public, so the watermark catches edits and other tools rewriting the
file, not someone who reads this source and recomputes it. To stop that too, set the same secret
in `KUBECTL_TOPO_KEY` when writing, when verifying, and when running `compare` on snapshot files: a
file checked with a different key (or none) reads as modified, so `verify` reports it modified and
`compare` refuses it (exit `2`). An editor that strips trailing whitespace,
or a CRLF conversion, removes the watermark: such a file reports `no kubectl-topo watermark`.

## Configuration

The config file is `--config PATH`, else `$XDG_CONFIG_HOME/kubectl-topo/config.yaml`, else
`~/.config/kubectl-topo/config.yaml`. A missing file at a default location is not an error: the
built-in defaults apply. A `--config PATH` that does not exist is an error (exit code `2`).
A file only needs the keys it changes; lists replace the default list, and `rolePatterns` replaces
only the roles it names.

| Key | Default | Meaning |
| --- | --- | --- |
| `groupBy` | see below | ordered label/annotation keys naming a workload's app; the first one present wins |
| `excludeNamespaces` | `kube-system`, `kube-public`, `kube-node-lease` | namespaces whose resources are left out of apps; not applied with `-n NS`, which always shows that namespace |
| `rolePatterns` | see below | role to image regexes; only `database`, `cache`, `queue` and `frontend` are read |
| `inferCalls` | `true` | infer `calls` edges from Service names in container env and args |
| `output` | `table` | default output format |
| `compare.ignoreTags` | `false` | as `--ignore-tags` |
| `compare.ignoreReplicas` | `false` | as `--ignore-replicas` |
| `compare.matchByName` | `false` | as `--match-by-name` |
| `compare.ignoreKinds` | `[]` | component kinds (for example `HorizontalPodAutoscaler`) left out of compare, with their edges |
| `compare.ports` | `false` | also compare each component's ports (container ports, Service ports), in any order; no flag |
| `compare.accept` | `[]` | gaps that do not break iso, each `{scope, path, reason}`: `path` is a glob where `*` matches one `/`-separated segment, `scope` (optional) the gap's scope, `reason` required; matching gaps move to the report's `accepted` list |

A full example, showing every key with its default value except `compare.ignoreKinds` and `compare.accept`:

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
  ports: false
  ignoreKinds:
    - HorizontalPodAutoscaler
  accept:
    - scope: component
      path: shop/shop/CronJob/report
      reason: the report job runs in prod only
```

## RBAC

topo needs `get` and `list` on exactly these kinds, and nothing on Secrets:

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
  # optional: only read where the CRDs are installed; without these, a warning and the rest still shows
  - apiGroups: [gateway.networking.k8s.io]
    resources: [httproutes, grpcroutes]
    verbs: [get, list]
  - apiGroups: [argoproj.io]
    resources: [rollouts]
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
make integration                  # the binary against a kind cluster it creates and deletes; needs Docker, kind and kubectl on PATH, and skips (still printing ok, exit 0) when one is missing
```

`make integration` never reads your kubeconfig. Set `TOPO_IT_KEEP=1` to keep its `topo-it` cluster for debugging.
[CI](.github/workflows/ci.yml) runs both on every push to `main` and every pull request.

## Development

```sh
make build                        # ./kubectl-topo
make release VERSION=vX.Y.Z       # dist/kubectl-topo_<os>_<arch>.tar.gz for darwin, linux, windows x amd64, arm64
```

`make release` prints the sha256 of each archive. Upload the archives to the GitHub release
`VERSION`, then set `spec.version`, each `uri` and each `sha256` in `.krew.yaml` to match.
Test the manifest locally with:

```sh
kubectl krew install --manifest=.krew.yaml --archive=dist/kubectl-topo_darwin_arm64.tar.gz
```

## License

[Apache License 2.0](LICENSE).
