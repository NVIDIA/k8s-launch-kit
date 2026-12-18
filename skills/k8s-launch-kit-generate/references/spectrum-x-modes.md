# Spectrum-X Multiplane Modes

## Overview

Spectrum-X supports three multiplane modes that determine how network planes are
organized, how resources are named, and which NIC types are supported. The mode
is selected via `--multiplane-mode` or `profile.spectrumX.multiplaneMode` in the
config file.

All Spectrum-X deployments require:
- `fabric=ethernet`
- `deployment=sriov`
- `multirail=true`
- `spectrumX.enable=true`

Launch Kit renders one `NicConfigurationTemplate` per source hardware group and
derives `spec.nicSelector.nicType` plus `pciAddresses` from the selected
east-west PF inventory. The selector is not configured under `spectrumX`;
north-south PFs are ignored, and the east-west IDs must be non-empty and
unanimous while every east-west PF must have a PCI address. Combining type and
PCI selectors prevents a same-device-ID DPU from receiving the SuperNIC config.

## Mode: none

- **NIC type**: BlueField-3 SuperNIC (`a2dc`), ConnectX-7 (`1021`), or
  ConnectX-8 (`1023`) in a single-plane platform
- **Number of planes**: 1 (fixed, no other value allowed)
- **Profile**: `spectrum-x` (the base Spectrum-X profile)
- **Resource naming**: Per-rail only

```
sriov-network-node-policy-rail-0
sriov-network-node-policy-rail-1
ovs-network-rail-0
ovs-network-rail-1
```

- **Description**: Single-plane operation. This is the only valid mode for BF3
  and CX7, and the default for H100/H200/B200/GB200 GPU platforms.

## Mode: swplb (Software Plane Load Balancing)

- **NIC type**: ConnectX-8 (deviceID `1023`) or ConnectX-9 (deviceID `1025`)
- **Number of planes**: 2 or 4; l8k defaults B300/GB300 to 2
- **Profile**: `spectrum-x` (unified profile, branches on swplb internally)
- **Resource naming**: Per-rail AND per-plane (finest granularity)

```
sriov-network-node-policy-plane-0-rail-0
sriov-network-node-policy-plane-0-rail-1
sriov-network-node-policy-plane-1-rail-0
sriov-network-node-policy-plane-1-rail-1
ovs-network-plane-0-rail-0
ovs-network-plane-1-rail-0
```

- **Description**: Software-based distribution of traffic across multiple planes.
  Each rail-plane combination gets its own SR-IOV policy, OVS network, and CIDR
  pool. This provides the finest resource granularity and is the GA default for
  B300/GB300 deployments. Best for small-to-medium Spectrum-X clusters.
- **docaEswitchMax**: planes x number of rails

## Mode: hwplb (Hardware Plane Load Balancing)

- **NIC type**: ConnectX-8 (deviceID `1023`) or ConnectX-9 (deviceID `1025`)
- **Number of planes**: 2, 4, or 8; VR/CX9 defaults to 8 with RA2.4/RA3.1
- **Profile**: `spectrum-x` (base Spectrum-X profile)
- **Resource naming**: Per-rail only (hardware handles plane distribution)

```
sriov-network-node-policy-rail-0
sriov-network-node-policy-rail-1
ovs-network-rail-0
ovs-network-rail-1
```

- **Description**: Hardware-based distribution of traffic across planes. The NIC
  firmware handles plane selection, so resources are only per-rail. Better for
  large-scale 2-tier and 3-tier network topologies where per-plane granularity
  is not needed and hardware efficiency matters.
- **docaEswitchMax**: number of rails

## NIC Type Constraint Summary

| NIC Type        | deviceID | Allowed Modes       | Default Mode |
|-----------------|----------|---------------------|--------------|
| BlueField-3     | `a2dc`   | `none`              | `none`       |
| ConnectX-7      | `1021`   | `none`              | `none`       |
| ConnectX-8      | `1023`   | `swplb`, `hwplb`    | `swplb`      |
| ConnectX-9      | `1025`   | `swplb`, `hwplb`    | `hwplb`      |

NIC type only constrains what is possible. Platform type does not distinguish
`swplb` from `hwplb` on B300 or GB300 because both modes support both
platforms. For the documented CX8/B300/GB300 combinations, Launch Kit uses
`swplb` as the GA default and treats `hwplb` as an explicit site-topology
choice. Unknown platforms retain the NIC-family fallback in the table above.

## Platform Default Summary

