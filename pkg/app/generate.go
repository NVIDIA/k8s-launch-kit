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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nvidia/k8s-launch-kit/pkg/bundle"
	"github.com/nvidia/k8s-launch-kit/pkg/config"
	apperrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/releases"
	"github.com/nvidia/k8s-launch-kit/pkg/presets"
	"github.com/nvidia/k8s-launch-kit/pkg/profiles"
	"github.com/nvidia/k8s-launch-kit/pkg/resolve"
)

// executeGeneration handles the profile selection and manifest generation phase.
// Returns nil if no profile is configured and generation is skipped.
func (l *Launcher) executeGeneration(configPath string) error {
	l.generatedBundles = make(map[generatedProfileKey]*bundle.Bundle)
	l.foundProfiles = nil
	input, err := config.LoadInput(configPath, l.logger)
	if err != nil {
		if errors.Is(err, config.ErrInvalidInput) {
			return apperrors.NewValidationError(err.Error(), nil, "Check the field names and YAML values in the configuration file")
		}
		return fmt.Errorf("failed to load full config: %w", err)
	}
	fullConfig := input.Config
	resolvedInput, err := config.CloneInput(input)
	if err != nil {
		return fmt.Errorf("copy generation input: %w", err)
	}
	// Host observations retain their discovery membership independently of
	// topology overrides. Persist this scope with the effective bundle so
	// standalone validation uses the same host evidence as generation.
	if len(input.Config.DiscoveredDOCAHost) > 0 {
		scope := config.DOCAHostScopeForConfig(input.Config)
		resolvedInput.Config.DiscoveredDOCAHostScope = &scope
	}

	// Reject duplicate clusterConfig identifiers before any rendering. Each
	// identifier keys the per-source output filenames, so two groups sharing
	// one silently overwrite each other on write and only the last group's
	// NICs get configured. Validate here, in the actual generation path, so
	// the check runs for `l8k generate` and not only for direct callers of
	// ValidateClusterConfig. See issue #234.
	if err := config.ValidateClusterConfigIdentifiers(fullConfig.ClusterConfig); err != nil {
		return apperrors.NewValidationError(
			err.Error(), nil,
			"Give each clusterConfig[].identifier a unique value in cluster-config.yaml",
		)
	}

	// Validate `--groups` / `--gpu-type` against the loaded config before
	// the profile-configured check. Without this, a filter that matches
	// no source group silently succeeds when no profile flags were
	// supplied (the in-plugin filter validation is skipped along with
	// the entire generation phase) — a typo produces no error.
	for _, plugin := range l.plugins {
		if validator, ok := plugin.(interface {
			ValidateGroupFilter(*config.LaunchKitConfig) error
		}); ok {
			if err := validator.ValidateGroupFilter(fullConfig); err != nil {
				// Pass nil as the cause — the error message already
				// includes everything the user needs (mismatched
				// values + available alternatives). Including err as
				// the cause would duplicate the text in
				// StructuredError.Error()'s "msg: cause" formatting.
				return apperrors.NewValidationError(
					err.Error(), nil,
					"Pass identifiers from cluster-config.yaml's clusterConfig[].identifier, or use --gpu-type with a value matching a group's gpuType",
				)
			}
		}
	}

	profilesConfiguredInCmd := true
	for _, plugin := range l.plugins {
		if !plugin.ProfileConfiguredInCmd(l.options) {
			profilesConfiguredInCmd = false
			break
		}
	}

	// --for supplies the hardware inventory used by profile defaulting as well
	// as rendering. Substitute it before resolveProfileSettings so defaults can
	// use the preset's machine/gpu types and east-west NICs. Keep the source
	// inventory separately: host evidence has its own preserved scope, and the
	// file-backed user configuration remains unchanged.
	if l.options.ForPreset != "" {
		preset, err := l.presetCatalog.LoadPresetByDir(l.options.ForPreset)
		if err != nil {
			return apperrors.NewValidationError(
				fmt.Sprintf("invalid --for value %q", l.options.ForPreset),
				err,
				"Run 'l8k preset list' to see available presets",
			)
		}
		selectorMap := parseNodeSelector(l.options.NodeSelector)
		cc, synthErr := presets.SynthesizeClusterConfig(l.options.ForPreset, preset, selectorMap)
		if synthErr != nil {
			return apperrors.NewValidationError(
				fmt.Sprintf("preset %q cannot be used with --for", l.options.ForPreset),
				synthErr,
				"Add a 'capabilities.nodes.{sriov,rdma,ib}' block to the preset's topology.yaml",
			)
		}
		resolvedInput.Config.ClusterConfig = []config.ClusterConfig{cc}
		l.ui.Info("Using preset %q (clusterConfig replaced from preset)", l.options.ForPreset)
	}

	// Resolve the same defaults/config/CLI precedence that discovery uses
	// before either flow persists or consumes the final profile.
	choicePresence := docaHostChoicePresence(resolvedInput.Present, l.options)
	if err := resolve.ValidateDOCAHostDriverChoice(resolvedInput.Config, choicePresence); err != nil {
		return apperrors.NewValidationError(err.Error(), nil, "Review each worker's discoveredDocaHost and select host or container driver ownership explicitly")
	}
	fullConfig, err = l.resolveProfileInput(resolvedInput)
	if err != nil {
		return err
	}
	if fullConfig.Flavor == config.FlavorOCP && fullConfig.OCPOperatorInstall != nil && fullConfig.OCPOperatorInstall.Manage {
		if issue := fullConfig.OCPOperatorInstall.DiscoveryError; issue != "" {
			return apperrors.NewValidationError("could not prepare OpenShift operator installation manifests: "+issue, nil,
				"Resolve the OLM issue and rerun discover --manage-operators before generating installation manifests.")
		}
	} else {
		if issues := networkoperatorplugin.MissingOCPOperatorPrerequisites(fullConfig); len(issues) > 0 {
			return apperrors.NewValidationError(
				"discovery reported unmet OpenShift operator prerequisites: "+strings.Join(issues, "; "), nil,
				"Run generate with --manage-operators to include OLM installation manifests, or install the prerequisites and rerun discover.")
		}
	}
	for _, issue := range releases.DOCAHostIssues(fullConfig) {
		l.ui.Warning("%s", issue)
	}
	resolveSpectrumXTopologyFile(configPath, fullConfig)

	// Now that fullConfig.NetworkOperator is fully resolved (catalog
	// values + CLI overrides + l8k-config.yaml), expose it to the plugin
	// so DeployProfile can drive Phase 0 helm install from the same
	// metadata that drove `00-values.yaml` rendering.
	if nop, ok := l.plugins[networkoperatorplugin.PluginName]; ok {
		if p, ok := nop.(*networkoperatorplugin.NetworkOperatorPlugin); ok {
			p.NetworkOperator = fullConfig.NetworkOperator
			p.LaunchKitConfig = fullConfig
			p.OverwriteExisting = l.options.OverwriteExisting
			p.DryRun = l.options.DryRun
			if fullConfig.DOCADriver != nil {
				p.DOCAVersion = fullConfig.DOCADriver.Version
			}
		}
	}

	// Sufficiency: if defaults + CLI couldn't produce a Fabric, we
	// have nothing to render. This is the legacy "no profile
	// configured" path under the new defaults-aware flow — Fabric
	// is the one field that defaults can fail to fill (depends on
	// Unit 5's per-port linkType probe being unanimous; if any port
	// is unverified, defaults skip). Deployment + Multirail always
	// default.
	if fullConfig.Profile == nil || fullConfig.Profile.Fabric == "" {
		if !profilesConfiguredInCmd && len(fullConfig.ClusterConfig) == 0 {
			l.ui.Info("Profiles not configured, skipping deployment file generation")
			l.logger.Info("Profiles are not configured for every plugin, skipping deployment files generation")
			return nil
		}
		return apperrors.NewValidationError(
			"no fabric resolved: hardware defaulting couldn't pick a fabric (groups disagree on linkType, or fabric probe couldn't verify)",
			nil,
			"Pass --fabric <ethernet|infiniband> explicitly, or run `l8k discover` again so per-port linkType probes can produce a confirmed verdict.",
		)
	}

	aggregatedCapabilities := config.AggregateCapabilities(fullConfig.ClusterConfig)

	foundProfiles := []profiles.Profile{}
	for pluginName, plugin := range l.plugins {
		selectedRelease := ""
		if fullConfig.NetworkOperator != nil {
			selectedRelease = fullConfig.NetworkOperator.SelectedRelease
		}
		profile, err := profiles.FindApplicableProfile(fullConfig.Profile, aggregatedCapabilities, pluginName, selectedRelease, fullConfig.Flavor)
		if err != nil {
			l.ui.Error("Failed to find profile: %v", err)
			l.logger.Error(err, "Failed to find applicable profile for the plugin", "plugin", plugin.GetName(), "cluster capabilities", aggregatedCapabilities, "profile requirements", fullConfig.Profile)
			return err
		}
		foundProfiles = append(foundProfiles, *profile)
	}

	l.result.Phase = "generate"
	l.ui.Section("Deployment File Generation")
	for _, profile := range foundProfiles {
		l.ui.Info("Generating files for profile: %s", profile.Name)
		l.logger.Info("Generating deployment files for profile", "profile", profile.Name)

		if err := l.generateDeploymentFiles(&profile, fullConfig); err != nil {
			var structured *apperrors.StructuredError
			if errors.As(err, &structured) {
				return structured
			}
			l.ui.Error("File generation failed: %v", err)
			return apperrors.NewGeneralError("deployment files generation failed", err)
		}
	}
	if l.options.SaveDeploymentFiles != "" {
		path, err := config.WriteEffectiveConfig(l.options.SaveDeploymentFiles, fullConfig)
		if err != nil {
			return fmt.Errorf("failed to save effective configuration: %w", err)
		}
		l.logger.Info("Saved effective deployment configuration", "path", path)
		l.result.GeneratedFiles = append(l.result.GeneratedFiles, path)
	}

	// Store found profiles for deploy phase
	l.foundProfiles = foundProfiles

	warnIPoIBHostPrerequisites(fullConfig, l.ui)
	warnNvIpamBlockSize(fullConfig, l.ui)
	warnThirdPartyRDMAModules(fullConfig, "generate", l.ui)
	warnStorageModules(fullConfig, "generate", l.ui)

	return nil
}

