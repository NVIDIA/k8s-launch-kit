// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"

	"github.com/nvidia/k8s-launch-kit/pkg/configinput"
)

const validationSource = "site/cluster-config.yaml"

// requireInputRejected asserts that raw input validation fails and names both
// the source file and the dotted/indexed YAML location of the offending field.
func requireInputRejected(t *testing.T, source, location string) {
	t.Helper()
	input, err := DecodeInput([]byte(source), validationSource)
	require.Error(t, err, "expected %q to be rejected", location)
	assert.Nil(t, input)
	assert.ErrorContains(t, err, validationSource)
	assert.ErrorContains(t, err, location)
}

func requireInputAccepted(t *testing.T, source string) *Input {
	t.Helper()
	input, err := DecodeInput([]byte(source), validationSource)
	require.NoError(t, err)
	require.NotNil(t, input)
	return input
}

func TestDecodeInputRejectsUnknownNestedKeys(t *testing.T) {
	for _, tc := range []struct {
		name, source, location string
	}{
		{"section field", "sriov:\n  numVsf: 16\n", "sriov.numVsf"},
		{"nested struct", "validation:\n  gpuDirect:\n    enable: true\n", "validation.gpuDirect.enable"},
		{"pointer struct", "maintenance:\n  maxUnavailble: 2\n", "maintenance.maxUnavailble"},
		{"custom unmarshaled profile", "profile:\n  multiRail: false\n", "profile.multiRail"},
		{"inside custom unmarshaled profile", "profile:\n  spectrumX:\n    numberOfPlane: 2\n", "profile.spectrumX.numberOfPlane"},
		{"indexed list item", `clusterConfig:
  - identifier: group-0
    pfs:
      - pciAddress: "0000:03:00.0"
        rail: 0
      - pciAddress: "0000:04:00.0"
        rial: 1
`, "clusterConfig[0].pfs[1].rial"},
		{"deep nested list", `nvIpam:
  subnets:
    - subnet: 192.168.2.0/24
      gateway: 192.168.2.1
      exclusions:
        - startIp: 192.168.2.2
`, "nvIpam.subnets[0].exclusions[0].startIp"},
		{"group capabilities", "clusterConfig:\n  - capabilities:\n      nodes:\n        sriovv: true\n", "clusterConfig[0].capabilities.nodes.sriovv"},
		{"discovery evidence", "discoveredSecondaryNetwork:\n  multus:\n    state: present\n", "discoveredSecondaryNetwork.multus.state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireInputRejected(t, tc.source, tc.location)
		})
	}
}

func TestDecodeInputRejectsTypeMismatches(t *testing.T) {
	for _, tc := range []struct {
		name, source, location string
	}{
		{"fractional int", "sriov:\n  numVfs: 8.5\n", "sriov.numVfs"},
		{"quoted int", "sriov:\n  ethernetMtu: \"1500\"\n", "sriov.ethernetMtu"},
		{"fractional pointer int", "clusterConfig:\n  - pfs:\n      - rail: 0\n      - rail: 1.5\n", "clusterConfig[0].pfs[1].rail"},
		{"int32 overflow", "maintenance:\n  maxNodeMaintenanceTimeSeconds: 99999999999\n", "maintenance.maxNodeMaintenanceTimeSeconds"},
		{"quoted bool", "docaDriver:\n  enable: \"true\"\n", "docaDriver.enable"},
		{"int as bool", "docaDriver:\n  enable: 1\n", "docaDriver.enable"},
		{"invalid bool in custom profile", "profile:\n  multirail: maybe\n", "profile.multirail"},
		{"float pointer", "validation:\n  rdma:\n    ibWriteMinBandwidthGbps: fast\n", "validation.rdma.ibWriteMinBandwidthGbps"},
		{"scalar section", "sriov: 9000\n", "sriov"},
		{"sequence section", "profile: [infiniband]\n", "profile"},
		{"mapping list", "clusterConfig:\n  identifier: group-0\n", "clusterConfig"},
		{"scalar list", "networkNamespaces: default\n", "networkNamespaces"},
		{"nested list item", "validation:\n  checks: [gateway, [icmp]]\n", "validation.checks[1]"},
		{"scalar to struct list item", "docaDriver:\n  env: [THIRD_PARTY_RDMA_MODULES]\n", "docaDriver.env[0]"},
		{"struct list field", "docaDriver:\n  env:\n    - name: A\n      value: [x]\n", "docaDriver.env[0].value"},
		{"string map value", "clusterConfig:\n  - nodeSelector:\n      rack: [a]\n", "clusterConfig[0].nodeSelector.rack"},
		{"ovs map value", "spectrumX:\n  ovsConfig:\n    other: {nested: true}\n", "spectrumX.ovsConfig.other"},
		{"int map value", "clusterConfig:\n  - spectrumX:\n      swPlaneByRail:\n        0: 1.5\n", "clusterConfig[0].spectrumX.swPlaneByRail"},
		{"int map key", "clusterConfig:\n  - spectrumX:\n      swPlaneByRail:\n        rail0: 1\n", "clusterConfig[0].spectrumX.swPlaneByRail"},
		{"int-or-percent float", "maintenance:\n  maxUnavailable: 2.5\n", "maintenance.maxUnavailable"},
		{"int-or-percent bool", "maintenance:\n  maxParallelOperations: true\n", "maintenance.maxParallelOperations"},
		{"int-or-percent sequence", "maintenance:\n  maxUnavailable: [1]\n", "maintenance.maxUnavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireInputRejected(t, tc.source, tc.location)
		})
	}
}

