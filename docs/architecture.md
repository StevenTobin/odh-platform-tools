# Architecture

The tools binary provides six module commands. `cmd/` wires Cobra
commands to action functions; each subcommand package owns its
default service composition (`Action`), and `cmd/main.go` wires the
command group's Actions. `pkg/` holds the reusable services and never
imports Cobra.

## Package map

| Package | Responsibility |
|---------|----------------|
| `cmd/main.go` | Root command, signal→context, exit-code contract, namespace flag scoping |
| `cmd/module` | `module` command group; each subcommand exposes `Run` and a default `Action` |
| `cmd/module/lint` | `module lint` command, report output, exit classification |
| `cmd/module/sourceflags` | Generation source and inference flags |
| `cmd/module/deploy` | `module deploy` command, report output, exit classification |
| `cmd/module/generate` | `module generate` command, result output, exit classification |
| `cmd/module/mock` | `module mock` command, option validation and cluster connection |
| `cmd/module/validate` | `module validate` command, report output, exit classification |
| `cmd/module/undeploy` | `module undeploy` command, report output, exit classification |
| `pkg/module/api` | Related-image types and the platform status object and list |
| `pkg/module/api/v1alpha1` | `PlatformModuleDefinition` API, Scheme, generated deepcopy |
| `pkg/module/loader` | Decode one definition document (unknown fields dropped) + placement defaults |
| `pkg/module/renderer` | Render engine: backend selection, ordering, cancellation, reserved-resource guard |
| `pkg/module/renderer/helm` | Helm backend (chart + literal values) |
| `pkg/module/renderer/kustomize` | Kustomize backend |
| `pkg/module/renderer/source` | Manifest path resolution shared by backends |
| `pkg/module/linter` | Lint action: load → render → checks |
| `pkg/module/source` | Source location model: classification, parsing, resolution, safe display |
| `pkg/module/source/git` | Commit-pinned anonymous HTTPS Git acquisition into an in-memory tree |
| `pkg/module/source/image` | Registry image provenance inspection (Konflux `git.url`/`git.commit` labels) |
| `pkg/module/generator` | Generate action: strict discovery → minimal document → create-once publish |
| `pkg/module/generator/values` | Helm values boundary: file plus ordered set expressions → JSON literals |
| `pkg/module/linter/checks` | Check composition (`And`, `Default`) |
| `pkg/module/linter/checks/{types,deployments,crd}` | Manifest checks |
| `pkg/module/deployer` | Deploy orchestration: apply pipeline and completed deployment settings |
| `pkg/module/deployer/adapt` | Image/env injection and platform-config ConfigMap; framework ownership bridge |
| `pkg/module/deployer/cluster` | Connection and namespace resolution from a REST config getter |
| `pkg/module/deployer/images` | Related-image snapshot from YAML and the environment |
| `pkg/module/installation` | Live-installation lookup: definition by name, recorded deployment settings, backing module CRD resolution |
| `pkg/module/mock` | Foreground framework controller, scoped watches, condition and release reporting |
| `pkg/module/undeployer` | UID-preconditioned instance, CRD, and definition teardown |
| `pkg/module/validator` | Live read-only validation: pure check evaluation over one observation snapshot, bounded polling service, no mutation |
| `pkg/module/errors` | Module error taxonomy (category sentinels) |
| `pkg/k8s` | Shared K8s helpers: GVK identity, resource decode, containers |
| `pkg/k8s/{configmap,deployment,crd}` | Typed builders/customizers, CRD establishment wait |
| `pkg/util/{exit,jq,option,retry,budget}` | Shared command exit contract, JSON path checks, functional options, bounded retry, deadline budget |
| `config/crd` | Embedded generated CRD manifest |
| `tests/{integration,e2e,support}` | Offline integration and live e2e suites |

## lint pipeline

```
input   load local --config
  → render (renderer.Render, offline; remote sources render over the
    in-memory acquired tree)
  → checks (types, deployments, crd)
  → report (text|json on stdout)
```

No cluster access at any point. Remote sources open Git or registry
connections during acquisition, but never contact a cluster.

## generate pipeline

`Generator` infers one definition from a local or remote source:

```
resolve  source locator (positional directory or --source), backend
         detection, output destination
         (Helm destinations inside the chart need a .helmignore rule)
values   optional file plus ordered set expressions → JSON literals
render   bootstrap pass (neutral release name, empty GVK)
discover one CRD with one served storage version → GVK and name;
         one Deployment → manager/sole main container, mandatory
         named init selection
render   final pass under the inferred name and GVK; drift rechecked;
         remote sources render through the source base inside the
         acquired tree — no scratch definition is written
validate reserved-resource guard plus the lint checks
publish  minimal document (loader-defaulted fields omitted) to
         stdout, or a create-once 0600 file; remote sources save the
         canonical commit-qualified Git locator as the manifest path
```

The emitted document omits exactly the fields the loader defaults, so
reloading it yields the definition the generator validated.

## deploy pipeline

```
load    read the local definition and resolve deploy settings and image values
render  render in the deployment namespace and adapt the payload
apply   publish the definition, clear its previous deployment record,
        apply the payload, then write the completed settings record
wait    optionally observe the controller Deployment rollout
```

The framework deploy action applies resources and assigns ownership.
The bridge excludes Namespaces and CRDs from framework ownership.
Callers serialize mutating operations on a development cluster.

## validate pipeline

Read the definition and completed deployment record by name. Each poll
observes the module custom resource, recorded controller Deployments,
and platform ConfigMap, then evaluates the platform contract. One
overall deadline bounds all reads and polling.

## undeploy pipeline

Resolve the definition and its exact backing CRD. Delete and wait for
the selected instance, the CRD (unless preserved), and the definition
in that order. The definition uses foreground deletion for owned
resources. UID preconditions protect the direct targets. The definition
remains available for retries until the previous stages finish.

## Mock controller

Each controller registers the shared platform status object and its list
in a fresh scheme under the discovered GVK. It watches that module type
and the named ConfigMap in the resolved controller namespace. A
ConfigMap change queues the module instance through the same framework
reconciler as a module annotation change.

The action reads the condition annotation and platform version and
supplies the current dependent conditions and release; input failures
return classified errors, so the framework reports provisioning failure
and retries instead of the controller synthesizing failure conditions.
The framework reports the actual pipeline result as
`ProvisioningSucceeded`, drops stale conditions, and derives `Ready`
and phase. The post-status hook stamps the automatic observation
metadata — generation and transition times — before the framework
applies status. The controller leaves the instance spec
and lifecycle to the caller. [Mock status contract](mock.md#conditions-and-platform-version)

## Design rules

- `pkg/` never imports Cobra; commands configure options and call actions.
- The render engine owns backend selection, apply-ordering, cooperative
  cancellation, and the reserved-resource guard; backends only wrap native
  Helm/Kustomize renderers.
- Errors are classified by `pkg/module/errors` category identity
  (`errors.Is`), never by message text; commands map categories to exit
  codes (0 success, 1 runtime/cancellation, 2 usage/definition).
