# Spectrum-X Configuration Guide

Use the published [Spectrum-X guide](../../../docs/user/spectrum-x.md) for
profile inputs, topology contracts, addressing, DRA prerequisites, and
qualification boundaries. The configuration resolver enforces these pairs:

| RA | Network Operator | Profile directory | Rail resources |
| --- | --- | --- | --- |
| RA2.1 | 26.1 | `profiles/spectrum-x-ra2.1/` | SR-IOV/OVS chain and v1alpha1 rail-pool CR |
| RA2.2 | 26.4 | `profiles/spectrum-x-ra2.2/` | v1alpha2 rail-pool CR |
| RA2.3 | 26.7 | `profiles/spectrum-x/` | v1alpha2 rail-pool CR and profile ConfigMap |
| RA2.4 | 26.10 and newer catalogued releases | `profiles/spectrum-x-ra2.4/` | v1alpha2 rail-pool CR, doSPCX bundle and per-source platformType |
| RA3.1 | 26.10 and newer catalogued releases | `profiles/spectrum-x-ra3.1/` | v1alpha2 rail-pool CR, doSPCX bundle and per-source platformType |
| RA3.2 | 27.1 and newer catalogued releases | `profiles/spectrum-x-ra3.2/` | Blueprint ConfigMap and shared DMS plan |

Spectrum-X requires Ethernet, SR-IOV, and multirail. An invalid RA/release pair
fails validation; it does not fall back to an ordinary profile. RA2.3 requires
a full profile ConfigMap or raw profile YAML plus a ConfigMap name. RA2.4
requires a full doSPCX ConfigMap and the matching NCO implementation and CRDs.

## Mode Selection

| Mode | Planes | Resources |
| --- | --- | --- |
| `none` | 1 | Per rail |
| `swplb` | 2 or 4 | Per rail and plane |
| `hwplb` | 2, 4, or 8 | Per rail, grouping planes; VR/CX9 defaults to 8 on RA2.4/RA3.1 |

Hardware defaults combine GPU platform and east-west NIC device ID.
H100/H200/B200/GB200 default to `none` with one plane; B300/GB300 default to
`swplb` with two planes. Select `hwplb` or quad-plane B300 explicitly from the
site fabric design. Cluster size alone does not determine the correct mode.

## Generation

Start with a discovered configuration, validated RA2.3 profile, and topology
file for the selected workers. Change mode/planes only to match the fabric:

```bash
l8k generate --user-config cluster-config.yaml \
  --spectrum-x RA2.3 --network-operator-release 26.7 \
  --spectrum-x-config ./spectrum-x-profile-configmap.yaml \
  --multiplane-mode swplb --number-of-planes 2 \
  --topology-file ./topology.json --topology-scheme 2-tier --ip-version ipv4 \
  --save-deployment-files ./deployment --output json
```

Generation leaves the input unchanged and records resolved intent in
`deployment/.l8k/resolved-config.yaml`. Retain the complete output for later
deploy and validate, omitting an explicit config override to reuse the sidecar.

## Review The Output

- NIC configuration templates are per source group and constrain both NIC type
  and east-west PCI addresses; verify that north-south devices are excluded.
- Interface naming templates use `25-nicinterfacenametemplate.yaml` before the
  `30-nicconfigurationtemplate.yaml` resource in the generated ordering.
- RA2.3 also emits `28-spectrumxprofile-configmap.yaml`.
- `60-cidrpool.yaml` uses topology-derived static allocations. IPv4 allocates
  per-node `/31`; IPv6 uses `/64`, host `::1`, leaf/gateway `::2`, and `/40` pools.
- RA2.2/RA2.3 topology names are `rail0` or `rail0p0`, consumed as NAD names and
  `nvidia.com/<name>` device resources. They omit removed `spec.withBCM`.
- Optional `85-resourceclaimtemplate.yaml` requires the DRA API, GPU DRA driver,
  DeviceClasses, and SR-IOV DRA support described in the published guide.
- `90-example-daemonset.yaml` is a temporary connectivity workload; deployment
  skips example files. Application replacements render as `90-workload-*` and
  are operational resources, with separate test fixtures required.

Inspect full preflight conflicts before overwrite; scope is not restricted to
l8k-owned annotations or the selected groups. Qualification requires successful
allocation and the intended connectivity coverage on the target hardware.
Spectrum-X has no qualified OpenShift profile in this build.

## RA3.2 on Network Operator 27.1

Pass `--spectrum-x RA3.2 --spectrum-x-config blueprint-configmap.yaml`.
The ConfigMap must contain `data["blueprint.yaml"]`. The NIC templates and
rail pool share one DMS plan. See [profile selection and string parameters](../../../docs/user/spectrum-x.md#ra32-blueprint-and-dms-plan).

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
