// Copyright 2026 NVIDIA CORPORATION & AFFILIATES
//
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nvidia/k8s-launch-kit/pkg/assets"
	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/nvidia/k8s-launch-kit/pkg/configflags"
	apperrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin"
	"github.com/nvidia/k8s-launch-kit/pkg/options"
	"github.com/nvidia/k8s-launch-kit/pkg/resolve"
	"github.com/nvidia/k8s-launch-kit/pkg/ui"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type fakeProfileDiscoveryPlugin struct {
	networkoperatorplugin.NetworkOperatorPlugin
	groups       []config.ClusterConfig
	mutateConfig func(*config.LaunchKitConfig)
}

func (p *fakeProfileDiscoveryPlugin) DiscoverClusterConfig(
	_ context.Context,
	_ client.Client,
	cfg *config.LaunchKitConfig,
) error {
	if p.mutateConfig != nil {
		p.mutateConfig(cfg)
	}
	cfg.ClusterConfig = append([]config.ClusterConfig(nil), p.groups...)
	return nil
}

const profileDiscoveryBaseConfig = `networkOperator:
  version: v26.4.0
  componentVersion: network-operator-v26.4.0
  repository: nvcr.io/nvidia/mellanox
  namespace: nvidia-network-operator
docaDriver:
  enable: true
profile:
  # user-selected fabric
  fabric: ethernet
  deployment: host_device
  multirail: true
`

const profileDiscoveryConfigWithoutProfile = `networkOperator:
  version: v26.4.0
  componentVersion: network-operator-v26.4.0
  selectedRelease: "26.4"
  repository: nvcr.io/nvidia/mellanox
  namespace: nvidia-network-operator
docaDriver:
  enable: true
`

func newProfileDiscoveryLauncher(opts options.Options, groups []config.ClusterConfig) *Launcher {
	launcher := New(opts)
	launcher.ui = ui.NewSilent()
	launcher.plugins[networkoperatorplugin.PluginName] = &fakeProfileDiscoveryPlugin{groups: groups}
	return launcher
}

func TestInvalidHostFieldFailsBeforeDiscoveryOrGeneration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cluster-config.yaml")
	source := []byte("sriov: {numVsf: 16}\n")
	require.NoError(t, os.WriteFile(path, source, 0o600))
	output := filepath.Join(dir, "deployment")
	launcher := newProfileDiscoveryLauncher(options.Options{UserConfig: path, SaveDeploymentFiles: output}, nil)
	launcher.plugins[networkoperatorplugin.PluginName].(*fakeProfileDiscoveryPlugin).mutateConfig = func(*config.LaunchKitConfig) {
		t.Fatal("invalid seed reached the discovery plugin")
	}
	for _, err := range []error{launcher.discoverClusterConfig(), launcher.executeGeneration(path)} {
		var structured *apperrors.StructuredError
		require.ErrorAs(t, err, &structured)
		assert.Equal(t, apperrors.ExitValidation, structured.ExitCode)
		assert.Contains(t, structured.Message, "sriov.numVsf")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, source, data)
	assert.NoDirExists(t, output)
}

func TestDiscoverFreshConfigIgnoresReferenceProfile(t *testing.T) {
	tmpDir := t.TempDir()
	referenceConfig := filepath.Join(tmpDir, "l8k-config.yaml")
	outputConfig := filepath.Join(tmpDir, "cluster-config.yaml")
	require.NoError(t, os.WriteFile(referenceConfig, []byte(profileDiscoveryBaseConfig), 0o600))
	t.Chdir(tmpDir)

	launcher := newProfileDiscoveryLauncher(options.Options{
		SaveClusterConfig: outputConfig,
	}, []config.ClusterConfig{{Identifier: "group-a", LinkType: "InfiniBand"}})

	require.NoError(t, launcher.discoverClusterConfig())

	got, err := config.LoadFullConfig(outputConfig, launcher.logger)
	require.NoError(t, err)
	require.NotNil(t, got.Profile)
	assert.Equal(t, "infiniband", got.Profile.Fabric)
	assert.Equal(t, "sriov", got.Profile.Deployment)
	assert.True(t, got.Profile.Multirail)
	assert.True(t, got.Profile.MultirailSet)
	assert.Equal(t, "infiniband", launcher.result.Profile["fabric"])
	assert.Equal(t, "sriov", launcher.result.Profile["deployment"])

	data, err := os.ReadFile(outputConfig)
	require.NoError(t, err)
	assert.Contains(t, string(data), "# user-selected fabric",
		"profile documentation comments should survive write-back")
	assert.Contains(t, string(data), "networkNamespaces:")
	assert.NotContains(t, string(data), "podNamespace:")
	assert.NotContains(t, string(data), "currentNetworkNamespace:")
}