| GPU platform | Default mode | Default planes | Notes |
|--------------|--------------|----------------|-------|
| H100/H200/B200/GB200 | `none` | 1 | Single-plane architecture |
| B300 | `swplb` | 2 | Pass 4 explicitly for quad-plane |
| GB300 | `swplb` | 2 | Dual-plane architecture |
| VR with CX9 | `hwplb` | 8 | RA2.4/RA3.1; explicit SWPLB retains the four-plane fallback |

## Number of Planes Rules

| Mode      | Valid Values | Default | Notes                                  |
|-----------|-------------|---------|----------------------------------------|
| `none`    | 1           | 1       | CX7/BF3, single plane                  |
| `swplb`   | 2, 4        | 2 on B300/GB300 | Pass 4 explicitly for quad-plane B300 |
| `hwplb`   | 2, 4, 8     | VR/CX9: 8 on RA2.4/RA3.1 | B300/GB300 require explicit mode selection |

## Version

Four RA versions are supported, picked by the value of `--spectrum-x` together with
`--network-operator-release`:

| Version | Network Operator | Profile               | Rail wiring                                                      |
|---------|------------------|-----------------------|------------------------------------------------------------------|
| `RA2.4` | 26.10 and newer catalogued releases | `spectrum-x-ra2.4` | v1alpha2 rail pool plus required doSPCX bundle and per-source platformType |
| `RA3.1` | 26.10 and newer catalogued releases | `spectrum-x-ra3.1` | v1alpha2 rail pool plus required doSPCX bundle and per-source platformType |
| `RA3.2` | 27.1 and newer catalogued releases | `spectrum-x-ra3.2` | Blueprint ConfigMap and shared DMS plan |
| `RA2.3` | 26.7 only        | `spectrum-x` | v1alpha2 rail pool plus required profile ConfigMap |
| `RA2.2` | 26.4 only        | `spectrum-x-ra2.2`          | Single v1alpha2 `SpectrumXRailPoolConfig` with `railTopology[]`  |
| `RA2.1` | 26.1 only        | `spectrum-x-ra2.1`    | Full SR-IOV operator chain + v1alpha1 `SpectrumXRailPoolConfig`  |

All four profiles support three multiplane modes (`none`, `swplb`, `hwplb`).
Selecting a mismatched `(spcxVersion, network-operator-release)`
pair (e.g. `RA2.1` with `26.4`) fails resolved-configuration validation.
RA2.3 requires a legacy Spectrum-X profile ConfigMap input; RA2.4 and RA3.1 require a full doSPCX ConfigMap.

The v1alpha2 rail-pool template omits the removed `spec.withBCM` field.
Current `SpectrumXRailPoolConfig` CRDs reject that field during strict
decoding.

## Mode Selection Guide

| Scenario                                  | Recommended Mode |
|-------------------------------------------|------------------|
| BF3 SuperNIC deployment                   | `none`           |
| CX7 deployment                            | `none`           |
| CX8, small cluster, fine-grained control  | `swplb`          |
| CX8, large multi-tier topology            | `hwplb`          |
| Not sure (B300/GB300)                    | `swplb` (GA default) |

## Validation Rules

l8k validates the mode and planes combination at startup:

1. Mode must be `none`, `swplb`, or `hwplb`
2. If mode is `none`, planes must be 1
3. Number of planes must be 1, 2, 4, or 8
4. Version must be `RA2.1` (with `--network-operator-release 26.1`) or
   `RA2.2` (with `--network-operator-release 26.4` or higher / no release pinned)

Validation failures produce exit code 2 (validation error) with a descriptive
error message.

## RA3.2 on Network Operator 27.1