func TestDecodeInputAcceptsTopLevelExtensionSections(t *testing.T) {
	source := `x-site:
  owner: lab-a
  numVsf: 8.5
  nested: [{anything: [1, 2]}]
siteDefaults: &defaults
  ethernetMtu: 9000
legacyFlag: true
sriov: *defaults
`
	input := requireInputAccepted(t, source)

	assert.Equal(t, 9000, input.Config.Sriov.EthernetMtu)
	assert.True(t, input.Present.Has("sriov.ethernetMtu"))
	assert.Equal(t, source, string(input.SourceYAML), "authored extension sections must be retained verbatim")
}

func TestDecodeInputAcceptsLegacyScalarSpellings(t *testing.T) {
	input := requireInputAccepted(t, `nvaieRelease: 9.10
docaDriver:
  enable: yes
  version: 25.04
sriov:
  ethernetMtu: 0x2328
  infinibandMtu: 4_000
  numVfs: +8
validation:
  rdma:
    ibWriteMinBandwidthGbps: 100
maintenance:
  maxParallelOperations: 4
  maxUnavailable: "25%"
clusterConfig:
  - identifier: group-0
    pfs:
      - deviceID: 101d
        pciAddress: 0000:81:00.0
      - deviceID: 1021
      - deviceID: 0x1021
    spectrumX:
      swPlaneByRail:
        0: 1
        0x1: 2
`)
	cfg := input.Config

	// YAML 1.1 string targets keep the authored scalar text.
	assert.Equal(t, "9.10", cfg.NVAIERelease)
	assert.Equal(t, "25.04", cfg.DOCADriver.Version)
	require.Len(t, cfg.ClusterConfig, 1)
	group := cfg.ClusterConfig[0]
	require.Len(t, group.PFs, 3)
	assert.Equal(t, "101d", group.PFs[0].DeviceID)
	assert.Equal(t, "0000:81:00.0", group.PFs[0].PciAddress)
	assert.Equal(t, "1021", group.PFs[1].DeviceID)
	assert.Equal(t, "0x1021", group.PFs[2].DeviceID)

	// YAML 1.1 booleans and integer spellings keep their decoded values.
	assert.True(t, cfg.DOCADriver.Enable)
	assert.Equal(t, 9000, cfg.Sriov.EthernetMtu)
	assert.Equal(t, 4000, cfg.Sriov.InfinibandMtu)
	assert.Equal(t, 8, cfg.Sriov.NumVfs)
	require.NotNil(t, cfg.Validation.RDMA.IBWriteMinBandwidthGbps)
	assert.Equal(t, 100.0, *cfg.Validation.RDMA.IBWriteMinBandwidthGbps)
	assert.Equal(t, map[int]int{0: 1, 1: 2}, group.SpectrumX.SwPlaneByRail)
	assert.Equal(t, "4", cfg.Maintenance.MaxParallelOperations.String())
	assert.Equal(t, "25%", cfg.Maintenance.MaxUnavailable.String())
}

// Kubernetes label values and OVS other_config values are strings. yaml.v2
// previously bound plain numeric and boolean scalars to their exact text, and
// unquoted label values such as `present: true` are common in hand-written
// selectors.
func TestDecodeInputAcceptsPlainScalarsInStringMaps(t *testing.T) {
	input := requireInputAccepted(t, `spectrumX:
  ovsConfig:
    max-idle: 0
clusterConfig:
  - identifier: group-0
    nodeSelector:
      feature.node.kubernetes.io/pci-15b3.present: true
      rack: 12
`)
	assert.Equal(t, map[string]string{"max-idle": "0"}, input.Config.SpectrumX.OVSConfig)
	assert.Equal(t, map[string]string{
		"feature.node.kubernetes.io/pci-15b3.present": "true",
		"rack": "12",
	}, input.Config.ClusterConfig[0].NodeSelector)
}