func TestDiscoverFreshEmbeddedDefaultsHardwareReleaseAboveCanonical(t *testing.T) {
	t.Chdir(t.TempDir())
	outputConfig := filepath.Join(t.TempDir(), "cluster-config.yaml")
	launcher := newProfileDiscoveryLauncher(options.Options{
		SaveClusterConfig: outputConfig,
		ConfigDir:         t.TempDir(),
		SpectrumX:         true,
		SPCXVersion:       "RA2.1",
		TopologyScheme:    config.SpectrumXTopology2Tier,
	}, []config.ClusterConfig{{
		Identifier:  "group-a",
		GPUType:     "NVIDIA-H100",
		LinkType:    "Ethernet",
		WorkerNodes: []string{"worker-a"},
		PFs: []config.PFConfig{{
			DeviceID: "1023",
			Traffic:  "east-west",
		}},
	}})

	require.NoError(t, launcher.discoverClusterConfig())
	got, err := config.LoadFullConfig(outputConfig, launcher.logger)
	require.NoError(t, err)
	require.NotNil(t, got.NetworkOperator)
	assert.Equal(t, "26.1", got.NetworkOperator.SelectedRelease)
	require.NotNil(t, got.Profile)
	require.NotNil(t, got.Profile.SpectrumX)
	assert.Equal(t, "RA2.1", got.Profile.SpectrumX.SPCXVersion)
}

func TestDiscoverPreservesUserConfigOutsideClusterConfig(t *testing.T) {
	tmpDir := t.TempDir()
	inputConfig := filepath.Join(tmpDir, "input.yaml")
	outputConfig := filepath.Join(tmpDir, "output.yaml")
	partial := `networkOperator:
  selectedRelease: "26.4"
  version: user-version
  componentVersion: user-component-version
  repository: user.example.com/components
  operatorRepository: user.example.com/operator
  helmRepoURL: https://user.example.com/charts
  namespace: user-network-operator
  imagePullSecrets: [user-secret]
docaDriver:
  enable: true
  version: user-doca-version
networkNamespaces: [user-namespace]
validation:
  connectivity: false
  mode: quick
  checks: []
  gpuDirect:
    enabled: false
    gpuResourceType: nvidia.com/gpu
profile:
  deployment: host_device
  multirail: false
clusterConfig:
  - identifier: stale-group
`
	require.NoError(t, os.WriteFile(inputConfig, []byte(partial), 0o600))

	groups := []config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet"}}
	launcher := newProfileDiscoveryLauncher(options.Options{
		UserConfig:        inputConfig,
		SaveClusterConfig: outputConfig,
	}, groups)
	launcher.plugins[networkoperatorplugin.PluginName] = &fakeProfileDiscoveryPlugin{
		groups: groups,
		mutateConfig: func(cfg *config.LaunchKitConfig) {
			cfg.NetworkOperator.Version = "discovery-version"
			cfg.DOCADriver.Enable = false
			cfg.NetworkNamespaces = []string{"discovery-namespace"}
			cfg.Validation.GPUDirect.Enabled = true
			cfg.Profile.Fabric = "ethernet"
		},
	}

	require.NoError(t, launcher.discoverClusterConfig())

	got, err := config.LoadFullConfig(outputConfig, launcher.logger)
	require.NoError(t, err)
	require.NotNil(t, got.NetworkOperator)
	assert.Equal(t, "26.4", got.NetworkOperator.SelectedRelease)
	assert.Equal(t, "user-version", got.NetworkOperator.Version)
	assert.Equal(t, "user-component-version", got.NetworkOperator.ComponentVersion)
	assert.Equal(t, "user.example.com/components", got.NetworkOperator.Repository)
	assert.Equal(t, "user.example.com/operator", got.NetworkOperator.OperatorRepository)
	assert.Equal(t, "https://user.example.com/charts", got.NetworkOperator.HelmRepoURL)
	assert.Equal(t, "user-network-operator", got.NetworkOperator.Namespace)
	assert.Equal(t, []string{"user-secret"}, got.NetworkOperator.ImagePullSecrets)
	require.NotNil(t, got.DOCADriver)
	assert.True(t, got.DOCADriver.Enable)
	assert.Equal(t, "user-doca-version", got.DOCADriver.Version)
	assert.Equal(t, []string{"user-namespace"}, got.NetworkNamespaces)
	require.NotNil(t, got.Validation)
	require.NotNil(t, got.Validation.Connectivity)
	assert.False(t, *got.Validation.Connectivity)
	assert.Empty(t, got.Validation.Checks)
	assert.False(t, got.Validation.GPUDirect.Enabled)
	require.NotNil(t, got.Profile)
	assert.Empty(t, got.Profile.Fabric)
	assert.Equal(t, "host_device", got.Profile.Deployment)
	assert.False(t, got.Profile.Multirail)
	assert.True(t, got.Profile.MultirailSet)
	require.Len(t, got.ClusterConfig, 1)
	assert.Equal(t, "group-a", got.ClusterConfig[0].Identifier)
}