Pass `--spectrum-x RA3.2 --spectrum-x-config blueprint-configmap.yaml`.
The ConfigMap must contain `data["blueprint.yaml"]`. The NIC templates and
rail pool share one DMS plan. Deployment verification requires a NIC daemon
with per-device plan revision reporting. The 27.1.0-beta.2 daemon lacks it.
Set the compatible image under `spec.nicConfigurationOperator.configurationDaemon`
in `10-nicclusterpolicy.yaml` before deploying. Keep that bundle for validation.
See [profile selection and string parameters](../../../docs/user/spectrum-x.md#ra32-blueprint-and-dms-plan).

## RA2.4 and RA3.1 integration

RA2.3 is limited to Network Operator 26.7; RA2.4 and RA3.1 default to 26.10 and
accept newer catalogued releases. RA2.4 and RA3.1 need a full doSPCX ConfigMap, preserving
binaryData and annotations and rendering in the resolved operator namespace.
With RA2.4/RA3.1, VR with ConnectX-9 defaults to `hwplb` and eight planes;
explicit YAML and CLI values take precedence. Explicit `swplb` with an omitted
plane count retains the CX9 four-plane fallback; this does not qualify that recipe.
VR discovery requires eight east-west ASIC NICs in four reciprocal NetworkBay
pairs. NetworkBays are numbered by ascending first-ASIC (`asic: 1`) PCI address;
rails cross first/second ASICs between NetworkBays 1/2 and 3/4. Missing or inconsistent
status fails discovery. See `docs/user/discovery.md` for the rail mapping.
VR generation supports IPv4 and IPv6 HWPLB with eight planes on four dual-NIC rails.
It emits four per-rail naming templates (`pfsPerNic: 4`), eight per-NIC
`railRnicN` topology entries and CIDRPools, and eight workload attachments.
Each NIC endpoint has four PFs, one schedulable VF and its own IPv4 /31 or IPv6 /64. DRA uses
one claim per logical rail with one GPU and two VF requests. NIC input order
is preserved; it must agree with the physical switch topology. RDMA names
are `roce_rR_n0`/`roce_rR_n1`; custom RDMA prefixes require `%nic_id%` and no
plane placeholder. Compatible NCO must support disjoint PCI naming templates.
Reference topology JSON must include all eight planes per rail and explicit
zero-based host `attributes.host_index`; AIR uses its parsed host ordinal.
VR IPv4 defaults to site-zero `240.0.0.0/8`, with NIC(1), rail(2), POD(5),
SU(7), host(8), peer(1) bits after the first octet. Eight-plane POD is always
zero and host index is at most 251. Pools are per NIC/rail /11, allocations
are /31 with even host and odd gateway. Each pool routes its own /11 plus a
cross-rail route. RA3.1 routes cross-rail only to the pool's own software plane,
the /9 of its NIC ID (`S.0.0.0/9` for NIC 0, `S.128.0.0/9` for NIC 1, where `S` is
the site's first octet, 240 plus the site ID), not the site-wide /8; the gateway
is unchanged. RA2.4 keeps the site-wide /8.
VR IPv6 uses `fd02:000S:NRPP:UUHH::peer/64`: site nibble `S`, NIC nibble
`N`, rail nibble `R`, POD byte `PP`, SU byte `UU`, and host byte `HH`.
`profile.spectrumX.ipv6SiteID` selects site 0..15 (default 0; YAML-only).
The two NICs use distinct per-NIC/rail /40 pools; each host gets a static /64,
with host `::1`, gateway `::2` (excluded from allocation), and route `fd02::/28`.
POD remains zero, SU is 0..127, and host index is 0..251. `hostFirstOctet`
affects only IPv4; nonzero `ipv6SiteID` is rejected outside VR IPv6.
Non-HWPLB VR, incomplete topology, and extra software-plane offsets
are rejected. Generation does not qualify runtime support or configure switches.
26.10 beta.2 lacks the packaged NCO platformType CRD: verify a compatible NCO
implementation and matching CRDs before deployment. Deploy checks the served
NCT schema after policy bootstrap and blocks additional resource apply when
platformType support is absent or cannot be inspected. External Helm, overwrite,
and dry-run do not bypass this check; dry-run needs APIs installed already.

Derived clusterConfig[].spectrumX.platformType uses the longest case-insensitive
substring from the internal doSPCX platform list in gpuType. A machineType
containing `VR` (case-insensitive) takes precedence and selects `vr`, even with
an empty gpuType. No preset or mapping
setting is needed. Discovery saves empty values and warns; generation rejects
unresolved selected RA2.4/RA3.1 groups. RTX/CX8 defaults to none/one plane. Mapping does
not itself qualify hardware. Optional spectrumX.ovsConfig is a string map;
clusterConfig[].spectrumX.swPlaneByRail assigns existing HWPLB rails, defaults to
zero, and must agree across merged groups. Refresh preserves explicit plane
assignments only for unchanged source/rail hardware and verified unchanged worker
membership (ordering does not matter). Changed or unknown membership drops prior
assignments with a review/reapply warning. Every selected RA2.4/RA3.1 source needs complete
dense rail IDs, uniform NICs per rail, and a divisible planes/NIC ratio; merged
sources must have the same effective layout. Merged GPU selectors must not include
excluded same-GPU sources in other buckets; select one source in that case.
One physical NIC cannot span rails
(the current ThinkSystem-SR650-V4-RTX-PRO-6000 preset has this unsupported layout). Multiple hardware partitions
inside one logical rail are outside this layout. Feature gates are not added.

RA2.4/RA3.1 generation permits a complete compatible GPU/rail-count cohort or a
single selected source. Multiple rail-pool parents are rejected because the
operator-created child policies and OVSNetworks would reuse rail names.
