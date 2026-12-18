---
name: k8s-launch-kit-deploy
version: 1.3.5
description: "Use this skill when the user wants to deploy generated NVIDIA networking manifests to a Kubernetes cluster using k8s-launch-kit (l8k). Activate for: applying manifests, deploying to cluster, the `l8k deploy` subcommand or the legacy --deploy flag on `l8k generate`, applying generated files, or any mention of pushing l8k output to a live cluster. Even if the user just says 'apply these' or 'push to cluster' after generating manifests, use this skill."
metadata:
  requires:
    skills: ["k8s-launch-kit-shared"]
---

# l8k: Deploy

> **PREREQUISITE:** Read `../k8s-launch-kit-shared/SKILL.md` for install paths, global flags, and output modes.

The Host workflow below uses the default `host` target; `--target host` is
equivalent. For the independent DPU cluster, use the DPF procedure below.

## DPF HBN-BGP

Native HBN eligibility rejects a complete directed ordinary/DF matrix whose
packet-spacing lower bound cannot fit the two-hour maximum. Fewer hosts are not
a completion guarantee. Fresh and resume deployment recheck the actual remaining
deadline before image metadata or discovery probes, and before first deployment
creation after preparation. See [the budget rule](../../docs/user/dpf-deployment.md#run-deployment).

The CLI must read the retained HBN image's manifest/config metadata over
anonymous HTTPS, with only same-origin anonymous Bearer token exchange. Docker
and kubelet pull credentials are not used by this verifier. Basic authentication
or a foreign token realm blocks the command before discovery probes or cluster
changes, including on resume. The early image check proves current metadata
identity/access only; runtime repeats it before accepting traffic results.

The standalone DPF command path is available; the current BF4/HBN-BGP cohort
remains beta. A successful run checks the selected provisioning, BGP, route and
traffic conditions and does not qualify other hardware or release combinations.

Read [DPF deployment](../../docs/user/dpf-deployment.md) and its
[workflow diagram](../../docs/user/dpf-workflows.md#hbn-bgp-deployment).
Run the explicitly selected DPF target with a reviewed generated bundle:

```sh
l8k deploy --target dpf --inventory dpf-discovered.yaml \
  --deployment-files ./hbn-bgp --deploy-timeout 2h --output json
```

Both paths must be explicit. The management Kubernetes cluster, required DPF
foundations and aligned switch fabric are prerequisites. The site file supplies
management kubeconfig and host/BMC/switch access. Launch Kit does not create the
management VM or configure switches. Keep the CLI machine online and able to
reach the management API and selected hosts throughout the operation; selected
host reboots can interrupt access temporarily.

Host `--kubeconfig` and `--overwrite-existing` are rejected; DPF does not support
`--dry-run`. The DPF default and maximum timeout are two hours. It can reimage
selected DPUs, reboot selected hosts and configure their workload PFs, so retain
the user's existing maintenance authorization and exclude competing device
provisioning or firmware operations. The native HBN path requires BMC reset
policy `Never`. The selected release's reset backend must support the freshly
observed DPU model/BMC build before any provisioning effects; discovery support
does not replace the later current-round shutdown/task/copy-state checks.

The adapter refreshes prerequisites, then runs management, tenant, enrollment,
software, service declarations, activation, host networking and runtime stages.
Required unknowns stop dependent effects. A reset needs a measured safe shutdown
and current request; unsupported pre-OS reset confirmation stops explicitly.
`validated` requires the selected multi-host BGP/FIB/ordinary/DF traffic matrix;
one-host `provisioned` is not cross-host validation. JSON is one final stdout
document, including a safe `error` on failure; progress is on stderr. Preserve
the report and partial effects for inspection rather than blindly repeating a
reset. Preserve the reported `namespace/name/UID` operation reference and use
`deploy --target dpf --inventory INVENTORY --deployment-files BUNDLE --resume REF`
for the same initial deployment. Resume loads the exact UID/bundle/management/
namespace/cohort-bound operation before assessing fresh prerequisites. If its
unchanged operator configuration is temporarily not Ready, restoration waits
within the remaining deployment deadline and rechecks the complete management
bootstrap before dependent work. A stop reports its finite preparation reason in
result checks, the execution report and progress output; preserve current state
before deciding on another explicit resume. It verifies
current resources, credentials and tenant API ownership instead of requiring its
own enrolled devices or tenant to be absent. Owned host addresses require the
original inspect-only transaction and current allocation; extra addresses and
default routes still block. Owned route prefixes require exact current allocation
identity and every next hop on that allocation's own LLDP-corroborated DPU uplinks;
unknown, foreign, mixed and overbroad paths block. Kernel nexthop references
require stable complete path observations; inspect the recorded allocation,
uplink or path reason and preserve existing routes on a stop. Physical, switch, storage,
access and compatible operator checks remain required. Raw initial-deployment
checks stay in the discovery report; execution records `OWNED_RESUME_*` proof.
Selected HBN hosts require current OS-reported no-VM classification from the
supported systemd detector and direct PCI/physfn management ancestry; missing or
unknown classification stops before effects.
A pending owned reset can temporarily remove selected host PF interfaces. Resume
must still prove current device/host identity and separate measured management
paths. It collects strict current host, backend and cabling facts again after
activation before host networking or traffic. Do not manually reset a host to
clear discovery failures. Before-activation artifact-origin checks remain;
after activation, source inputs and current owned software receipts are checked
without downloading the same large origin artifacts again.
Transient SSH negotiation during an already-requested reboot stays within the
remaining wait and never retries the action. Inspect the recorded safe SSH cause
when completion remains uncertain.
Host workload network configuration and inspect-only recovery use the remaining
deployment deadline; SSH connections and prerequisite reads retain their shorter
request timeout. An unconfirmed transaction remains blocking with a safe cause
in the report. It may have completed remotely: preserve the operation and use
explicit resume to inspect its exact saved transaction, never to replay it.
Every failed standalone DPF deployment result reports `error.transient: false`.
Inspect the report and current resource/device state before recovery; when safe,
resume explicitly with the recorded operation reference and unchanged inputs.
Never automatically replay a stopped deployment, even when its cause looks
temporary.
Controller transitions can briefly leave the selected activation view incomplete.
The CLI waits within its deadline for a complete current cohort before claiming
or requesting another host reset; an incomplete observation never grants effect
permission. Read errors and identity/ownership conflicts still stop execution.
Do not clean up recorded operation resources to satisfy standalone discovery's
vacancy checks. Resume observes existing reset claims and inspects completed
host transactions; uncertain effects remain action-required. A late runtime failure repeats the complete fresh matrix
without reimaging or replaying completed host configuration. Do not edit claims
or checkpoints, change the bundle, or infer completion from Ready alone.
When the expected tenant Node is absent, deployment verifies current bootstrap credentials before a requested reset, before acknowledgment and while waiting for initial registration. Missing, expired or unverifiable credentials require [owner-coordinated recovery](../../docs/user/dpf-deployment.md#recover-from-unavailable-bootstrap-credentials); preserve existing claims and requests. Resume never rotates credentials or extends their lifetime. Expected-name presence excuses only this credential inspection, not Node ownership or Ready checks.

DPF deployment finishes with the full standalone validation engine and requires
all required checks, successful HTML publication and a saved final deployment
record for `validated`.
One-host `provisioned` permits only the explicit cross-host coverage gap.
Standalone validation is available for independent current-state checks:

```sh
l8k validate --target dpf --inventory dpf-discovered.yaml \
  --deployment-files ./hbn-bgp
```

The root DPF pipeline and generate `--deploy` remain unavailable.
The following Network Operator instructions apply to Host.

## Host deployment
The CLI snapshots deployment arguments and runs the standalone Host deploy
service through the target registry; command syntax and apply ordering are
unchanged.

Apply previously generated NVIDIA networking manifests to a Kubernetes cluster.
Use `docs/advanced/deployment.md#before-applying` for the ownership, artifact
review, and preview sequence; resolve preflight conflicts before a real apply.

Deploy loads and validates the entire flat artifact directory before Helm,
preflight remediation, or apply. Only exact `values.yaml` is Helm input;
`values.yml` and case variants must be renamed. Malformed or duplicate
resources fail with source details and exit code 2.

An NCP bundle gets a secondary-network ownership check before Helm or
remediation, refreshed before every NCP apply, including disappearance retries.
Retries retain desired component intent independently of API responses and use
the configured worker set for external installer coverage. Foreign installer collisions and removal
of a live managed section block deployment, including overwrite/dry-run. External
health non-detection or denied optional reads remain unverified; failed mandatory
NCP inspection blocks. Overwrite also protects differently named NCP deletion
candidates with managed sections, even when their installer is absent; candidates
are refreshed before any delete and checked by UID/resource-version preconditions.
Policy strays without either managed section retain normal remediation. See [ownership guard](../../docs/advanced/deployment.md#secondary-network-ownership-guard).

Before writes, NV-IPAM IPPool subnets are checked against authoritative
`cluster.podCIDRs`/`cluster.serviceCIDRs` or fresh observations (OpenShift
Network pod ranges when served, else Node pod ranges, and ServiceCIDRs), plus
all Node InternalIPs. Overlaps and failed mandatory reads block dry-run,
overwrite and external Helm too. Missing pod ranges warn by Node name; an absent
ServiceCIDR API warns, whereas an empty served API fails. Read
[the collision policy](../../docs/reference/configuration.md#cluster-address-overrides).
Observations are per-deploy, not persisted as authoritative configuration.

Before Helm/remediation/writes, affected SR-IOV policy and IPPool selectors must
match exactly the worker union referenced by intended source metadata. Node-list
permission errors, extra/missing nodes, duplicate IDs/workers, mixed empty/full
inventories and annotated resources without resolved source config block deploy.
Overwrite and dry-run cannot bypass this. Legacy multi-source inventory needs
regeneration; a single source is unambiguous. All-empty preset/manual inventory
retains a visible target-scope-unverified warning and strict PF readiness.
Checks repeat before affected apply/reapply and against live selectors while waiting.
Temporary live-scope read failures retry within the deployment budget, without
evaluating readiness until inspection succeeds. Denied reads, invalid metadata
and scope mismatches remain terminal; pre-write checks continue to block writes
when inspection fails.

## Usage

The standalone subcommand (preferred):

```bash
l8k deploy [--deployment-files <DIR>] [--kubeconfig <PATH>] [--dry-run]
```

`l8k deploy` reads YAML files from `--deployment-files` (default `./deployment`) and applies them in dependency order. It auto-prefers `<DIR>/network-operator/` (the layout `l8k generate` produces) and falls back to `<DIR>` itself.

When the deployment directory contains a `values.yaml` (the `l8k generate` profile renderer emits one per profile), Phase 0 runs first: the Helm Go SDK installs (or upgrades, with `--overwrite-existing`) the `nvidia/network-operator` chart in the namespace from `networkOperator.namespace`. The chart version and Helm repo URL come from the embedded release catalog selected via `--network-operator-release`. Phase 0 is skipped silently when `values.yaml` is absent — backward compatible with users managing the chart out of band.

`networkOperator.skipHelmChart: true` or
`--skip-network-operator-helm` explicitly skips Phase 0 and its Helm
chart-version/values preflight checks even when an external bundle has a
`values.yaml`. Component-version and stray-resource preflight checks plus all
manifest apply phases remain enabled.

When `networkOperator.imagePullSecrets` is non-empty, l8k reads the named
Docker Secrets from the operator namespace and uses compatible credentials to
authenticate both the Helm repository index and chart archive requests. The
Secret must exist before Phase 0, and the kubeconfig must allow `get secrets`.
l8k never logs or persists the credential. It sends credentials only to an
exact matching chart host, with one intentional NGC mapping from `nvcr.io` to
`helm.ngc.nvidia.com`; unrelated registry credentials are not forwarded.

Network Operator 26.1+ requestor mode is a Helm-level change: the generated
values add Network Operator Deployment environment variables and enable the
SR-IOV external drainer where applicable. Applying only the generated CRs
cannot enable requestor mode. When upgrading an existing release whose values
differ, pass `--overwrite-existing`; otherwise l8k intentionally stops at the
values conflict.

The legacy one-shot form (still supported, useful when you want to generate and apply in a single step):

```bash
l8k generate --user-config <CONFIG> --fabric <FABRIC> --deployment-type <TYPE> --deploy [--kubeconfig <PATH>]
```

## Flags

| Flag | Required | Description |
|------|----------|-------------|
| `--deployment-files` | — | Directory with manifests to apply (default `./deployment`) |
| `--kubeconfig` | — | Path to kubeconfig with cluster-admin access (falls back to `$KUBECONFIG`) |
| `--dry-run` | — | Server-side dry-run (`client.DryRunAll`) — cluster validates without persisting |
| `--overwrite-existing` | — | Upgrade conflicting Helm chart/values and delete every reported stray CR in the checked kinds/scopes, even without l8k ownership annotations. Other cohorts and manual resources can be affected; recognized Spectrum-X children are excluded. |
| `--skip-network-operator-helm` | — | Skip Network Operator chart install/upgrade and Helm preflight checks; still deploy the generated CRs. |

## Examples

```bash
# Apply manifests from ./deployment to the cluster reachable via $KUBECONFIG
l8k deploy

# Apply from a specific directory with explicit kubeconfig
l8k deploy --deployment-files /tmp/my-output --kubeconfig ~/.kube/config

# Server-side dry-run before a production apply
l8k deploy --dry-run

# Apply newly generated requestor-mode values to an existing release
l8k deploy --deployment-files ./output --kubeconfig ~/.kube/config \
  --overwrite-existing

# Agent mode
l8k deploy --output json
# Standalone deploy has no success JSON envelope; check its exit status.

# Legacy single-shot: generate + deploy in one invocation
l8k generate --user-config cluster-config.yaml \
  --fabric ethernet --deployment-type sriov \
  --save-deployment-files ./output \
  --deploy --kubeconfig ~/.kube/config
```

## Resource Apply Order

l8k applies resources in dependency order:

1. Install/check Helm and perform preflight as applicable.
2. Apply **NicClusterPolicy**, then wait for readiness.
3. Apply each generated **NicNodePolicy**, waiting for each.
4. For RA3.2, apply the blueprint and wait for current DMSPlanParams host
   bindings before applying NIC templates or rail pools. Dry-run skips the wait.
5. Apply the remaining operational resources, then verify reconciliation.

Example validation files are excluded. Custom `90-workload-*.yaml` files are
operational resources and are applied. Host-device keeps its driver and device
plugin in the singleton NicClusterPolicy and has no NicNodePolicy template.

Deploy/validate prefer `.l8k/resolved-config.yaml` from the bundle unless
`--user-config` explicitly overrides it. Retain that metadata with the files.

Before `--overwrite-existing`, inspect the entire preflight inventory. Stray
checks enumerate the documented kinds cluster-wide or in the operator
namespace, without checking l8k ownership annotations. `--groups` does not
isolate deletion to the chosen cohort. Follow the exact boundary in
`docs/advanced/deployment.md#stray-resource-deletion-boundary`.

## Post-Deploy Verification

During reconciliation, `NicConfigurationTemplate` and
`NicFirmwareTemplate` wait for the operator-populated `status.nicDevices`
list to reflect the current node, NIC type, PCI-address, serial-number, and
part-number selectors. l8k validates only those
named `NicDevice` objects and waits for their corresponding
`spec.configuration` or `spec.firmware` to reflect the current template
payload and for device conditions to observe the current device generation;
unrelated device configuration state does not block deployment. A
`NicConfigurationTemplate` gates on `FirmwareUpdateInProgress` only when the
matched device has `spec.firmware`; configuration-only deployments ignore a
stale firmware condition.

`NicInterfaceNameTemplate` gates verification of the manifests that follow it.
Treat `InterfaceNameMismatch` as retryable because the NIC configuration
daemon can publish that condition while new udev rules are still taking
effect. Start the five-minute retry window only when the first mismatch is
observed; initial device discovery and other ordinary in-progress states stay
unbounded. If every targeted device reaches `InterfaceNameApplied`, continue
verification. If a mismatch persists for five minutes, fail with the
per-device details. A shorter deploy-wide `--deploy-timeout` takes precedence.

During preflight, do not classify `SriovNetworkPoolConfig`,
`SriovNetworkNodePolicy`, or `OVSNetwork` objects labeled with
`spectrumx.nvidia.com/owner-name` as strays. They are child resources generated
and reconciled by the Spectrum-X operator from `SpectrumXRailPoolConfig`, not
manifests owned by l8k. Unlabelled objects of the same kinds remain subject to
the normal conflict check.

```bash
kubectl get nicclusterpolicy -o yaml          # Check policy state
kubectl get nicnodepolicy                     # Per-group state
kubectl get pods -n <operator-ns>             # Verify all pods Running
kubectl get sriovnetworknodestates -A         # Check SR-IOV VF allocation
kubectl get maintenanceoperatorconfigs -A -o yaml # Check global concurrency
kubectl get nodemaintenances -A                # Check active requests
```

For SR-IOV on release 26.1+, verify that the generated Helm values contain both
`operator.maintenanceOperator.useDrainControllerRequestor: true` and
`sriov-network-operator.operator.externalDrainer.enabled: true`. For OFED,
verify `operator.maintenanceOperator.useRequestor: true`. Do not try to enable
these by applying `MaintenanceOperatorConfig` alone.

> [!CAUTION]
> This is a **write** command — confirm with the user before executing on production clusters.

## See Also

- [k8s-launch-kit-shared](../k8s-launch-kit-shared/SKILL.md) — Global flags and exit codes
- [k8s-launch-kit-dryrun](../k8s-launch-kit-dryrun/SKILL.md) — Preview before deploying
- [k8s-launch-kit-clean](../k8s-launch-kit-clean/SKILL.md) — Remove an installed deployment
- [k8s-launch-kit-troubleshoot](../k8s-launch-kit-troubleshoot/SKILL.md) — Debug deployment failures

## OpenShift

OpenShift deploy requires certified operator installations, uses OLM CSV/API checks, and configures existing operators. Helm values in the deployment directory are rejected. IPPool dry-run checks may be deferred until NCP installs NV-IPAM.

The NCP readiness gate excludes non-ready Multus/CNI applied states only when
both desired and live specs leave those components external and every configured
component has ready status. Missing coverage and other component failures retain
the aggregate error/progress state. Unknown/malformed evidence and policy-level
reasons retain the aggregate verdict.
Ownership and post-apply observation guards still apply. The
[validation guide](../../docs/user/validation.md#external-networking-prerequisites)
describes the shared classifier and report evidence.

Deploy consumes the generated `04-cni-sysctl-allowlist-patch.yaml` before other
operator configuration writes and network apply, regardless of filename order.
It patches `openshift-multus/cni-sysctl-allowlist`, appending missing
entries from that artifact while preserving
site entries and other ConfigMap fields. Requires get/patch permission and an
existing ConfigMap; inspection or patch errors stop deploy. Server-side dry-run
is honored. The shared platform configuration persists through cleanup, and
node propagation/pod attachment still require workload validation.
Use `docs/user/openshift.md` for the operator ownership and acceptance workflow.

## Standard NIC tuning

`nicConfigurationOperator.deployNicConfigurationTemplate` defaults to true.
Set it to false or pass `--deploy-nic-configuration-template=false` to opt out;
explicit YAML and CLI false values are preserved.
Root, generate and discover accept `--deploy-nic-configuration-template[=false]`.
It enables NCO independently of interface naming and renders per-source,
east-west PCI-scoped templates for standard SR-IOV, RDMA-shared and host-device
profiles on k8s/OCP. VF count comes from `sriov.numVfs`; link type comes from
`profile.fabric`. Ethernet gets DSCP trust and priority-3 PFC; InfiniBand omits
RoCE tuning. Spectrum-X keeps its dedicated required templates independently
of this standard-profile toggle. Only SR-IOV disables the Mellanox
plugin (Helm values on k8s, additive `disablePlugins` merge on OCP). Kubernetes
external Helm owners must configure that plugin themselves.

Deploy and validate consume the generated template and require all matched
NicDevices to report current `ConfigUpdateInProgress=False` with reason
`UpdateSuccessful`; stale/partial status waits and failures surface. Opting out
does not restore applied NIC settings. On k8s, omitted templates (also for
unselected groups) block deploy preflight unless `--overwrite-existing` is used,
which deletes them. OCP preserves existing templates and disabled plugins.
Generation rejects inventory with selected and excluded ports on the same PCI
device. Review whole-NIC scope, including ports absent from inventory, and qualify
runtime RoCE support for the installed NCO/DOCA/RHCOS versions before live use. See `docs/reference/configuration.md#nic-configuration-and-naming`.

## RA2.4 API compatibility

For RA2.4/RA3.1 NIC templates, deploy checks the live NCO CRD after NCP/NNP bootstrap
and before applying the doSPCX ConfigMap or NIC templates. The manifest's served
API version must define platformType as a string; missing APIs and failed
inspection stop deployment. This check also covers standalone/configless deploy,
external Helm, overwrite and dry-run. Dry-run cannot install dependent CRDs.
Read access to the cluster-scoped NCT CRD is required. Existing Helm, preflight
remediation and policy-bootstrap effects are retained if the check fails.
See `docs/user/spectrum-x.md#ra24-dospcx-profile` for compatible-build requirements.