func TestDiscoverPreservesUserFieldPresenceAcrossRefreshes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cluster-config.yaml")
	source := []byte(`networkOperator:
  selectedRelease: "" # custom coordinates
  version: custom
docaDriver:
  version: custom
nvIpam:
  offset: 0
profile:
  fabric: ethernet
validation:
  checks: []
extension:
  userOwned: keep-me
`)
	require.NoError(t, os.WriteFile(path, source, 0o600))
	before, err := config.DecodeInput(source, path)
	require.NoError(t, err)
	expected, err := resolve.Resolve(resolve.Request{Input: before, ApplyHardwareDefaults: true})
	require.NoError(t, err)
	groups := []config.ClusterConfig{{Identifier: "fresh", LinkType: "Ethernet"}}
	for range 2 {
		launcher := newProfileDiscoveryLauncher(options.Options{UserConfig: path}, groups)
		require.NoError(t, launcher.discoverClusterConfig())
		after, err := config.LoadInput(path, launcher.logger)
		require.NoError(t, err)
		for field := range before.Present {
			assert.True(t, after.Present.Has(field), "lost explicit field %s", field)
		}
		for _, field := range []string{"docaDriver.enable", "profile.deployment", "profile.multirail"} {
			assert.False(t, after.Present.Has(field), "invented explicit field %s", field)
		}
		actual, err := resolve.Resolve(resolve.Request{Input: after, ApplyHardwareDefaults: true})
		require.NoError(t, err)
		assert.Equal(t, expected.Config.NetworkOperator, actual.Config.NetworkOperator)
		assert.Equal(t, expected.Config.DOCADriver, actual.Config.DOCADriver)
		assert.Equal(t, expected.Config.Profile, actual.Config.Profile)
		assert.Equal(t, expected.Config.NvIpam, actual.Config.NvIpam)
		assert.Equal(t, groups[0].Identifier, actual.Config.ClusterConfig[0].Identifier)
		assert.Contains(t, string(after.SourceYAML), "# custom coordinates")
		assert.Contains(t, string(after.SourceYAML), "userOwned: keep-me")
	}
}

func TestDiscoverCLIOverridesPersistAndRemainStableOnRerun(t *testing.T) {
	tmpDir := t.TempDir()
	inputConfig := filepath.Join(tmpDir, "input.yaml")
	firstOutput := filepath.Join(tmpDir, "first.yaml")
	secondOutput := filepath.Join(tmpDir, "second.yaml")
	require.NoError(t, os.WriteFile(inputConfig, []byte(profileDiscoveryBaseConfig), 0o600))
	groups := []config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet"}}

	first := newProfileDiscoveryLauncher(options.Options{
		UserConfig:        inputConfig,
		SaveClusterConfig: firstOutput,
		Fabric:            "infiniband",
		DeploymentType:    "rdma_shared",
		Multirail:         false,
		MultirailSet:      true,
	}, groups)
	require.NoError(t, first.discoverClusterConfig())

	second := newProfileDiscoveryLauncher(options.Options{
		UserConfig:        firstOutput,
		SaveClusterConfig: secondOutput,
	}, groups)
	require.NoError(t, second.discoverClusterConfig())

	got, err := config.LoadFullConfig(secondOutput, second.logger)
	require.NoError(t, err)
	require.NotNil(t, got.Profile)
	assert.Equal(t, "infiniband", got.Profile.Fabric)
	assert.Equal(t, "rdma_shared", got.Profile.Deployment)
	assert.False(t, got.Profile.Multirail)
	assert.True(t, got.Profile.MultirailSet)
}

func TestDiscoverPersistsSpectrumXHardwareDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	inputConfig := filepath.Join(tmpDir, "l8k-config.yaml")
	outputConfig := filepath.Join(tmpDir, "output.yaml")
	require.NoError(t, os.WriteFile(inputConfig, []byte(profileDiscoveryConfigWithoutProfile), 0o600))
	t.Chdir(tmpDir)

	launcher := newProfileDiscoveryLauncher(options.Options{
		SaveClusterConfig: outputConfig,
		SpectrumX:         true,
		SPCXVersion:       "RA2.2",
		TopologyScheme:    config.SpectrumXTopology2Tier,
	}, []config.ClusterConfig{{
		Identifier: "group-a",
		LinkType:   "Ethernet",
		PFs: []config.PFConfig{{
			DeviceID: "1023",
			Traffic:  "east-west",
		}},
	}})

	require.NoError(t, launcher.discoverClusterConfig())

	got, err := config.LoadFullConfig(outputConfig, launcher.logger)
	require.NoError(t, err)
	require.NotNil(t, got.Profile)
	require.NotNil(t, got.Profile.SpectrumX)
	assert.Equal(t, "ethernet", got.Profile.Fabric)
	assert.Equal(t, "sriov", got.Profile.Deployment)
	assert.True(t, got.Profile.Multirail)
	assert.True(t, got.Profile.SpectrumX.Enable)
	assert.Equal(t, "RA2.2", got.Profile.SpectrumX.SPCXVersion)
	assert.Equal(t, "swplb", got.Profile.SpectrumX.MultiplaneMode)
	assert.Equal(t, 2, got.Profile.SpectrumX.NumberOfPlanes)
}