func TestDecodeInputAcceptsNullFalseAndZero(t *testing.T) {
	input := requireInputAccepted(t, `profile: null
workload: ~
clusterConfig: null
networkNamespaces: []
nvIpam: {}
docaDriver:
  enable: false
  env: []
sriov:
  numVfs: 0
  ethernetMtu: null
maintenance:
  maxUnavailable: 0
validation:
  connectivity: false
  rdma: null
  checks: []
spectrumX:
  ovsConfig: {}
`)
	cfg := input.Config

	assert.Nil(t, cfg.Profile)
	assert.False(t, cfg.DOCADriver.Enable)
	assert.True(t, input.Present.Has("docaDriver.enable"))
	assert.True(t, input.Present.Has("sriov.numVfs"))
	assert.False(t, input.Present.Has("sriov.ethernetMtu"), "null remains unset")
	assert.False(t, input.Present.Has("profile"))
	require.NotNil(t, cfg.Validation.Connectivity)
	assert.False(t, *cfg.Validation.Connectivity)
	assert.Equal(t, "0", cfg.Maintenance.MaxUnavailable.String())
}

func TestDecodeInputValidatesAliasesAndMergesAtUsagePath(t *testing.T) {
	t.Run("alias of invalid extension anchor", func(t *testing.T) {
		requireInputRejected(t, "x-defaults: &d\n  numVsf: 8\nsriov: *d\n", "sriov.numVsf")
	})
	t.Run("alias type mismatch", func(t *testing.T) {
		requireInputRejected(t, "x-defaults: &d\n  numVfs: 8.5\nsriov: *d\n", "sriov.numVfs")
	})
	t.Run("scalar alias type mismatch", func(t *testing.T) {
		requireInputRejected(t, "x-mtu: &mtu jumbo\nsriov:\n  ethernetMtu: *mtu\n", "sriov.ethernetMtu")
	})
	t.Run("unknown key merged into list item", func(t *testing.T) {
		requireInputRejected(t, `x-pf: &pf
  traffic: east-west
  rial: 1
clusterConfig:
  - pfs:
      - <<: *pf
        pciAddress: "0000:03:00.0"
`, "clusterConfig[0].pfs[0].rial")
	})
	t.Run("unknown key from merge sequence", func(t *testing.T) {
		requireInputRejected(t, `x-a: &a {numVfs: 8}
x-b: &b {prioirty: 90}
sriov:
  <<: [*a, *b]
`, "sriov.prioirty")
	})
	t.Run("root merge brings known section", func(t *testing.T) {
		requireInputRejected(t, "x-base: &base\n  docaDriver:\n    enabel: false\n<<: *base\n", "docaDriver.enabel")
	})
	t.Run("shadowed merge value rejected by the decoder", func(t *testing.T) {
		// yaml.v2 decodes merged values before explicit keys replace them.
		requireInputRejected(t, "x-base: &b {ethernetMtu: jumbo}\nsriov:\n  <<: *b\n  ethernetMtu: 9000\n", "ethernetMtu")
	})

	t.Run("valid aliases and merges", func(t *testing.T) {
		input := requireInputAccepted(t, `x-mtu: &mtu 9000
x-sriov: &sriov
  numVfs: 4
  priority: 90
x-pf: &pf
  traffic: east-west
sriov:
  <<: *sriov
  numVfs: 8
  ethernetMtu: *mtu
clusterConfig:
  - identifier: group-0
    pfs:
      - <<: *pf
        rail: 0
      - <<: [*pf]
        rail: 1
`)
		assert.Equal(t, 8, input.Config.Sriov.NumVfs)
		assert.Equal(t, 90, input.Config.Sriov.Priority)
		assert.Equal(t, 9000, input.Config.Sriov.EthernetMtu)
		require.Len(t, input.Config.ClusterConfig[0].PFs, 2)
		assert.Equal(t, "east-west", input.Config.ClusterConfig[0].PFs[1].Traffic)
		require.NotNil(t, input.Config.ClusterConfig[0].PFs[1].Rail)
		assert.Equal(t, 1, *input.Config.ClusterConfig[0].PFs[1].Rail)
	})
}

