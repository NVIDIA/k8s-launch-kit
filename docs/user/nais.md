<!--
SPDX-FileCopyrightText: Copyright 2026 NVIDIA CORPORATION & AFFILIATES
SPDX-License-Identifier: Apache-2.0
-->

# NAIS east-west networking (NVKE / DSX OS)

The `nais-ew` profile generates the manifests that attach workloads to the east-west (E-W) GPU
rails on an NVKE/DSX OS cluster where **NAIS** (OVN-Kubernetes running on the DPU) owns the
primary network. Launch Kit never touches the primary network: E-W rails are secondary
localnet networks that OVN-Kubernetes publishes from `ClusterUserDefinedNetwork` (CUDN)
resources.

Requirements: Network Operator 27.1 or later, an Ethernet fabric, SR-IOV, and NAIS already
installed (the `k8s.ovn.org` CUDN API must exist at deploy time).

## Choose a mode

One profile, two modes. Pick the mode that matches who owns host VF creation and the device-plugin
resource pools on your cluster.

| | `full` (default) | `cudn-only` |
| --- | --- | --- |
| VF creation and resource pools | Network Operator (`sriov-network-operator`) | NAIS |
| Multus and CNI plugins | `NicClusterPolicy`, unless external | `NicClusterPolicy`, unless external |
| Generated manifests | Helm values, `NicClusterPolicy`, one `SriovNetworkNodePolicy` per rail, one CUDN per rail, example DaemonSet | Helm values, one CUDN per rail, example DaemonSet (and `NicClusterPolicy` only when it owns Multus) |
| Rail-to-NIC mapping needed | Yes, `networkInterface` or `pciAddress` per rail | No |

Select the mode with `--nais-mode full|cudn-only` or `profile.nais.mode`.

## Supply the rail mapping

The rail-to-NIC mapping is a static, site-specific table and is never guessed. Provide it in the
configuration file:

```yaml
networkNamespaces: [vms]             # workload namespaces; must be selected by the CUDNs
profile:
  nais:
    enable: true
    mode: full                       # or cudn-only
    resourcePrefix: nvidia.com       # device-plugin resource prefix (default)
    namespaceSelector:               # optional; default selects networkNamespaces
      kubernetes.io/metadata.name: vms
    rails:
      - name: r0p0                   # DNS-1123 name; the CUDN is named ew-r0p0
        networkInterface: en0        # full mode: PF name, or use pciAddress
        # pciAddress: "0000:1a:00.0"
        # physicalNetworkName: r0p0  # defaults to the rail name; must match the DPU ovn-bridge-mappings
        # resourceName: asap2_r0p0_vf # defaults to asap2_<rail>_vf
      - name: r0p1
        networkInterface: en1
```

The CUDNs create their attachments only in namespaces matched by `namespaceSelector` (default:
`networkNamespaces`), and the example workload is rendered into `networkNamespaces`. If you set a
custom `namespaceSelector`, make sure it includes every workload namespace.

Rules enforced before any file is written: rail names, `physicalNetworkName` and `resourceName`
must be unique; each PF may serve only one rail; `networkInterface` and `pciAddress` are mutually
exclusive and one of them is required in `full` mode.

## Generate and deploy

```bash
l8k generate --user-config ./cluster-config.yaml \
  --nais --nais-mode full --network-operator-release 27.1 \
  --save-deployment-files ./nais-deployment

l8k deploy --deployment-files ./nais-deployment --dry-run
l8k deploy --deployment-files ./nais-deployment
```

`--nais` implies `--fabric ethernet` and `--deployment-type sriov`, and defaults the release to
27.1. It cannot be combined with `--spectrum-x`, `--flavor ocp`, source-based routing, or
`--ignore-arp`.

## Generated resources

| File | Kind | Notes |
| --- | --- | --- |
| `00-values.yaml` | Helm values | Enables NFD and the maintenance operator. `full` also enables `sriov-network-operator` with the `mellanox` plugin disabled so NIC firmware settings are left to platform bring-up. |
| `10-nicclusterpolicy.yaml` | `NicClusterPolicy` | Multus and CNI plugins only. No NV-IPAM; rails use DHCP. Omitted when Multus is externally owned. |
| `40-sriovnetworknodepolicy.yaml` | `SriovNetworkNodePolicy` | `full` only. One policy per rail and hardware group, `isRdma: true`, `linkType: ETH`. |
| `50-clusteruserdefinednetwork.yaml` | `ClusterUserDefinedNetwork` | One per rail: `Localnet`, `Secondary`, DHCP IPAM, the `k8s.v1.cni.cncf.io/resourceName` annotation, and the `nvidia.kubernetes-launch-kit/profile: nais-ew` label. |
| `60-example-daemonset.yaml` | `DaemonSet` | Attaches every rail and requests one VF per rail. |

OVN-Kubernetes creates the `NetworkAttachmentDefinition` for each CUDN in the selected
namespaces. Workloads reference the CUDN names, for example
`k8s.v1.cni.cncf.io/networks: ew-r0p0,ew-r0p1`.

## Deployment and cleanup behavior

- CUDNs apply after Multus and the SR-IOV pools. Deploy reports a CUDN as ready when OVN-Kubernetes
  sets the `NetworkCreated` condition to `True`.
- The CUDN `spec.network.localnet` block is immutable in OVN-Kubernetes. Changing a rail's
  `physicalNetworkName` after deployment is rejected by the API server; delete the CUDN (with
  `l8k clean`) and deploy again. `physicalNetworkName` must not contain `,` or `:`.
- If the `k8s.ovn.org` API is not installed, deploy stops with a message that NAIS must be running
  first.
- CUDNs are cluster-scoped and shared with NAIS. `l8k clean` therefore deletes **only** CUDNs that
  carry the `nvidia.kubernetes-launch-kit/profile: nais-ew` label. NAIS-owned networks are never
  matched by Kind alone.