func TestDiscoverDoesNotCreateMissingProfileForUserConfig(t *testing.T) {
	tmpDir := t.TempDir()
	inputConfig := filepath.Join(tmpDir, "input.yaml")
	outputConfig := filepath.Join(tmpDir, "output.yaml")
	require.NoError(t, os.WriteFile(inputConfig, []byte(profileDiscoveryConfigWithoutProfile), 0o600))

	launcher := newProfileDiscoveryLauncher(options.Options{
		UserConfig:        inputConfig,
		SaveClusterConfig: outputConfig,
	}, []config.ClusterConfig{{Identifier: "group-a"}})

	require.NoError(t, launcher.discoverClusterConfig())

	got, err := config.LoadFullConfig(outputConfig, launcher.logger)
	require.NoError(t, err)
	assert.Nil(t, got.Profile)
}

func TestDiscoverPreservesExplicitFalseFromReferenceConfig(t *testing.T) {
	tmpDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tmpDir, "l8k-config.yaml"), []byte(`docaDriver:
  enable: false
`), 0o600))
	t.Chdir(tmpDir)
	outputConfig := filepath.Join(tmpDir, "output.yaml")
	launcher := newProfileDiscoveryLauncher(options.Options{SaveClusterConfig: outputConfig},
		[]config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet"}})

	require.NoError(t, launcher.discoverClusterConfig())
	got, err := config.LoadInput(outputConfig, launcher.logger)
	require.NoError(t, err)
	assert.False(t, got.Config.DOCADriver.Enable)
}

