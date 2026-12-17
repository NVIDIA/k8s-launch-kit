# Spectrum-X RA3.2

Use Network Operator 27.1 or later with a doSPCX blueprint ConfigMap.
Launch Kit writes one DMSPlanParams for the selected rail pool. Each source
group keeps its own NIC selector and references that plan. The operators
resolve target mappings on the workers.

The profile reuses the RA3.1 inventory, networking and workload templates.
It replaces the inline NIC settings with a plan reference and adds the
same reference to the rail pool.

See the [generation example and parameter reference](../../docs/user/spectrum-x.md#ra32-blueprint-and-dms-plan)
for profile selection, optional parameters and blueprint handling.
