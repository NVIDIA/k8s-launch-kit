// Copyright 2025 NVIDIA CORPORATION & AFFILIATES
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nvidia/k8s-launch-kit/pkg/assets"
	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/nvidia/k8s-launch-kit/pkg/configflags"
	apperrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/releases"
	"github.com/nvidia/k8s-launch-kit/pkg/resolve"
	"github.com/nvidia/k8s-launch-kit/pkg/ui"
)

// DefaultShareDir is the default installation directory for l8k assets.
const DefaultShareDir = "/usr/local/share/l8k"

// ResolveShareDir returns the share directory, checking binary-relative path for custom prefix.
func ResolveShareDir() string {
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "..", "share", "l8k")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return DefaultShareDir
}

// DefaultConfigPath resolves the l8k-config.yaml path using a lookup chain:
// 1. ./l8k-config.yaml (CWD — container/repo root)
// 2. <share-dir>/l8k-config.yaml (installed)
// Returns empty string if neither found.
func DefaultConfigPath() string {
	candidates := []string{
		"l8k-config.yaml",
		filepath.Join(ResolveShareDir(), "l8k-config.yaml"),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func defaultConfigSource(configPath, configRoot string) string {
	if configPath != "" {
		return configPath
	}
	if configRoot != "" {
		return fmt.Sprintf("embedded (--config-dir %q has no %s)", configRoot, assets.DefaultConfigName)
	}
	return "embedded"
}

// discoverClusterConfig handles cluster configuration discovery
func (l *Launcher) discoverClusterConfig() error {
	l.ui.Info("Discovering cluster capabilities")
	l.logger.Info("Discovering cluster configuration")

	// Resolve config path
	var configPath string
	if l.options.UserConfig != "" {
		configPath = l.options.UserConfig
		l.ui.Info("Using base configuration: %s", configPath)
	} else if l.options.ConfigDir != "" {
		configPath = l.configAssets.DefaultConfigPath
	} else {
		configPath = DefaultConfigPath()
	}

	rawInput, err := config.LoadInput(configPath, l.logger)
	if err != nil {
		source := defaultConfigSource(configPath, l.options.ConfigDir)
		return apperrors.NewValidationError(
			err.Error(), nil,
			fmt.Sprintf("Check that %s is valid YAML", source))
	}
	srcConfigYAML := rawInput.SourceYAML
	if configPath == "" {
		srcConfigYAML = config.DefaultConfigYAML()
	}

	if l.options.UserConfig == "" {
		source := defaultConfigSource(configPath, l.options.ConfigDir)
		l.ui.Info("Using default configuration: %s", source)
	}

	// Resolve bootstrap settings through the same raw-input pipeline used by
	// generation. The saved host-package snapshot and scope are replaced by discovery;
	// exclude it from bootstrap validation so stale malformed observations do
	// not prevent a refresh. Keep rawInput and its source YAML unchanged.
	bootstrapInput, err := config.CloneInput(rawInput)
	if err != nil {
		return fmt.Errorf("copy discovery bootstrap input: %w", err)
	}
	if l.options.UserConfig == "" && (l.options.NVAIERelease != "" || bootstrapInput.Config.NVAIERelease != "") {
		bootstrapInput.Present.DeletePrefix("networkOperator.selectedRelease")
	}
	if l.options.UserConfig == "" {
		// The reference profile is an example, including during bootstrap.
		bootstrapInput.Config.Profile = nil
		bootstrapInput.Present.DeletePrefix("profile")
	}
	bootstrapInput.Config.DiscoveredDOCAHost = nil
	bootstrapInput.Config.DiscoveredDOCAHostScope = nil
	bootstrap, err := resolve.Resolve(resolve.Request{Input: bootstrapInput, Options: l.options})
	if err != nil {
		return apperrors.NewValidationError(err.Error(), err, "Run 'l8k --help' for supported values")
	}
	discoveryConfig := bootstrap.Config
	// Keep the user-selected worker boundary before replacing the inventory.
	if l.options.UserConfig != "" {
		seen := map[string]bool{}
		for _, group := range rawInput.Config.ClusterConfig {
			for _, name := range group.WorkerNodes {
				if name != "" && !seen[name] {
					seen[name] = true
					for _, p := range l.plugins {
						if networkPlugin, ok := p.(*networkoperatorplugin.NetworkOperatorPlugin); ok {
							networkPlugin.DiscoveryWorkers = append(networkPlugin.DiscoveryWorkers, name)
						}
					}
				}
			}
		}
	}

	discoveryConfig.ClusterConfig = nil
	// The bundled reference config contains an example profile. A fresh
	// discovery must resolve the profile from the discovered hardware instead
	// of treating that example as user intent. An explicit --user-config is
	// restored unchanged after discovery instead.
	if l.options.UserConfig == "" {
		discoveryConfig.Profile = nil
	}

	ctx := ui.WithOutput(l.context, l.ui)
	for _, plugin := range l.plugins {
		err := plugin.DiscoverClusterConfig(ctx, l.kubeClient, discoveryConfig)
		if err != nil {
			return fmt.Errorf("failed to discover cluster config: %w", err)
		}
	}

	finalInput, err := config.CloneInput(rawInput)
	if err != nil {
		return fmt.Errorf("copy discovery input: %w", err)
	}
	if discoveryConfig.NVAIERelease != "" {
		finalInput.Config.NVAIERelease = discoveryConfig.NVAIERelease
		if err := resolve.ExpandNetworkOperatorRelease(discoveryConfig.NetworkOperator.SelectedRelease, finalInput.Config); err != nil {
			return fmt.Errorf("retain NVAIE discovery cohort: %w", err)
		}
		finalInput.Present.Add("networkOperator.selectedRelease")
	}
	finalInput.Config.ClusterConfig = discoveryConfig.ClusterConfig
	finalInput.Config.DiscoveredSecondaryNetwork = discoveryConfig.DiscoveredSecondaryNetwork
	finalInput.Config.DiscoveredDOCAHost = discoveryConfig.DiscoveredDOCAHost
	finalInput.Config.DiscoveredDOCAHostScope = nil
	finalInput.Config.OCPOperatorInstall = discoveryConfig.OCPOperatorInstall
	if l.options.UserConfig != "" {
		preserveSpectrumXRailAssignments(rawInput.Config.ClusterConfig, finalInput.Config.ClusterConfig, l.ui)
	}
	config.PopulateSpectrumXPlatforms(finalInput.Config.ClusterConfig)
	var finalConfig *config.LaunchKitConfig
	if l.options.UserConfig == "" {
		// A reference config contributes defaults but its sample profile is not
		// user intent. Preserve its other explicit settings and discovered
		// validation state while letting hardware choose the profile.
		finalInput.Config.Profile = nil
		finalInput.Present.DeletePrefix("profile")
		finalInput.Config.Validation = discoveryConfig.Validation
		finalConfig, err = l.resolveProfileInput(finalInput)
		if err != nil {
			return err
		}
	} else {
		// User-config discovery has a deliberately narrow write-back contract:
		// replace hardware/networking observations and apply only explicit CLI values.
		finalConfig = finalInput.Config
		if err := networkoperatorplugin.ApplyExplicitCLIConfigOverrides(l.options, finalConfig); err != nil {
			return apperrors.NewValidationError(err.Error(), err, "Run 'l8k --help' for supported values")
		}
		if err := config.ApplyFlavorDefaultsWithPresence(finalConfig, finalInput.Present); err != nil {
			return apperrors.NewValidationError(err.Error(), err, "Use --flavor k8s or --flavor ocp")
		}
		if err := resolve.ValidateResolvedConfig(finalConfig); err != nil {
			return apperrors.NewValidationError(err.Error(), nil,
				"Adjust the conflicting flags or fields in cluster-config.yaml.")
		}
		l.recordResolvedProfile(finalConfig)
	}

	if finalConfig.Flavor == config.FlavorOCP {
		operatorConfig := finalConfig
		if l.options.UserConfig != "" {
			// Inspect generation's profile defaults without writing them into the user's seed.
			resolved, err := resolve.Resolve(resolve.Request{Input: finalInput, Options: l.options, ApplyHardwareDefaults: true})
			if err != nil {
				return err
			}
			operatorConfig = resolved.Config
		}
		if err := l.discoverOCPOperators(ctx, operatorConfig); err != nil {
			return err
		}
		finalConfig.DiscoveredOCPOperators = operatorConfig.DiscoveredOCPOperators
		finalConfig.OCPOperatorInstall = operatorConfig.OCPOperatorInstall
		if !finalInput.Present.Has("sriov.disableDrain") {
			l.discoverSingleReplicaDrain(ctx, finalConfig)
		}
	} else {
		finalConfig.DiscoveredOCPOperators = nil
	}

	config.PopulateSpectrumXInterfaceNames(finalConfig)

	// Compute effective save path:
	// 1. --save-cluster-config if explicitly provided
	// 2. --user-config path (rewrite in place) if provided
	// 3. Default path as fallback
	savePath := l.options.SaveClusterConfig
	if savePath == "" {
		if l.options.UserConfig != "" {
			savePath = l.options.UserConfig
		} else {
			savePath = "cluster-config.yaml"
		}
	}
	l.options.SaveClusterConfig = savePath

	// Marshal and save merged config to disk, preserving the documentation
	// comments from the source config for the user's reference.
	banner := "Generated by `l8k discover`. Hardware-derived profile defaults and explicit CLI overrides\n" +
		"are persisted below; edit values as needed, then run `l8k generate`."
	if l.options.UserConfig != "" {
		banner = "Generated by `l8k discover`. Only clusterConfig, discoveredSecondaryNetwork, discoveredDocaHost,\n" +
			"discoveredDocaHostScope, OpenShift operator observations and install metadata, single control-plane\n" +
			"SR-IOV drain setting, and explicit CLI overrides were updated."
	}
	var data []byte
	if l.options.UserConfig != "" {
		paths := []string{"clusterConfig", "discoveredSecondaryNetwork", "discoveredDocaHost"}
		if finalConfig.Flavor == config.FlavorOCP || len(rawInput.Config.DiscoveredOCPOperators) > 0 {
			paths = append(paths, "discoveredOCPOperators")
		}
		if rawInput.Config.DiscoveredDOCAHostScope != nil {
			paths = append(paths, "discoveredDocaHostScope")
		}
		if finalConfig.OCPOperatorInstall != nil {
			paths = append(paths, "ocpOperatorInstall")
		}
		if finalConfig.Sriov != nil && finalConfig.Sriov.DisableDrain && !finalInput.Present.Has("sriov.disableDrain") {
			paths = append(paths, "sriov.disableDrain")
		}
		if finalConfig.NVAIERelease != "" {
			paths = append(paths, "nvaieRelease")
			paths = append(paths, configflags.ConfigPathsForFlag("network-operator-release")...)
		}
		inputs := configflags.Infer(l.options)
		for _, override := range inputs.Overrides {
			paths = append(paths, override.Path)
		}
		for _, request := range inputs.Requests {
			paths = append(paths, configflags.ConfigPathsForFlag(request.Flag)...)
		}
		data, err = config.PatchConfigYAML(srcConfigYAML, finalConfig, paths, banner)
	} else {
		data, err = config.MarshalConfigWithComments(
			withSourceNvIpamSubnets(finalConfig, rawInput.Config), srcConfigYAML, banner)
	}
	if err != nil {
		return fmt.Errorf("failed to marshal discovered config: %w", err)
	}
	choicePresence := docaHostChoicePresence(finalInput.Present, l.options)
	if l.options.UserConfig == "" && !choicePresence.Has("docaDriver.enable") {
		if resolve.ValidateDOCAHostDriverChoice(finalConfig, nil) != nil {
			data, err = omitDOCAHostDriverChoice(data)
			if err != nil {
				return fmt.Errorf("preserve unresolved host driver choice: %w", err)
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(savePath), 0755); err != nil {
		return fmt.Errorf("failed to create output directory %s: %w", filepath.Dir(savePath), err)
	}
	if err := os.WriteFile(savePath, data, 0644); err != nil {
		l.ui.Error("Failed to save configuration: %v", err)
		return fmt.Errorf("failed to write discovered config to %s: %w", savePath, err)
	}

	l.ui.Success("Configuration saved: %s", savePath)
	l.logger.Info("Discovered cluster config saved", "path", savePath)

	if finalConfig.NVAIERelease != "" {
		assessment := l.assessNVAIE(ctx, finalConfig)
		l.result.NVAIE = assessment
		if !assessment.Passed() {
			l.ui.Warning("NVAIE %s matrix/component checks failed or remain unknown; see the assessment", finalConfig.NVAIERelease)
		}
	}

	warnSpectrumXPlatforms(finalConfig.ClusterConfig, l.ui)
	warnThirdPartyRDMAModules(finalConfig, "discover", l.ui)
	warnStorageModules(finalConfig, "discover", l.ui)
	if err := resolve.ValidateDOCAHostDriverChoice(finalConfig, choicePresence); err != nil {
		l.ui.Warning("%s", err)
	}
	for _, issue := range releases.DOCAHostIssues(finalConfig) {
		l.ui.Warning("%s", issue)
	}

	return nil
}

func (l *Launcher) discoverOCPOperators(ctx context.Context, cfg *config.LaunchKitConfig) error {
	observations, err := networkoperatorplugin.DiscoverOCPOperators(ctx, l.kubeClient, cfg)
	if err != nil {
		return err
	}
	cfg.DiscoveredOCPOperators = observations
	issues := networkoperatorplugin.MissingOCPOperatorPrerequisites(cfg)
	for _, issue := range issues {
		l.ui.Warning("%s", issue)
	}
	if len(issues) == 0 {
		l.ui.Info("All required OpenShift operators are ready")
	}
	if cfg.OCPOperatorInstall != nil && cfg.OCPOperatorInstall.Manage {
		return networkoperatorplugin.DiscoverOCPOperatorInstall(ctx, l.kubeClient, cfg, l.ui)
	}
	// A later offline generate --manage-operators must reuse existing installations.
	// An install-planning issue matters only if the user requests those manifests.
	if err := networkoperatorplugin.DiscoverOCPOperatorInstallIdentities(ctx, l.kubeClient, cfg); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cfg.OCPOperatorInstall == nil {
			cfg.OCPOperatorInstall = &config.OCPOperatorInstallConfig{}
		}
		cfg.OCPOperatorInstall.DiscoveryError = err.Error()
		l.ui.Warning("Could not prepare OpenShift operator installation manifests: %v", err)
	}
	return nil
}

func (l *Launcher) discoverSingleReplicaDrain(ctx context.Context, cfg *config.LaunchKitConfig) {
	single, err := networkoperatorplugin.IsSingleReplicaControlPlane(ctx, l.kubeClient)
	if err != nil {
		l.ui.Warning("Could not read OpenShift control-plane topology; leaving SR-IOV drains enabled. Set sriov.disableDrain: true on a single control-plane cluster: %v", err)
		return
	}
	if !single {
		return
	}
	if cfg.Sriov == nil {
		cfg.Sriov = &config.SriovConfig{}
	}
	cfg.Sriov.DisableDrain = true
	l.ui.Info("Single control-plane OpenShift cluster: disabling SR-IOV node drains (sriov.disableDrain)")
}

// withSourceNvIpamSubnets returns a shallow copy of cfg for write-back whose
// manual nvIpam subnets come from the source config. Resolution prepends the
// reserveFirstIPs/reserveLastIPs ranges to every manual subnet's exclusions;
// persisting those computed ranges would make the next load reserve them a
// second time and keep them excluded after the reserve counts change.
func withSourceNvIpamSubnets(cfg, source *config.LaunchKitConfig) *config.LaunchKitConfig {
	if cfg == nil || cfg.NvIpam == nil || len(cfg.NvIpam.Subnets) == 0 ||
		source == nil || source.NvIpam == nil || len(source.NvIpam.Subnets) == 0 {
		return cfg
	}
	writeBack := *cfg
	nvIpam := *cfg.NvIpam
	nvIpam.Subnets = source.NvIpam.Subnets
	writeBack.NvIpam = &nvIpam
	return &writeBack
}
