# Deploy a module package (live)

`module deploy` is the one-shot live installer: it loads one
`PlatformModuleDefinition`, renders its Helm or Kustomize backend,
injects images and platform configuration, publishes the definition
owner, and applies the rendered controller package to one cluster. When
`--instance` is supplied, it also validates and applies the module custom
resource after the controller package. With `--config-dir`, `instance.yaml`
is discovered and applied when present; without an instance file, deploy
retains controller-only behavior.

This recipe writes to a cluster. Shared setup, the pinned `go run`
invocation, connection-safety rules, and the `ODH_TOOLS_REF` pin are
defined in [the module onboarding](../module.md); read it first.

## Prerequisites and inputs

- A lint-clean definition file, or a module source to deploy directly.
  Generate and lint first: see [generate](generate.md) and
  [lint](lint.md).
- Explicit user approval to write to the target cluster, and a named
  target. Never assume which cluster a kubeconfig points at: confirm
  it with the same connection flags you will pass to deploy.
- The target namespace must already exist. Deploy does not create it.
- Prerequisite APIs the package depends on (for example cert-manager)
  must already be installed — deploy applies only what the definition
  renders plus the definition owner, platform ConfigMap, and optional instance.
- RBAC for the invoking identity. Applies are server-side applies, so
  the required verbs are `get`, `create`, and `patch` — never only
  `create`/`update`: CRD establishment polling gets the
  `CustomResourceDefinition`, and with `--wait` the rollout
  observation gets the controller Deployments. Concretely: `get`,
  `create`, and `patch` on the cluster-scoped
  `CustomResourceDefinition` and `PlatformModuleDefinition` objects;
  `get`, `create`, and `patch` on every rendered package resource —
  namespaced kinds (Deployments, ServiceAccounts, Roles,
  RoleBindings, ConfigMaps) in the target namespace, and
  cluster-scoped kinds (ClusterRoles, ClusterRoleBindings, and the
  module's own CRD) cluster-wide.
- The controller image referenced by the definition must be pullable
  by the cluster's nodes. Private registries need an explicitly
  chosen credential approach — do not embed credentials in the
  definition, the related-images file, or rendered values.
- Values for declared image sources in the definition, the process
  environment, or an optional `--related-images-file`.
- A platform semantic version in the definition or `--platform-version`.

## Invocation

Use the pinned `go run` form with an explicitly configured
`ODH_TOOLS_REF` (a released version or commit accepted by Go; `main` only
while the tools iterate without releases):

```sh
go run "github.com/lburgazzoli/odh-platform-tools/cmd@${ODH_TOOLS_REF:?pin ODH_TOOLS_REF}" \
  module deploy \
  --config <definition.yaml> \
  --instance <instance.yaml> \
  --kubeconfig <kubeconfig> \
  --context <context> \
  --wait
```

Connection flags are inherited from the root command with kubectl
semantics (`--kubeconfig`, `--context`, `--namespace`, auth flags).
The namespace comes from `--namespace`, then the saved namespace,
then the kubeconfig context (which falls back to `default`).

Key flags:

| Flag | Default | Meaning |
|------|---------|---------|
| `--config` / `--module` | required unless `--config-dir` is used | Local module definition file |
| `--instance` | — | Local module instance file; with `--config-dir`, defaults to `instance.yaml` when present |
| `--config-dir` | — | Directory discovering `module.yaml`, `instance.yaml`, and `related-images.yaml` |
| `--platform-version` | `spec.deploy.platformVersion` | Platform semantic version override. Required if the definition omits it. |
| `--related-images-file` | — | YAML file overriding saved image values |
| `--wait` | `false` | Wait for the controller Deployment rollout after apply |
| `--timeout` | `5m` | Overall invocation budget, connection included |
| `--wait-timeout` | `30s` | Rollout wait budget; capped by remaining `--timeout` |
| `--field-manager` | `platform.opendatahub.io` | SSA field manager (≤63 chars, label value) |
| `--monitoring-namespace` | — | Injected as `MONITORING_NAMESPACE` |
| `--platform-type` | `OpenDataHub` | Injected as `ODH_MODULE_OPERATOR_PLATFORM_TYPE` |
| `--output` | `text` | Report format: `text` or `json` |

The saved definition can point to local manifests or a pinned Git tree.

### Related-image resolution

`--related-images-file` takes a YAML file regardless of extension;
dotenv files are not accepted:

```yaml
relatedImages:
- name: RELATED_IMAGE_EXAMPLE_CONTROLLER
  value: quay.io/example/example-controller:v1.0.0
```

- Entry names are case-sensitive and must match the definition's
  `spec.relatedImages` names and `{{VARIABLE}}` image tokens.
- For each name, deploy checks the process environment, the override
  file, then `spec.deploy.imageValues`. An explicitly empty value
  masks lower-priority values.
- Keep operand image values (related images) distinct from the
  controller image: the controller image comes from the definition's
  `spec.controller.deployment.container.image` (literal or
  `{{VARIABLE}}` token); related images become env vars on the
  controller container.

## What deploy writes

In order:

1. **Definition owner.** Deploy applies the embedded
   `PlatformModuleDefinition` CRD (cluster-scoped), waits for it to
   be established, then applies a sanitized copy of your definition
   object.
2. **Rendered package.** The framework deploy action applies the
   rendered resources, with:
   - image env injection (related images, `MONITORING_NAMESPACE`,
     platform type) into the controller containers;
   - a platform ConfigMap named `odh-<definition-name>-config` in the
     target namespace with `data.platformVersion` set to the parsed
     platform version. An existing ConfigMap with that exact
     identity is merged: its data is preserved except
     platform-managed cert-manager keys, which are removed.

3. **Optional module instance.** When an instance file is supplied,
   deploy validates its GVK, name, cluster scope, and absence of
   server-owned metadata, then applies it after the rendered package.

All passes use Server-Side Apply under `--field-manager` with forced
ownership. The default manager is `platform.opendatahub.io`; a custom
one must be a nonempty Kubernetes label value of at most 63
characters.

Deploy is **not atomic and performs no rollback**. The apply pass
continues on per-resource errors and is retried (up to five attempts
with backoff) for retriable server errors, so a failed invocation can
leave partial writes behind. The report names the attempted and
completed stages and whether the apply completed; a missing owner in
the report means the owner identity is unconfirmed, not that nothing
was written. Inspect the cluster before retrying.

## Budgets: overall versus rollout wait

- `--timeout` (default `5m`) is the overall invocation budget,
  including connection setup, rendering, apply, and any wait.
- `--wait-timeout` (default `30s`) is the rollout wait budget used
  only when `--wait` is enabled, and it is capped by the remaining
  overall budget — the first deadline wins.
- `--wait` waits only for the controller **Deployment rollout**.
  Rollout is not module readiness: the module is ready when its
  custom resource reports a ready status, which cannot happen until
  the instance exists. A green `--wait` is permission to continue,
  not success.
- During a wait, one failed observation is a problem, not a verdict:
  polling continues under the wait budget, and a failed wait reports
  the budget outcome plus the most recent observation problem. A
  problem superseded by a later clean observation is not reported.

## Apply the instance separately

Deploy never creates the module CR. After the controllers start,
apply the instance manifest with an explicitly selected target:

```sh
kubectl --kubeconfig <kubeconfig> --context <context> apply -f <instance.yaml>
```

The instance must match the definition's `spec.instance` identity
(name defaults to the definition name; type is the module GVK) and is
typically cluster-scoped. The bundled `examples/helm/instance.yaml`
and `examples/kustomize/instance.yaml` are examples specific to the
tools repository checkout — use your own instance manifest.

## Observable results

- Success: report `status: applied`, confirmed owner identity, and
  with `--wait` a completed wait state. Exit 0.
- Failure: report `status: failed` with attempted/completed stages,
  `applyCompleted`, and a classified failure block; one summary line
  on stderr. Exit 1 for runtime, connection, apply, wait, timeout, or
  cancellation failures; exit 2 for usage, local definition, or
  image-file errors.
- Through `go run`, a nonzero CLI exit normally surfaces as wrapper
  exit 1 with `exit status N` on stderr — preserve the failure, do
  not branch on `$? == 2`. Go compilation and module download time is
  outside the CLI's own timeout.

## Common failures and recovery

| Symptom | Cause | Recovery |
|---------|-------|----------|
| Exit 2, `definition` category | The definition file fails loading or validation | Fix the file; re-run [lint](lint.md) first |
| Exit 2, `invalid-options` | Bad `--platform-version` (not parseable semver) or empty `--field-manager` | Correct the flag value |
| Exit 2, `image-file` category | Malformed related-images YAML, or a required `{{VARIABLE}}` image cannot be resolved | Fix the file or export the value; masked empty values are deliberate |
| Forbidden on CRD or definition apply | Missing cluster-scoped RBAC | Grant the invoking identity CRD and definition permissions |
| Namespace-related apply errors | Target namespace does not exist | Create it (or fix the flag), then re-run deploy; SSA re-apply is the normal repair path |
| ImagePullBackOff after apply | Controller or operand image not pullable by the nodes | Fix the image reference or registry access; re-run deploy |
| Wait failed under budget | Deployment rollout not complete within `--wait-timeout` (capped by `--timeout`) | Inspect the Deployment; raise `--wait-timeout`/`--timeout` and re-run if legitimate |
| Unclear classified message | Raw causes withheld from the summary | Re-run with `--debug` to print the full error chain to stderr |

Partial writes from a failed deploy are repaired by fixing the input
and re-running deploy — SSA re-applies owned fields — but resources
no longer in the rendered set are not pruned by deploy.

## Next step

Apply the instance, then check the running module read-only with
[validate](validate.md).
