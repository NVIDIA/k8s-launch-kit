<!--
SPDX-FileCopyrightText: Copyright 2026 NVIDIA CORPORATION & AFFILIATES
SPDX-License-Identifier: Apache-2.0
-->

# OpenShift host deployments

This procedure prepares **SR-IOV Ethernet RDMA** on an existing OpenShift cluster. Operators can be installed externally or through generated OLM install artifacts. Other standard OpenShift profiles are preview workflows: confirm runtime support for the selected hardware, operator release and profile before use. Spectrum-X has no OpenShift variant. The example uses Network Operator release `26.7`; choose an operator release compatible with your OpenShift version and hardware.

## Before you start

Before deployment, install the certified [NVIDIA Network Operator for OpenShift](https://docs.nvidia.com/networking/display/kubernetes2670/openshift/deployment-guide-openshift.html), the [Red Hat SR-IOV Network Operator](https://docs.redhat.com/en/documentation/openshift_container_platform/4.22/html/networking_operators/sr-iov-operator), [Node Feature Discovery](https://docs.redhat.com/en/documentation/openshift_container_platform/4.22/pdf/hardware_accelerators/index), and [NVIDIA Maintenance Operator](https://github.com/Mellanox/maintenance-operator#deployment) through their own installation workflows or use the [generated OLM install artifacts](#generate-operator-install-artifacts-optional). SR-IOV profiles require the SR-IOV operator. All OpenShift profiles require the other three. Confirm release compatibility with the operator owners. Launch Kit configures those installations; it does not install their Helm charts. Before deployment, check the successful CSVs, required APIs, and the NVIDIA Network Operator OLM Subscription. The Subscription may have any name if its `spec.name` selects the NVIDIA package. Launch Kit persists maintenance settings through it, and configuration changes can roll controllers.

```bash
oc config current-context
oc get nodes -o wide
oc get csv -A
oc get subscriptions.operators.coreos.com -A
oc api-resources | grep -E 'NicClusterPolicy|SriovNetworkNodePolicy|NodeFeatureDiscovery'
l8k version
```

Confirm permission to run privileged discovery, create the generated resources, and later create temporary validation namespaces and SCCs. Obtain approved worker/PF scope, switch settings, unused addressing, VF capacity, MTU, and maintenance limits from the site owners. See [deployment planning](profiles.md#check-prerequisites-and-site-inputs). Resolve failed CSVs, absent APIs, and admission restrictions with the operator owners before deployment. Discovery can run before these operators are installed.

For `profile.ignoreARP: true`, Kubernetes and OpenShift emit the same tuning
parameters: `arp_ignore=1`, `arp_announce=2`, and `rp_filter=0` under both
`net.ipv4.conf.all` and `net.ipv4.conf.IFNAME`.

Generation writes `network-operator/04-cni-sysctl-allowlist-patch.yaml` when
`ignoreARP` is enabled. This ConfigMap patch contains only the six matching `ignoreARP` expressions
in `data["allowlist.conf"]`. It is generated once for all selected groups and
namespaces, and can be inspected or edited before deployment.

During OpenShift deployment, Launch Kit consumes that artifact before changing
SR-IOV, maintenance, NFD, or Subscription configuration and before applying
network resources. It merges only the artifact's allowlist entries into the
existing `openshift-multus/cni-sysctl-allowlist` ConfigMap. Existing site entries,
comments, other data keys, and metadata are preserved; the generated metadata
does not transfer ownership of the platform ConfigMap. Deploy retries conflicting patches against the latest ConfigMap. Validation checks
that the artifact's entries are present, allowing additional site entries.

The deploying identity needs **get and patch** permission on that ConfigMap.
The ConfigMap must already exist; missing resources and API/RBAC errors stop
deployment. `--dry-run` uses a server-side dry-run patch and does not persist it.
Generation alone does not patch the cluster. Kubernetes rejects this OCP-specific patch, and bundles without the patch
do not touch this OpenShift resource. After removing the deployment’s networks, clean subtracts the entries listed in the generated patch and preserves unrelated site entries.

```bash
oc -n openshift-multus get configmap cni-sysctl-allowlist -o yaml
```

When applying generated manifests outside Launch Kit, the cluster administrator
must merge the generated patch entries before workloads attach their networks.
Directly applying the ConfigMap manifest can replace `allowlist.conf` and remove
site entries; use Launch Kit deploy for the additive merge. Follow
[Red Hat's sysctl allowlist procedure](https://docs.redhat.com/en/documentation/openshift_container_platform/4.20/html/nodes/working-with-containers).
A successful ConfigMap patch does not prove propagation to each node or successful
pod attachment; verify those during workload validation.

### Generate operator-install artifacts (optional)

By default Launch Kit expects the required operators to be installed out of band.
Discovery works before installation and saves `discoveredOCPOperators` with each
operator's namespace, observed CSV name and version, and any prerequisite issue.
Missing or not-ready operators produce warnings. Permission, transport, and
ambiguous identity errors during readiness inspection stop discovery.

Generation stops on recorded unmet prerequisites for required operators unless
`--manage-operators` or `ocpOperatorInstall.manage: true` enables OLM install
artifacts. After external installation or repair, rerun discovery to refresh the
snapshot. Older or manual configurations without observations still support
offline generation. Deployment checks live readiness independently.

Discovery also refreshes existing Subscription and OperatorGroup identities and
cleanup retention in `ocpOperatorInstall`. An install-planning problem, such as a
selector-based OperatorGroup, is recorded without blocking unmanaged discovery.
Resolve it and rerun discovery before generating operator-install artifacts.

Pass `--manage-operators` to `discover` or `generate` to enable OLM
install-artifact generation — one `Namespace`, one `OperatorGroup` per unique namespace,
and one `Subscription` per operator — into the bundle as
`00-operator-namespaces.yaml`, `00-operatorgroups.yaml`, and
`00-subscriptions.yaml`. Every supported OpenShift profile supports this option.

With operator management enabled, `discover` reads each operator's channel,
catalog source, and source namespace from its OLM `PackageManifest`. The NVIDIA Network Operator channel is pinned to
the release-specific channel named for `networkOperator.selectedRelease` (e.g.
`v26.7`), so Automatic upgrades stay on that line instead of following a moving
channel such as `stable`. Discovery fails when no such channel exists, or
when a package resolves ambiguously to more than one catalog. Without a prior
`discover`, `generate` fills offline defaults: the Network Operator uses the
release-specific channel for `selectedRelease`, the other operators use `stable`,
and catalogs default to the certified/Red Hat sources — confirm them before
applying.

The Subscriptions use `installPlanApproval: Automatic`, so OLM applies updates
within the subscribed channel in place; changing an operator's channel or
`selectedRelease` and re-applying upgrades the installed operator to that line
rather than holding at the previous version.

By default, Launch Kit does not install operators during `deploy`: apply the three
artifacts first, wait for the CSVs to reach `Succeeded` and their CRDs to be
established, then run `deploy`. If `deploy` runs before the operators are ready, it
stops and points back to these artifacts.

Alternatively, `deploy --install-operators` applies the generated install
artifacts (Namespace, then OperatorGroup, then Subscription) and waits for the
operators to become ready before continuing. The wait is bounded by
`--deploy-timeout`; `--dry-run` previews the apply and skips the wait. A dry run
installs nothing, so it still stops at the operator readiness check when the
operators are not installed yet; preview the remaining bundle once they are. Existing
installations are reused rather than duplicated, since discovery adopts their
Subscription and OperatorGroup names.

When discovery finds an existing externally managed Subscription or OperatorGroup,
it marks the generated install manifest for retention during clean. Offline
generation and older bundles cannot establish who first created a matching
installation. For a new installation, use `oc create -f` on the generated
install files so an existing object is reported instead of being adopted.
If an older or offline install manifest was applied over an external installation,
review the cleanup targets. Set `nvidia.kubernetes-launch-kit.ocp-clean-retain: "true"`
on that Subscription or OperatorGroup before confirming cleanup.

## 1. Discover the intended workers

Prepare a site-owned seed configuration. This illustrates the required scope, **not** a complete hardware inventory; discovery supplies NIC and GPU details. Replace the worker names and namespaces with site values:

```yaml
flavor: ocp
networkOperator:
  namespace: nvidia-network-operator
  selectedRelease: "26.7"
sriov:
  operatorNamespace: openshift-sriov-network-operator
nfd:
  operatorNamespace: openshift-nfd
  configurationName: nfd-instance
maintenance:
  operatorNamespace: nvidia-maintenance-operator
networkNamespaces:
  - rdma-workloads
clusterConfig:
  - identifier: worker-a
    workerNodes: [worker-a]
    nodeSelector:
      kubernetes.io/hostname: worker-a
  - identifier: worker-b
    workerNodes: [worker-b]
    nodeSelector:
      kubernetes.io/hostname: worker-b
```

The seed entries identify workers for discovery. Discovery replaces them with hardware groups and assigns each group a node selector. A group can contain multiple workers. Preserve the seed file and merge live hardware into another file:

```bash
l8k discover --flavor ocp \
  --user-config ./cluster-config.yaml \
  --save-cluster-config ./discovered-cluster-config.yaml
```

Review workers, PFs, rails, labels, profile, release, namespaces, and `discoveredOCPOperators` in the discovered file. Set site-approved IP ranges, gateways, driver settings, and maintenance budget before generation; discovery cannot prove that a default range is unused elsewhere.

## 2. Generate and review

When discovery reports unmet operator prerequisites, include `--manage-operators`
to generate their installation resources.

```bash
l8k generate --flavor ocp --manage-operators \
  --user-config ./discovered-cluster-config.yaml \
  --fabric ethernet --deployment-type sriov \
  --save-deployment-files ./ocp-deployment
```

If all required operators were ready at discovery and are managed externally,
omit `--manage-operators` to generate only their configuration. Apply generated
operator-install resources and wait for readiness before deploying the bundle.

Compatible groups with the same GPU type and east-west rail count share a pool, network, drain pool, and validation DaemonSet across their exact worker union. Hardware policies follow the same render scope as Kubernetes: one per compatible bucket, or one per selected source group for a strict subset. A group with multiple workers does not produce one policy per hostname. Groups with different rail counts get distinct networks. SR-IOV CRs live in the Red Hat operator namespace; NV-IPAM pools live in the NVIDIA operator namespace. The `SriovNetwork` creates NADs in requested workload namespaces and requests `openshift.io/<resourceName>`. The drain pool carries `maintenance.maxUnavailable` to Red Hat's native drainer.

Launch Kit sets NFD PCI `deviceLabelFields` to `[vendor]`, replacing the old field selection while retaining other NFD sources and PCI class whitelists. Review this change with the NFD owner. The Red Hat operator uses native draining; the NVIDIA external SR-IOV drainer integration is unavailable in that build. On a single control-plane cluster (`controlPlaneTopology: SingleReplica`), discovery sets `sriov.disableDrain: true` unless the field is already set, so SR-IOV reconfiguration does not wait on a drain that cannot finish. The Maintenance Operator coordinates supported driver operations.

Keep `ocp-deployment/.l8k/resolved-config.yaml` with the generated manifests. Check the `NicNodePolicy` and `SriovNetworkNodePolicy` selectors and PCI addresses against every worker they target. Also check the `SriovNetworkPoolConfig`, `SriovNetwork`, NV-IPAM pools, resource names, namespaces, NFD change, and any custom workload. OpenShift output must have no `values.yaml`; if one remains, regenerate into a clean directory with `--flavor ocp`. The generation [bundle checklist](../advanced/generation.md#review-the-bundle) gives the common review points.

If `profile.ignoreARP` and source-based routing are enabled, each secondary
network's `metaPlugins` should contain interface-only `tuning` sysctls
followed by `sbr`. Check that no `net.ipv4.conf.all.*` key appears there.

For standard profiles, `--deploy-nic-configuration-template` opts into
[host NIC tuning](../reference/configuration.md#nic-configuration-and-naming).
It enables NCO and emits per-source NIC configuration; Ethernet includes RoCE
QoS, InfiniBand does not. Only SR-IOV adds `mellanox` to
`SriovOperatorConfig.spec.disablePlugins`, retaining other disabled plugins.
RDMA-shared and host-device do not change that setting. This new path has offline
coverage only; qualify runtime tuning with the site's NCO/DOCA/RHCOS releases.

## 3. Preview and deploy

```bash
l8k deploy --flavor ocp --deployment-files ./ocp-deployment --dry-run
```

Review admission and preflight findings. Server dry-run neither waits for reconciliation nor proves traffic. After approval, apply the same bundle:

```bash
l8k deploy --flavor ocp --deployment-files ./ocp-deployment
```

If the operator, admission, or SR-IOV node state fails, retain the bundle and inspect the failed CSV/Subscription, controller events, and [stage-specific checks](troubleshooting.md).

## 4. Validate and decide

```bash
l8k validate --flavor ocp --deployment-files ./ocp-deployment --wait 10m
```

Read `ocp-deployment/k8s-launch-kit-validation-report.html` against the [acceptance outcomes](validation.md#acceptance-outcomes). Platform-managed Multus and CNI plugin installer checks are reported as **UNVERIFIED** and do not fail validation; NCP ownership and readiness checks still apply. Use the connectivity results to assess runtime behavior; see [external networking prerequisites](validation.md#external-networking-prerequisites).

Validation creates temporary `l8k-validation-*` namespaces per workload namespace, copies required NADs and image pull secrets, and creates a validation ServiceAccount, narrow SCC, Role, RoleBinding, and example DaemonSets. It needs namespace/SCC creation and source NAD/secret read permission. An OpenShift run fails if resources are still reconciling and connectivity cannot run, no tests are planned, or a selected family has no gating test. The tool normally removes these test resources; `--keep` retains them for inspection. Record skipped families and missing worker/rail endpoints before accepting the result.

## Remove the intended resources

Use the original deployment directory to remove the configuration and restore recorded changes to shared operator settings.

```bash
l8k clean --flavor ocp --kubeconfig ~/.kube/config \
  --deployment-files ./ocp-deployment --clean-timeout 45m
```

Review the displayed identities and any retained settings in the result. Clean deletes the NFD instance if its live worker rules exactly match the manifest. When the live configuration has extra rules, clean patches out the manifest’s PCI entries and preserves the instance. For a bundle generated with `--manage-operators`, clean also uninstalls its managed operators once their consumers are gone. Externally installed operators and validation example workloads are preserved. If validation was interrupted, inspect its `l8k-validation-*` namespaces separately. See [OpenShift configuration rollback](cleanup.md#openshift-configuration-rollback) for ownership, wait and retry behavior.