func resolveSpectrumXTopologyFile(configPath string, fullConfig *config.LaunchKitConfig) {
	if fullConfig == nil || fullConfig.Profile == nil || fullConfig.Profile.SpectrumX == nil {
		return
	}
	spcx := fullConfig.Profile.SpectrumX
	if spcx.TopologyFile == "" {
		return
	}
	if spcx.ResolvedTopologyFile != "" {
		return
	}
	if filepath.IsAbs(spcx.TopologyFile) {
		spcx.ResolvedTopologyFile = spcx.TopologyFile
		return
	}
	if configPath == "" {
		spcx.ResolvedTopologyFile = spcx.TopologyFile
		return
	}
	spcx.ResolvedTopologyFile = filepath.Join(filepath.Dir(configPath), spcx.TopologyFile)
}

// generateDeploymentFiles handles deployment file generation for a single profile.
func (l *Launcher) generateDeploymentFiles(profile *profiles.Profile, clusterConfig *config.LaunchKitConfig) error {
	l.logger.Info("Generating deployment files", "profile", profile.Name)
	l.logger.Info("Generating deployment files", "config", clusterConfig)

	plugin, ok := l.plugins[profile.Plugin]
	if !ok {
		return fmt.Errorf("plugin %s not found", profile.Plugin)
	}

	renderedFiles, err := plugin.GenerateProfileDeploymentFiles(profile, clusterConfig)
	if err != nil {
		return fmt.Errorf("failed to process profile templates: %w", err)
	}
	files := make([]bundle.File, 0, len(renderedFiles))
	for name, content := range renderedFiles {
		files = append(files, bundle.File{Name: name, Content: content})
	}
	artifacts, err := bundle.FromFiles(files)
	if err != nil {
		return apperrors.NewValidationError("invalid generated artifacts", err, "Correct the named template and regenerate")
	}

	if err := networkoperatorplugin.CheckConfiguredIPPoolCIDRs(artifacts, clusterConfig); err != nil {
		return apperrors.NewValidationError(fmt.Sprintf("IPPool address collision check failed: %v", err), nil, "Choose non-overlapping NV-IPAM subnets")
	}
	if l.options.SaveDeploymentFiles != "" {
		if err := l.saveDeploymentBundle(artifacts, filepath.Join(l.options.SaveDeploymentFiles, profile.Plugin)); err != nil {
			return fmt.Errorf("failed to save deployment files: %w", err)
		}
	}
	if l.generatedBundles == nil {
		l.generatedBundles = make(map[generatedProfileKey]*bundle.Bundle)
	}
	l.generatedBundles[generatedProfileKey{Plugin: profile.Plugin, Name: profile.Name}] = artifacts

	return nil
}

// saveDeploymentFiles saves the rendered deployment files to disk.
func (l *Launcher) saveDeploymentBundle(artifacts *bundle.Bundle, outputDir string) error {
	l.logger.Info("Saving deployment files", "directory", outputDir)
	files := artifacts.Files()

	// Clean the output directory before saving files
	if err := os.RemoveAll(outputDir); err != nil {
		return fmt.Errorf("failed to clean output directory %s: %w", outputDir, err)
	}
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory %s: %w", outputDir, err)
	}

	for _, file := range files {
		outputPath := filepath.Join(outputDir, file.Name)

		if err := os.WriteFile(outputPath, []byte(file.Content), 0644); err != nil {
			l.ui.Error("Failed to write file %s: %v", outputPath, err)
			return fmt.Errorf("failed to write file %s: %w", outputPath, err)
		}

		l.logger.Info("Saved deployment file", "file", outputPath)
		l.result.GeneratedFiles = append(l.result.GeneratedFiles, outputPath)
	}

	l.ui.Success("Saved %d file(s) to: %s", len(files), outputDir)
	l.logger.Info("All deployment files saved successfully",
		"directory", outputDir,
		"fileCount", len(files))

	return nil
}