// Raw validation is limited to spelling and YAML types. Domain rules remain
// in post-merge normalization so a higher-precedence layer can still repair a
// well-typed value.
func TestDecodeInputLeavesSemanticValidationToResolvedConfig(t *testing.T) {
	input := requireInputAccepted(t, "maintenance:\n  maxUnavailable: \"150%\"\nnvIpam:\n  perNodeBlockSize: 0\n")

	cfg, err := CloneConfig(input.Config)
	require.NoError(t, err)
	err = NormalizeResolvedConfigWithPresence(cfg, validationSource, input.Present)
	require.Error(t, err)
	assert.ErrorContains(t, err, "maintenance")

	require.NoError(t, ApplyOverrides(input.Config, []configinput.Override{
		{Flag: "max-unavailable", Path: "maintenance.maxUnavailable", Value: IntOrPercentFromString("25%")},
		{Flag: "per-node-block-size", Path: "nvIpam.perNodeBlockSize", Value: 10},
	}))
	require.NoError(t, NormalizeResolvedConfigWithPresence(input.Config, validationSource, input.Present))
}

func TestDecodeInputAcceptsRepositoryAndMarshaledConfigs(t *testing.T) {
	t.Run("embedded defaults", func(t *testing.T) {
		_, err := DefaultInput()
		require.NoError(t, err)
	})

	t.Run("repository cluster-config", func(t *testing.T) {
		source, err := os.ReadFile(filepath.Join("..", "..", "cluster-config.yaml"))
		require.NoError(t, err)
		_, err = DecodeInput(source, "cluster-config.yaml")
		require.NoError(t, err)
	})

	t.Run("saved discovery output", func(t *testing.T) {
		cfg, err := DefaultLaunchKitConfig()
		require.NoError(t, err)
		rail, numa := 0, 1
		minBandwidth := 100.0
		cfg.Validation.RDMA.IBWriteMinBandwidthGbps = &minBandwidth
		cfg.NetworkOperator.SecondaryNetwork = &SecondaryNetworkPolicy{Multus: ManagementExternal}
		cfg.Profile = &Profile{Fabric: "ethernet", Deployment: "sriov", Multirail: true, MultirailSet: true,
			IgnoreARP: false, IgnoreARPSet: true, SpectrumX: &ProfileSpectrumX{Enable: true, NumberOfPlanes: 2}}
		cfg.ClusterConfig = []ClusterConfig{{
			Identifier: "group-0", MachineType: "machine-a", GPUType: "gpu-a", LinkType: "Ethernet",
			NetplanManagementUnknown: true, PresetApplied: true,
			PresetDeviation: []PresetDeviationEntry{{Field: "pfs", Expected: "2", Got: "1", Detail: "missing"}},
			SpectrumX:       &SpectrumXGroupConfig{PlatformType: "p", SwPlaneByRail: map[int]int{0: 1}},
			Capabilities:    &ClusterCapabilities{Nodes: &NodesCapabilities{Sriov: true, Rdma: true}},
			PFs: []PFConfig{{DeviceID: "1021", PciAddress: "0000:03:00.0", Traffic: "east-west",
				Rail: &rail, NumaNode: &numa, GPUProximity: "PIX"}},
			WorkerNodes:  []string{"node-a"},
			NodeSelector: map[string]string{MachineLabelKey: "machine-a-gpu-a"},
		}}
		cfg.DiscoveredSecondaryNetwork = &SecondaryNetworkObservation{
			Multus: ComponentObservation{Status: "present", Installers: []InstallerReference{{Namespace: "ns", Name: "n", UID: "u"}}},
		}
		cfg.DiscoveredDOCAHost = []DOCAHostObservation{{Node: "node-a", Status: "installed", Version: "3.2.0"}}
		cfg.DiscoveredDOCAHostScope = &DOCAHostScope{WorkerNodes: []string{"node-a"}, MembershipKnown: true}
		cfg.DiscoveredOCPOperators = []DiscoveredOCPOperator{{Package: "sriov-network-operator", Namespace: "ns"}}
		cfg.OCPOperatorInstall = &OCPOperatorInstallConfig{Manage: true,
			Operators:      []OCPOperatorSubscription{{Package: "p", Namespace: "ns", Channel: "stable", Source: "s", SourceNamespace: "m"}},
			OperatorGroups: []OCPOperatorGroup{{Name: "g", Namespace: "ns", TargetNamespaces: []string{"ns"}}}}

		saved, err := yaml.Marshal(cfg)
		require.NoError(t, err)
		input, err := DecodeInput(saved, "saved.yaml")
		require.NoError(t, err, "a config written by Launch Kit must remain loadable:\n%s", saved)
		assert.True(t, input.Present.Has("profile.ignoreARP"))
	})
}