func TestDiscoverAppliesCLIOverrideBeforeNormalization(t *testing.T) {
	tmpDir := t.TempDir()
	inputConfig := filepath.Join(tmpDir, "input.yaml")
	outputConfig := filepath.Join(tmpDir, "output.yaml")
	require.NoError(t, os.WriteFile(inputConfig, []byte(`profile:
  fabric: ethernet
  deployment: sriov
  multirail: true
  spectrumX:
    enable: true
    spcxVersion: RA2.2
    multiplaneMode: none
    numberOfPlanes: 1
    topologyType: invalid-old-value
networkOperator:
  selectedRelease: "26.4"
`), 0o600))
	launcher := newProfileDiscoveryLauncher(options.Options{
		UserConfig:        inputConfig,
		SaveClusterConfig: outputConfig,
		TopologyScheme:    config.SpectrumXTopology2Tier,
	}, []config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet"}})

	require.NoError(t, launcher.discoverClusterConfig())
	got, err := config.LoadInput(outputConfig, launcher.logger)
	require.NoError(t, err)
	assert.Equal(t, config.SpectrumXTopology2Tier, got.Config.Profile.SpectrumX.TopologyType)
}

func TestDiscoverAppliesCLIProfileOverridesWhenUserProfileIsMissing(t *testing.T) {
	tmpDir := t.TempDir()
	inputConfig := filepath.Join(tmpDir, "input.yaml")
	outputConfig := filepath.Join(tmpDir, "output.yaml")
	require.NoError(t, os.WriteFile(inputConfig, []byte(profileDiscoveryConfigWithoutProfile), 0o600))

	launcher := newProfileDiscoveryLauncher(options.Options{
		UserConfig:        inputConfig,
		SaveClusterConfig: outputConfig,
		Fabric:            "infiniband",
		DeploymentType:    "rdma_shared",
		Multirail:         false,
		MultirailSet:      true,
	}, []config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet"}})

	require.NoError(t, launcher.discoverClusterConfig())

	got, err := config.LoadFullConfig(outputConfig, launcher.logger)
	require.NoError(t, err)
	require.NotNil(t, got.Profile)
	assert.Equal(t, "infiniband", got.Profile.Fabric)
	assert.Equal(t, "rdma_shared", got.Profile.Deployment)
	assert.False(t, got.Profile.Multirail)
	assert.True(t, got.Profile.MultirailSet)
	assert.Empty(t, got.Profile.Routing)
}

func TestDiscoverPersistsSpectrumXConfigMapOverride(t *testing.T) {
	dir := t.TempDir()
	inputPath := filepath.Join(dir, "cluster-config.yaml")
	profilePath := filepath.Join(dir, "profile.yaml")
	require.NoError(t, os.WriteFile(inputPath, []byte(`networkOperator:
  selectedRelease: "26.7"
profile:
  multirail: true
  spectrumX:
    enable: true
    spcxVersion: RA2.3
    multiplaneMode: none
    numberOfPlanes: 1
    topologyType: 2-tier
`), 0o600))
	require.NoError(t, os.WriteFile(profilePath, []byte(`apiVersion: v1
kind: ConfigMap
metadata:
  name: site-ra23-profile
data:
  profile: |
    useSoftwareCCAlgorithm: true
`), 0o600))
	launcher := newProfileDiscoveryLauncher(options.Options{
		UserConfig:        inputPath,
		SaveClusterConfig: inputPath,
		SpectrumXConfig:   profilePath,
	}, []config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet"}})
	require.NoError(t, launcher.discoverClusterConfig())
	got, err := config.LoadInput(inputPath, launcher.logger)
	require.NoError(t, err)
	assert.Equal(t, "site-ra23-profile", got.Config.Profile.SpectrumX.ConfigMapName)
	assert.Equal(t, "useSoftwareCCAlgorithm: true\n", got.Config.Profile.SpectrumX.Profile)
	assert.False(t, got.Present.Has("networkOperator.version"))
	assert.False(t, got.Present.Has("profile.deployment"))
}

func TestDiscoverSavesUncertainSecondaryNetworkEvidence(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		for _, status := range []string{config.InstallerUnavailable, config.InstallerAmbiguous} {
			t.Run(fmt.Sprintf("refresh=%t/%s", refresh, status), func(t *testing.T) {
				tmp := t.TempDir()
				t.Chdir(tmp)
				input := filepath.Join(tmp, "input.yaml")
				output := filepath.Join(tmp, "output.yaml")
				source := profileDiscoveryBaseConfig + "# retain custom state\ncustomKey: keep-me\n"
				source = strings.Replace(source, "networkOperator:\n", "networkOperator:\n  secondaryNetwork:\n    multus: auto\n    cniPlugins: external\n", 1)
				require.NoError(t, os.WriteFile(input, []byte(source), 0o600))
				opts := options.Options{SaveClusterConfig: output}
				if refresh {
					opts.UserConfig = input
				} else {
					require.NoError(t, os.WriteFile(filepath.Join(tmp, "l8k-config.yaml"), []byte(source), 0o600))
				}
				launcher := newProfileDiscoveryLauncher(opts, []config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet"}})
				launcher.plugins[networkoperatorplugin.PluginName].(*fakeProfileDiscoveryPlugin).mutateConfig = func(cfg *config.LaunchKitConfig) {
					cfg.DiscoveredSecondaryNetwork = &config.SecondaryNetworkObservation{Multus: config.ComponentObservation{Status: status, Reason: "fixture uncertainty"}, CNIPlugins: config.ComponentObservation{Status: config.InstallerNotDetected}}
				}
				require.NoError(t, launcher.discoverClusterConfig())
				got, err := config.LoadFullConfig(output, launcher.logger)
				require.NoError(t, err)
				require.NotNil(t, got.DiscoveredSecondaryNetwork)
				assert.Equal(t, status, got.DiscoveredSecondaryNetwork.Multus.Status)
				assert.Equal(t, config.ManagementAuto, got.NetworkOperator.SecondaryNetwork.Multus)
				assert.Equal(t, config.ManagementExternal, got.NetworkOperator.SecondaryNetwork.CNIPlugins)
				if refresh {
					raw, readErr := os.ReadFile(output)
					require.NoError(t, readErr)
					assert.Contains(t, string(raw), "customKey: keep-me")
					assert.Contains(t, string(raw), "# retain custom state")
				}
				_, err = config.ResolveSecondaryNetworkRendering(got)
				require.ErrorContains(t, err, "cannot resolve automatic multus ownership")
			})
		}
	}
}

func TestDiscoverDOCAHostRoundTrip(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		for _, mixed := range []bool{false, true} {
			t.Run(fmt.Sprintf("refresh=%t/mixed=%t", refresh, mixed), func(t *testing.T) {
				tmp := t.TempDir()
				t.Chdir(tmp)
				inputPath := filepath.Join(tmp, "input.yaml")
				outputPath := filepath.Join(tmp, "discovered.yaml")
				// No enable field: refresh must preserve its omission and
				// unrelated custom keys/comments, not serialize merged defaults.
				require.NoError(t, os.WriteFile(inputPath, []byte("# retain owner settings\ncustomKey: keep\nprofile: {fabric: ethernet}\n"), 0o600))
				opts := options.Options{SaveClusterConfig: outputPath, ConfigDir: tmp}
				if refresh {
					opts.UserConfig = inputPath
				}
				launcher := newProfileDiscoveryLauncher(opts, []config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet", WorkerNodes: []string{"worker-a", "worker-b"}}})
				output := &testOutput{}
				launcher.ui = output
				launcher.plugins[networkoperatorplugin.PluginName].(*fakeProfileDiscoveryPlugin).mutateConfig = func(cfg *config.LaunchKitConfig) {
					second := config.DOCAHostObservation{Node: "worker-b", Status: config.DOCAHostInstalled, Version: "3.5.0-041000"}
					if mixed {
						second.Status, second.Version = config.DOCAHostNotInstalled, ""
					}
					cfg.DiscoveredDOCAHost = []config.DOCAHostObservation{
						{Node: "worker-a", Status: config.DOCAHostInstalled, Version: "3.5.0-041000"}, second,
					}
				}
				require.NoError(t, launcher.discoverClusterConfig())
				got, err := config.LoadInput(outputPath, launcher.logger)
				require.NoError(t, err)
				require.Len(t, got.Config.DiscoveredDOCAHost, 2)
				if mixed {
					assert.Contains(t, strings.Join(output.warnings, "\n"), "set docaDriver.enable explicitly")
					assert.False(t, got.Present.Has("docaDriver.enable"), "unresolved choice must survive save/load")
					err := launcher.executeGeneration(outputPath)
					require.ErrorContains(t, err, "set docaDriver.enable explicitly")
				} else {
					resolved, err := resolve.Resolve(resolve.Request{Input: got, ApplyHardwareDefaults: true})
					require.NoError(t, err)
					assert.False(t, resolved.Config.DOCADriver.Enable)
				}
				if refresh {
					raw, err := os.ReadFile(outputPath)
					require.NoError(t, err)
					assert.Contains(t, string(raw), "customKey: keep")
					assert.Contains(t, string(raw), "# retain owner settings")
					assert.False(t, got.Present.Has("docaDriver.enable"))
				}
			})
		}
	}
}

func TestDiscoverRefreshReplacesMalformedSavedDOCAHostEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, snapshot, expectedError string
	}{
		{"missing version", "- {node: worker-a, status: installed}", "has no package version"},
		{"invalid status", "- {node: worker-a, status: malformed}", "has invalid status"},
		{"duplicate node", "- {node: worker-a, status: unknown}\n- {node: worker-a, status: not-installed}", "unique, nonempty node names"},
		{"duplicate scope", "- {node: worker-a, status: installed, version: 3.5.0-1}\ndiscoveredDocaHostScope: {workerNodes: [worker-a, worker-a], membershipKnown: true}", "unique, nonempty workerNodes"},
		{"empty complete scope", "- {node: worker-a, status: installed, version: 3.5.0-1}\ndiscoveredDocaHostScope: {workerNodes: [], membershipKnown: true}", "requires nonempty workerNodes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			inputPath := filepath.Join(tmp, "input.yaml")
			outputPath := filepath.Join(tmp, "refreshed.yaml")
			source := profileDiscoveryBaseConfig + "# retain owner settings\ncustomKey: keep\ndiscoveredDocaHost:\n" + tc.snapshot + "\n"
			require.NoError(t, os.WriteFile(inputPath, []byte(source), 0o600))
			launcher := newProfileDiscoveryLauncher(options.Options{UserConfig: inputPath, SaveClusterConfig: outputPath},
				[]config.ClusterConfig{{Identifier: "group-a", WorkerNodes: []string{"worker-a"}, LinkType: "Ethernet"}})
			// Generation must still reject invalid snapshots; only the discovery
			// bootstrap may discard observations that this operation replaces.
			require.ErrorContains(t, launcher.executeGeneration(inputPath), tc.expectedError)
			refreshed := []config.DOCAHostObservation{{Node: "worker-a", Status: config.DOCAHostNotInstalled}}
			probed := false
			launcher.plugins[networkoperatorplugin.PluginName].(*fakeProfileDiscoveryPlugin).mutateConfig = func(cfg *config.LaunchKitConfig) {
				probed = true
				assert.Empty(t, cfg.DiscoveredDOCAHost, "bootstrap must not consume the invalid saved snapshot")
				assert.Nil(t, cfg.DiscoveredDOCAHostScope)
				original, err := os.ReadFile(inputPath)
				require.NoError(t, err)
				assert.Equal(t, source, string(original), "discarding bootstrap evidence must not mutate the source YAML")
				cfg.DiscoveredDOCAHost = refreshed
			}
			require.NoError(t, launcher.discoverClusterConfig())
			assert.True(t, probed)
			got, err := config.LoadInput(outputPath, launcher.logger)
			require.NoError(t, err)
			assert.Equal(t, refreshed, got.Config.DiscoveredDOCAHost)
			assert.Nil(t, got.Config.DiscoveredDOCAHostScope)
			assert.True(t, got.Config.DOCADriver.Enable, "an explicit true must survive snapshot refresh")
			assert.True(t, got.Present.Has("docaDriver.enable"))
			saved, err := os.ReadFile(outputPath)
			require.NoError(t, err)
			assert.Contains(t, string(saved), "# retain owner settings\ncustomKey: keep")
			original, err := os.ReadFile(inputPath)
			require.NoError(t, err)
			assert.Equal(t, source, string(original))
			_, err = resolve.Resolve(resolve.Request{Input: got, ApplyHardwareDefaults: true})
			require.NoError(t, err, "replacement evidence must pass normal generation validation")
		})
	}
}

