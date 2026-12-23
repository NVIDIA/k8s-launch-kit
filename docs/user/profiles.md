<!--
SPDX-FileCopyrightText: Copyright 2026 NVIDIA CORPORATION & AFFILIATES
SPDX-License-Identifier: Apache-2.0
-->

# Plan your deployment

A profile maps discovered hardware and user intent to a complete set of Kubernetes manifests. Profile selection is driven by `profile.fabric`, `profile.deployment`, `profile.multirail`, and optional Spectrum-X settings.

Fabric describes the physical transport (`ethernet` or `infiniband`). Deployment type describes how Kubernetes exposes that transport to workloads (`sriov`, `rdma_shared`, or `host_device`).

Decide the platform, operator ownership, and site network inputs before using
the [first deployment walkthrough](quick-start.md). Hardware discovery can
describe NICs; it cannot determine whether a subnet is free, a switch fabric is
configured, or a maintenance window is acceptable.

## Choose a platform and operating model

| Environment | Who installs or applies resources | Continue with |
| --- | --- | --- |
| Kubernetes, Launch Kit managed | `l8k deploy` installs or verifies the selected Network Operator Helm release, applies generated custom resources, and waits for reconciliation. | [First deployment](quick-start.md) |
| Kubernetes, external Helm | Your Helm owner installs the Network Operator. Set `networkOperator.skipHelmChart: true`; Launch Kit still generates, applies, and validates custom resources. | [Generation](../advanced/generation.md#skip-network-operator-helm-artifacts) and [Deployment](../advanced/deployment.md#helm-install-or-upgrade) |
| Kubernetes, external resource application | Your controller owns Helm and custom-resource application. Generate and retain the complete bundle; apply only the intended resources in dependency order. | [CI/CD and GitOps](../integrator/automation.md#gitops-pattern) |
| OpenShift | Install the certified NVIDIA Network Operator, Red Hat SR-IOV Network Operator, NFD, and NVIDIA Maintenance Operator separately. Launch Kit configures the installed operators and generates platform-specific resources; it does not install their Helm charts. | [Deploy on OpenShift](openshift.md) |

The site operator owns the Kubernetes cluster and required API permissions.
The network/fabric owner provides routing, unused address ranges, switch
configuration, and MTU. The driver/operator owner approves changes to driver
modules and maintenance budgets. The application owner selects networks,
resource requests, and workload namespaces. Launch Kit resolves those inputs,
renders resources, and reports its observed deployment checks. A site owner
decides which checks and coverage constitute acceptance for the workload.

## Workflow availability

| Workflow | Use and prerequisites | Limits |
| --- | --- | --- |
| Kubernetes standard profiles below | Select the fabric and workload device model that match your NICs and network. | Confirm the selected operator release and hardware combination with the platform owner before deployment. |
| OpenShift SR-IOV Ethernet | Follow the [OpenShift procedure](openshift.md) with the required operators already installed. | Launch Kit configures those operators; it does not install their Helm charts. |
| Other OpenShift standard profiles | Select an OpenShift-specific profile and review its generated resources with the operator owners. | Treat these profiles as preview workflows until runtime support for your hardware and release is confirmed. |
| OpenShift Spectrum-X | No OpenShift variant is available. | Use a supported Kubernetes Spectrum-X environment. |
| Kubernetes Spectrum-X RA2.1, RA2.2, RA2.3, RA2.4, RA3.1, RA3.2 | Choose a compatible release using the [version matrix](spectrum-x.md#version-matrix) and supply the site profile/topology. | Hardware, fabric and operator versions must match the selected RA requirements. |
| DPF inventory and HBN-BGP | Follow [DPF discovery](dpf-workflows.md), [HBN-BGP generation](dpf-generation.md), then the separate [DPF deployment procedure](dpf-deployment.md). | Standalone discovery, generation and deployment are available. The current BF4/HBN-BGP cohort remains beta; this workflow does not qualify every hardware and release combination. Deployment checks provisioning, BGP, routes and directed traffic. Use [standalone DPF validation](dpf-validation.md) to check current state and obtain an HTML report. The composite pipeline remains unavailable. |

Choose a release and hardware combination supported by your platform and
operator vendors. Successful generation or API dry-run alone does not establish
deployment readiness; review the deployment and workload validation results.

## Check prerequisites and site inputs

Before discovery, confirm API access to create its temporary namespace,
cluster-scoped bootstrap RBAC and missing NIC CRDs, run a privileged daemon
with host access on eligible workers, and write the Launch Kit node labels.
Eligible nodes need a discoverable NVIDIA NIC and image-pull access. Discovery
does not require a preinstalled Network Operator or NFD; later deployment and
validation have additional permissions. [Discovery](discovery.md#requirements)
and [OpenShift](openshift.md) give phase-specific details.

Record these decisions before generation and check them again in
`cluster-config.yaml` and the generated effective configuration:

| Decision | Site check before deployment |
| --- | --- |
| Target scope | Intended cluster context, workers, east-west PFs, and any excluded or separately managed cohorts. |
| Fabric and addressing | Ethernet/InfiniBand link layer, switch/VLAN/rail setup, non-overlapping subnet and gateway, routing, and MTU. Automatic NV-IPAM allocation avoids overlap within a generated bundle; deployment checks IPPools against known cluster ranges and Node InternalIPs. Unknown pod ranges warn; other site networks still need review. |
| Workload resources | VF count or shared-device capacity, network names, namespaces, image access, and application placement. |
| Driver and disruption | Current storage/RDMA module users, driver changes, maintenance concurrency, and acceptable node unavailability. The default driver unload controls are enabled; review their effect. |
| Lifecycle owner | Who owns the Network Operator release, custom resources, acceptance report, and eventual removal. |

Local installation and version selection are in [Install Launch Kit](installation.md).
For explicit values and precedence, use the [configuration reference](../reference/configuration.md).

### IPoIB with inbox drivers

When selecting InfiniBand `rdma_shared` with `docaDriver.enable: false`, provision
host IPoIB netdevs for every selected PF before deployment. The RDMA shared device
plugin also requires `/dev/infiniband` interfaces for `rdma_cm`, `umad` and `uverbs`.
Common inbox-driver modules are `ib_ipoib`, `rdma_ucm`, `ib_umad` and `ib_uverbs`;
platform kernel packaging can provide these drivers built in. The host/platform
owner controls provisioning. A module name in `lsmod` alone does not prove readiness.

Launch Kit emits an advisory during generation, including offline preset generation.
Generated interface names describe desired naming; omitted saved names do not prove
that netdevs are absent, and generation does not inspect or change host modules.
Check the selected PCI-to-netdev mapping and required character devices using the
[IPoIB troubleshooting steps](troubleshooting.md#ipoib-shared-rdma-with-inbox-drivers).

## Profile Matrix

| Profile | Fabric | Deployment | Main resources |
| --- | --- | --- | --- |
| SR-IOV Ethernet RDMA | Ethernet | `sriov` | `SriovNetworkPoolConfig`, `SriovNetworkNodePolicy`, `SriovNetwork`, `NicNodePolicy` |
| SR-IOV InfiniBand RDMA | InfiniBand | `sriov` | `SriovNetworkPoolConfig`, `SriovNetworkNodePolicy`, `SriovIBNetwork`, `NicNodePolicy` |
| Host Device RDMA | Ethernet or InfiniBand | `host_device` | `HostDeviceNetwork`; driver and device plugin remain in the singleton `NicClusterPolicy` |
| Macvlan RDMA shared | Ethernet | `rdma_shared` | `MacvlanNetwork`, RDMA shared device plugin, `NicNodePolicy` |
| IPoIB RDMA shared | InfiniBand | `rdma_shared` | `IPoIBNetwork`, RDMA shared device plugin, `NicNodePolicy` |
| Spectrum-X RA2.1 | Ethernet | `sriov` | RA2.1 SR-IOV operator chain plus v1alpha1 `SpectrumXRailPoolConfig` |
| Spectrum-X RA2.2 | Ethernet | `sriov` | v1alpha2 `SpectrumXRailPoolConfig` |
| Spectrum-X RA2.3 | Ethernet | `sriov` | Network Operator 26.7 only; legacy profile ConfigMap |
| Spectrum-X RA2.4 | Ethernet | `sriov` | Network Operator >=26.10; doSPCX bundle, platformType, optional swPlane/OVS settings; see release prerequisites |
| Spectrum-X RA3.1 | Ethernet | `sriov` | Same doSPCX contract; eight-plane VR HWPLB generation with compatible NCO and bundle |
| Spectrum-X RA3.2 | Ethernet | `sriov` | [Blueprint and shared DMS plan](spectrum-x.md#ra32-blueprint-and-dms-plan) on 27.1 or later. |
| NAIS east-west (`--nais`) | Ethernet | `sriov` | Network Operator 27.1 or later on NVKE/DSX OS; localnet `ClusterUserDefinedNetwork` per rail, plus `SriovNetworkNodePolicy` pools in `full` mode. See [NAIS](nais.md). |

## Selection Guidance

| Profile | Use when |
| --- | --- |
| SR-IOV Ethernet RDMA | Each pod needs a dedicated Ethernet VF, isolated bandwidth, and direct RDMA. Common for distributed training and HPC. |
| SR-IOV InfiniBand RDMA | Each pod needs a dedicated InfiniBand VF and isolated IB connectivity. |
| Host Device RDMA | A pod needs exclusive use of a physical NIC with minimal virtualization overhead. The device must not be required by the host. |
| Macvlan RDMA shared | Many Ethernet workloads need separate MAC/network namespaces while sharing the host RDMA device. |
| IPoIB RDMA shared | InfiniBand workloads can share the host RDMA device and use IP over InfiniBand rather than dedicated VFs. |
| Spectrum-X | The cluster uses a configured Spectrum-X switch fabric and the selected RA release. |

## Generate A Standard Profile

```bash
# SR-IOV Ethernet
l8k generate --user-config ./cluster-config.yaml \
  --fabric ethernet --deployment-type sriov --multirail \
  --save-deployment-files ./deployment

# SR-IOV InfiniBand
l8k generate --user-config ./cluster-config.yaml \
  --fabric infiniband --deployment-type sriov --multirail \
  --save-deployment-files ./deployment

# Host device; set fabric explicitly when discovery could not resolve it
l8k generate --user-config ./cluster-config.yaml \
  --fabric ethernet --deployment-type host_device --multirail \
  --save-deployment-files ./deployment

# Macvlan with shared RDMA
l8k generate --user-config ./cluster-config.yaml \
  --fabric ethernet --deployment-type rdma_shared --multirail \
  --save-deployment-files ./deployment

# IPoIB with shared RDMA
l8k generate --user-config ./cluster-config.yaml \
  --fabric infiniband --deployment-type rdma_shared --multirail \
  --save-deployment-files ./deployment
```

The saved profile from discovery makes these flags optional. Pass them during generation only when intentionally overriding that file.

After deployment, profile-specific resources should be present:

| Profile | Inspect |
| --- | --- |
| SR-IOV Ethernet | `kubectl get sriovnetworknodepolicy,sriovnetwork -A` |
| SR-IOV InfiniBand | `kubectl get sriovnetworknodepolicy,sriovibnetwork -A` |
| Host device | `kubectl get hostdevicenetwork -A` |
| Macvlan RDMA shared | `kubectl get macvlannetwork -A` |
| IPoIB RDMA shared | `kubectl get ipoibnetwork -A` |

Use `l8k validate` for the deployment acceptance verdict; resource presence alone is not a green light.

## Group Selection

Discovery writes l8k-owned node labels:

| Label | Meaning |
| --- | --- |
| `nvidia.kubernetes-launch-kit.machine` | One source group, value matches the generated `clusterConfig[].identifier` |
| `nvidia.kubernetes-launch-kit.gpu` | All source groups sharing the same GPU type |

Use `--groups` when named source groups require different outputs:

```bash
l8k generate --groups pe-xe9680-h200,ts-sr680a-v3-h200
```

Use `--gpu-type` when all groups with the same GPU type can share a generated bundle:

```bash
l8k generate --gpu-type NVIDIA-H200
```

For automatic merging, strict subset behavior, and resource scope, see [Heterogeneous Clusters](heterogeneous-clusters.md).

## Routing And ARP Tuning

For routed multi-rail IPv4/RoCE deployments, `--routing source-based` adds the `sbr` CNI meta-plugin to non-Spectrum-X secondary networks. Traffic sourced from a rail IP exits through that rail's interface and gateway.

```bash
l8k generate \
  --routing source-based \
  --ignore-arp
```

`--ignore-arp` chains the `tuning` CNI meta-plugin and sets interface-local ARP sysctls to prevent ARP flux between rails. Both Kubernetes and OpenShift also set the matching `all` scope sysctls. OpenShift deploy patches the Multus sysctl allowlist before applying the networks. These options apply to SR-IOV, SR-IOV IB, host-device, Macvlan RDMA-shared, and IPoIB RDMA-shared profiles. They do not apply to Spectrum-X. See the [OpenShift prerequisites](openshift.md#before-you-start) for allowlist permissions and behavior.

## Network Namespaces

`--network-namespaces` renders secondary-network CRs and example test DaemonSets once per namespace. Shared resources such as IP pools, node policies, and device-plugin resources are not duplicated.

```bash
l8k generate --network-namespaces default,training,inference
```

## Custom Workloads

Replace the default example DaemonSet with a workload manifest:

```bash
l8k generate --workload-manifest ./workloads/rdma-test-daemonset.yaml
```

The custom manifest renders as `90-workload-*.yaml` and is applied by
`l8k deploy`. It replaces the default example DaemonSet, so it also removes the
automatic connectivity fixture. Validation only consumes `*example*.yaml`
DaemonSets; provide a separate test fixture when replacing the example.
Kubernetes custom workloads use the first network namespace; OpenShift custom
workloads fan out per shared network bucket and namespace.

For bundle layout and custom workload mutation, see [Manifest Generation](../advanced/generation.md).

## NIC configuration

Each standard profile owns a local `30-nicconfigurationtemplate.yaml` file.

Standard SR-IOV, RDMA-shared and host-device profiles on both flavors support
`nicConfigurationOperator.deployNicConfigurationTemplate: true` (CLI:
`--deploy-nic-configuration-template`). It defaults to true; set the field or
CLI flag to false to opt out. It is independent
of interface naming. See [NIC configuration](../reference/configuration.md#nic-configuration-and-naming)
for VF/link routing, Ethernet-only RoCE tuning, SR-IOV plugin ownership, exact
hardware selectors and readiness. Spectrum-X uses its own required templates
independently of this standard-profile setting.