func TestDiscoverClearsPreviousHostScopeWhenRefreshingEvidence(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("refresh=%t", refresh), func(t *testing.T) {
			tmp := t.TempDir()
			t.Chdir(tmp)
			input := filepath.Join(tmp, "l8k-config.yaml")
			output := filepath.Join(tmp, "discovered.yaml")
			source := `profile: {fabric: ethernet}
# retain owner setting
customKey: keep
discoveredDocaHost:
  - {node: old-worker, status: installed, version: 3.5.0-1}
discoveredDocaHostScope: {workerNodes: [old-worker], membershipKnown: true}
`
			require.NoError(t, os.WriteFile(input, []byte(source), 0o600))
			opts := options.Options{SaveClusterConfig: output}
			if refresh {
				opts.UserConfig = input
			}
			launcher := newProfileDiscoveryLauncher(opts, []config.ClusterConfig{{Identifier: "new-source", WorkerNodes: []string{"new-worker"}, LinkType: "Ethernet"}})
			launcher.plugins[networkoperatorplugin.PluginName].(*fakeProfileDiscoveryPlugin).mutateConfig = func(cfg *config.LaunchKitConfig) {
				assert.Nil(t, cfg.DiscoveredDOCAHostScope)
				assert.Empty(t, cfg.DiscoveredDOCAHost)
				cfg.DiscoveredDOCAHost = []config.DOCAHostObservation{{Node: "new-worker", Status: config.DOCAHostNotInstalled}}
			}
			require.NoError(t, launcher.discoverClusterConfig())
			got, err := config.LoadInput(output, launcher.logger)
			require.NoError(t, err)
			assert.Nil(t, got.Config.DiscoveredDOCAHostScope)
			selected := config.SelectedDOCAHost(got.Config)
			require.Len(t, selected, 1)
			assert.Equal(t, "new-worker", selected[0].Node)
			assert.Equal(t, config.DOCAHostNotInstalled, selected[0].Status)
			resolved, err := resolve.Resolve(resolve.Request{Input: got, ApplyHardwareDefaults: true})
			require.NoError(t, err)
			assert.True(t, resolved.Config.DOCADriver.Enable)
			saved, err := os.ReadFile(output)
			require.NoError(t, err)
			assert.NotContains(t, string(saved), "old-worker")
			if refresh {
				assert.Contains(t, string(saved), "discoveredDocaHostScope: null", "YAML patch must clear the old persisted scope")
				assert.Contains(t, string(saved), "# retain owner setting\ncustomKey: keep")
			}
		})
	}
}

const reserveDiscoveryConfig = `nvIpam:
  poolName: nv-ipam-pool
  reserveFirstIPs: 2
  reserveLastIPs: 1
  subnets:
    - subnet: 192.168.50.0/24
      gateway: 192.168.50.10
      exclusions:
        - startIP: 192.168.50.20
          endIP: 192.168.50.21
`

func TestDiscoverDoesNotPersistComputedReserveExclusions(t *testing.T) {
	explicit := []config.NvIpamExclusion{{StartIP: "192.168.50.20", EndIP: "192.168.50.21"}}
	resolved := []config.NvIpamExclusion{
		{StartIP: "192.168.50.0", EndIP: "192.168.50.1"},
		{StartIP: "192.168.50.255", EndIP: "192.168.50.255"},
		{StartIP: "192.168.50.20", EndIP: "192.168.50.21"},
	}
	groups := []config.ClusterConfig{{Identifier: "group-a", LinkType: "Ethernet"}}

	for _, tc := range []struct {
		name       string
		userConfig bool
		configDir  bool
	}{
		{name: "fresh discovery from reference config"},
		{name: "fresh discovery from --config-dir", configDir: true},
		{name: "user-config refresh", userConfig: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			t.Chdir(tmpDir)
			inputDir := tmpDir
			if tc.configDir {
				// Only the explicit --config-dir override supplies the
				// reference config; the working directory has none.
				inputDir = t.TempDir()
			}
			inputPath := filepath.Join(inputDir, "l8k-config.yaml")
			require.NoError(t, os.WriteFile(inputPath, []byte(reserveDiscoveryConfig), 0o600))
			outputPath := filepath.Join(tmpDir, "cluster-config.yaml")
			opts := options.Options{SaveClusterConfig: outputPath}
			if tc.userConfig {
				opts.UserConfig = inputPath
			}
			if tc.configDir {
				opts.ConfigDir = inputDir
			}

			launcher := newProfileDiscoveryLauncher(opts, groups)
			if tc.configDir {
				// RunContext resolves --config-dir before discovery runs.
				configAssets, err := assets.ResolveConfigDir(inputDir)
				require.NoError(t, err)
				launcher.configAssets = configAssets
			}
			require.NoError(t, launcher.discoverClusterConfig())

			saved, err := config.LoadInput(outputPath, launcher.logger)
			require.NoError(t, err)
			require.NotNil(t, saved.Config.NvIpam)
			require.Len(t, saved.Config.NvIpam.Subnets, 1)
			assert.Equal(t, explicit, saved.Config.NvIpam.Subnets[0].Exclusions,
				"computed reserve exclusions must not be written back as explicit input")
			assert.Equal(t, 2, saved.Config.NvIpam.ReserveFirstIPs)
			assert.Equal(t, 1, saved.Config.NvIpam.ReserveLastIPs)

			result, err := resolve.Resolve(resolve.Request{Input: saved})
			require.NoError(t, err)
			assert.Equal(t, resolved, result.Config.NvIpam.Subnets[0].Exclusions,
				"reloading the saved config must reserve each range exactly once")
		})
	}
}

func TestSetDiscoveryHandoff(t *testing.T) {
	profileDir, err := filepath.Abs(filepath.Join("..", "..", "profiles"))
	require.NoError(t, err)
	group := config.ClusterConfig{Identifier: "group-a", LinkType: "Ethernet", WorkerNodes: []string{"worker-a"},
		NodeSelector: map[string]string{"kubernetes.io/hostname": "worker-a"},
		Capabilities: &config.ClusterCapabilities{Nodes: &config.NodesCapabilities{Sriov: true, Rdma: true}},
		PFs:          []config.PFConfig{{PciAddress: "0000:18:00.0", DeviceID: "1023", Traffic: "east-west"}}}
	for _, seeded := range []bool{false, true} {
		t.Run(fmt.Sprintf("seeded=%t", seeded), func(t *testing.T) {
			dir := t.TempDir()
			t.Chdir(dir)
			require.NoError(t, os.Symlink(profileDir, filepath.Join(dir, "profiles")))
			source := strings.Replace(profileDiscoveryBaseConfig, "networkOperator:\n", "networkOperator:\n  imagePullSecrets: [old-registry]\n", 1) + "x-site: keep # preserve me\n"
			path := filepath.Join(dir, "l8k-config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(source), 0600))
			var opts options.Options
			flags := pflag.NewFlagSet("discover", pflag.ContinueOnError)
			require.NoError(t, configflags.Bind(flags, &opts, configflags.ScopeDiscover))
			require.NoError(t, flags.Parse([]string{"--set", "networkOperator.imagePullSecrets=[]", "--set", "profile.multirail=false", "--set", "sriov.numVfs=0", "--set", "maintenance.maxUnavailable=0", "--set", "sriov.resourceName=00123"}))
			require.NoError(t, configflags.Collect(flags, &opts))
			if seeded {
				opts.UserConfig = path
			}
			opts.SaveClusterConfig = filepath.Join(dir, "saved.yaml")
			opts.SaveDeploymentFiles = filepath.Join(dir, "bundle")
			opts.DiscoverClusterConfig = true
			launcher := newProfileDiscoveryLauncher(opts, []config.ClusterConfig{group})
			launcher.plugins[networkoperatorplugin.PluginName].(*fakeProfileDiscoveryPlugin).mutateConfig = func(cfg *config.LaunchKitConfig) {
				require.Equal(t, []string{}, cfg.NetworkOperator.ImagePullSecrets)
				require.Zero(t, cfg.Sriov.NumVfs)
			}
			require.NoError(t, launcher.executeWorkflow())
			bundled, err := config.LoadEffectiveConfig(config.EffectiveConfigPath(opts.SaveDeploymentFiles))
			require.NoError(t, err)
			require.Equal(t, "00123", bundled.Sriov.ResourceName)
			require.Equal(t, []string{}, bundled.NetworkOperator.ImagePullSecrets)
			require.False(t, bundled.Profile.Multirail)
			saved, err := config.LoadInput(opts.SaveClusterConfig, launcher.logger)
			require.NoError(t, err)
			for _, path := range []string{"sriov.resourceName", "sriov.numVfs", "profile.multirail", "maintenance.maxUnavailable", "networkOperator.imagePullSecrets"} {
				require.True(t, saved.Present.Has(path), path)
			}
			require.Equal(t, []string{}, saved.Config.NetworkOperator.ImagePullSecrets)
			require.False(t, saved.Config.Profile.Multirail)
			require.Zero(t, saved.Config.Sriov.NumVfs)
			require.Equal(t, "00123", saved.Config.Sriov.ResourceName)
			require.Equal(t, "0", saved.Config.Maintenance.MaxUnavailable.String())
			if seeded {
				require.Contains(t, string(saved.SourceYAML), "x-site: keep # preserve me")
			}
			original, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, source, string(original))
		})
	}
}

func TestExplicitSingleRailSpectrumXFailsBeforeDiscovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seed.yaml")
	require.NoError(t, os.WriteFile(path, []byte("profile: {spectrumX: {enable: true}}\n"), 0600))
	var opts options.Options
	flags := pflag.NewFlagSet("discover", pflag.ContinueOnError)
	require.NoError(t, configflags.Bind(flags, &opts, configflags.ScopeDiscover))
	require.NoError(t, flags.Parse([]string{"--set", "profile.multirail=false"}))
	require.NoError(t, configflags.Collect(flags, &opts))
	opts.UserConfig = path
	launcher := newProfileDiscoveryLauncher(opts, nil)
	launcher.plugins[networkoperatorplugin.PluginName].(*fakeProfileDiscoveryPlugin).mutateConfig = func(*config.LaunchKitConfig) { t.Fatal("conflicting settings reached discovery") }
	require.ErrorContains(t, launcher.discoverClusterConfig(), "requires multirail=true")
}
