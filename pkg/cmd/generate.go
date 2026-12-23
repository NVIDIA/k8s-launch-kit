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

package cmd

import (
	"github.com/spf13/cobra"

	"github.com/nvidia/k8s-launch-kit/pkg/configflags"
	apperrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	"github.com/nvidia/k8s-launch-kit/pkg/options"
	"github.com/nvidia/k8s-launch-kit/pkg/target"
	dpftarget "github.com/nvidia/k8s-launch-kit/pkg/target/dpf"
	hosttarget "github.com/nvidia/k8s-launch-kit/pkg/target/host"
)

// generateNodeSelector is the per-subcommand node selector value. It must be
// distinct from the root command's `nodeSelector` package variable: both
// commands bind a `--node-selector` flag, and StringVar sets the default at
// init time — so a single shared var would make the root command's default
// (`feature.node.kubernetes.io/pci-15b3.present=true`) leak into the generate
// flow and break the `--for` requires `--node-selector` validation.
var (
	generateUseCase       string
	generateNodeSelector  string
	generateConfigOptions options.Options
)

var generateCmd = &cobra.Command{
	Use:   "generate",
	Short: "Generate deployment manifests for a network profile",
	Long: `Select a deployment profile and generate Kubernetes YAML manifests
from a cluster configuration file.

Supports SR-IOV, host-device, RDMA-shared, IPoIB, MacVLAN, and Spectrum-X profiles.
With --target dpf, generates HBN-BGP artifacts from discovered inventory and retained settings.
DPF requires --inventory and --save-deployment-files. --user-config optionally supplies supported policy overrides. Generate and
review the bundle, then use 'l8k deploy --target dpf' as a separate command.
DPF does not support --deploy or --dry-run during generation.
File-backed configs remain unchanged; the resolved config is saved with the deployment bundle.
For the Host target, optionally deploy the generated manifests with --deploy.`,
	Example: `  # Independent DPF HBN-BGP bundle
  l8k generate --target dpf --use-case hbn-bgp \
    --inventory dpf-discovered.yaml --save-deployment-files ./hbn-bgp

  # SR-IOV Ethernet (most common for GPU clusters)
  l8k generate --user-config cluster-config.yaml \
    --fabric ethernet --deployment-type sriov \
    --save-deployment-files ./output

  # Spectrum-X with hardware plane load balancing
  l8k generate --user-config cluster-config.yaml \
    --network-operator-release 26.7 \
    --spectrum-x RA2.3 --multiplane-mode hwplb --number-of-planes 4 \
    --spectrum-x-config ./spectrum-x-profile-configmap.yaml \
    --save-deployment-files ./output

  # Generate and deploy in one step
  l8k generate --user-config cluster-config.yaml \
    --fabric ethernet --deployment-type sriov \
    --save-deployment-files ./output \
    --deploy --kubeconfig ~/.kube/config

  # Dry-run: preview what would be deployed
  l8k generate --user-config cluster-config.yaml \
    --fabric ethernet --deployment-type sriov \
    --save-deployment-files ./output \
    --deploy --dry-run

  # Agent mode (JSON output)
  l8k generate --user-config cluster-config.yaml \
    --fabric ethernet --deployment-type sriov \
    --save-deployment-files ./output \
    --output json 2>/dev/null

  # Generate from a known server preset using the embedded default config
  l8k generate \
    --for ThinkSystem-SR680a-V3-H200 \
    --node-selector "feature.node.kubernetes.io/pci-15b3.present=true" \
    --fabric ethernet --deployment-type sriov \
    --save-deployment-files ./output`,
	Run: func(cmd *cobra.Command, args []string) {
		if targetName == string(target.DPF) {
			if len(args) > 0 {
				exitWithError(apperrors.NewValidationError("generate takes no positional arguments", nil, "Use --inventory inventory.yaml (and optionally --user-config overrides.yaml)"), outputFormat)
			}
			var useCase *string
			if cmd.Flags().Changed("use-case") {
				useCase = &generateUseCase
			}
			runTargetCommand(cmd, target.Generate, dpftarget.NewGenerateAdapter(dpftarget.GenerateRequest{Inventory: dpfInventoryPath, UserConfig: userConfig, UseCase: useCase, OutputPath: saveDeploymentFiles, Deploy: deploy}))
			return
		}
		opts := collectConfigFlags(cmd, generateConfigOptions, args)
		opts.LaunchKitVersion = Version
		opts.ConfigDir = configDir
		opts.UserConfig = userConfig
		opts.Groups = groups
		opts.GpuType = gpuType
		opts.NodeSelector = generateNodeSelector
		opts.ForPreset = forPreset
		opts.SaveDeploymentFiles = saveDeploymentFiles
		opts.Deploy = deploy
		opts.OverwriteExisting = overwriteExistingFlag
		opts.Kubeconfig = kubeconfig
		opts.EnabledPlugins = parseEnabledPlugins(enabledPlugins)
		opts.OutputFormat = outputFormat
		opts.Yes = yesFlag
		opts.Quiet = quietFlag
		opts.DryRun = dryRunFlag

		runTargetCommand(cmd, target.Generate, hosttarget.NewGenerateAdapter(
			hosttarget.LauncherRequest{Options: opts},
			hosttarget.NewLauncherRunner(),
		))
	},
}

func init() {
	rootCmd.AddCommand(generateCmd)
	addTargetFlag(generateCmd)
	generateCmd.Flags().StringVar(&generateUseCase, "use-case", "", "DPF use case: hbn-bgp (overrides the useCase setting)")
	setFlagGroup(generateCmd, "use-case", GroupProfile)

	// Config
	generateCmd.Flags().StringVar(&userConfig, "user-config", "", "Host: cluster config file (auto-detected if omitted); DPF: optional supported policy overrides")
	generateCmd.Flags().StringVar(&dpfInventoryPath, "inventory", "", "DPF inventory YAML input (required for --target dpf)")
	setFlagGroup(generateCmd, "inventory", GroupCommon)
	mustBindConfigFlags(generateCmd, &generateConfigOptions, configflags.ScopeGenerate)

	// Profile selection
	generateCmd.Flags().StringSliceVar(&groups, "groups", nil, "Generate manifests only for the named source groups (comma-separated identifiers from cluster-config.yaml). Mutually exclusive with --gpu-type.")
	generateCmd.Flags().StringVar(&gpuType, "gpu-type", "", "Generate manifests only for source groups whose gpuType matches (case-insensitive). Mutually exclusive with --groups.")
	generateCmd.MarkFlagsMutuallyExclusive("groups", "gpu-type")
	generateCmd.Flags().StringVar(&forPreset, "for", "", forFlagHelp())
	generateCmd.Flags().StringVar(&generateNodeSelector, "node-selector", "", "Node selector for the synthesized clusterConfig when --for is used (e.g., key=value,key2=value2). Required with --for.")

	// Output
	generateCmd.Flags().StringVar(&saveDeploymentFiles, "save-deployment-files", "", "Output directory for generated YAMLs")
	generateCmd.Flags().StringVar(&enabledPlugins, "enabled-plugins", "network-operator", "Comma-separated list of plugins to enable")

	// Deploy (optional)
	generateCmd.Flags().BoolVar(&deploy, "deploy", false, "Also deploy after generating")
	generateCmd.Flags().StringVar(&kubeconfig, "kubeconfig", "", "Kubeconfig (required with --deploy, falls back to $KUBECONFIG, then ~/.kube/config)")
	generateCmd.Flags().BoolVar(&dryRunFlag, "dry-run", false, "Preview what would be deployed")
	generateCmd.Flags().BoolVar(&overwriteExistingFlag, "overwrite-existing", false, "Converge the cluster to the rendered manifests when preflight detects drift: helm upgrade the chart on chart-version/values mismatch, delete stray Network Operator CRs in the operator namespace, and rewrite NicClusterPolicy component versions via SSA. Off by default — preflight fails fast and lists what would change.")

	setFlagGroup(generateCmd, "user-config", GroupCommon)
	setFlagGroup(generateCmd, "flavor", GroupCommon)
	setFlagGroup(generateCmd, "kubeconfig", GroupCommon)
	setFlagGroup(generateCmd, "network-operator-namespace", GroupCommon)
	setFlagGroup(generateCmd, "network-operator-release", GroupCommon)
	setFlagGroup(generateCmd, "nvaie-release", GroupCommon)
	setFlagGroup(generateCmd, "skip-network-operator-helm", GroupCommon)
	setFlagGroup(generateCmd, "manage-operators", GroupCommon)
	setFlagGroup(generateCmd, "image-pull-secrets", GroupCommon)
	setFlagGroup(generateCmd, "enabled-plugins", GroupCommon)

	setFlagGroup(generateCmd, "fabric", GroupProfile)
	setFlagGroup(generateCmd, "deployment-type", GroupProfile)
	setFlagGroup(generateCmd, "multirail", GroupProfile)
	setFlagGroup(generateCmd, "routing", GroupProfile)
	setFlagGroup(generateCmd, "ignore-arp", GroupProfile)
	setFlagGroup(generateCmd, "deploy-nic-configuration-template", GroupProfile)
	setFlagGroup(generateCmd, "spectrum-x", GroupProfile)
	setFlagGroup(generateCmd, "nais", GroupProfile)
	setFlagGroup(generateCmd, "nais-mode", GroupProfile)
	setFlagGroup(generateCmd, "groups", GroupProfile)
	setFlagGroup(generateCmd, "gpu-type", GroupProfile)
	setFlagGroup(generateCmd, "for", GroupProfile)
	setFlagGroup(generateCmd, "node-selector", GroupProfile)

	setFlagGroup(generateCmd, "multiplane-mode", GroupSpectrumX)
	setFlagGroup(generateCmd, "number-of-planes", GroupSpectrumX)
	setFlagGroup(generateCmd, "topology-scheme", GroupSpectrumX)
	setFlagGroup(generateCmd, "ip-version", GroupSpectrumX)
	setFlagGroup(generateCmd, "topology-file", GroupSpectrumX)
	setFlagGroup(generateCmd, "spectrum-x-config", GroupSpectrumX)
	setFlagGroup(generateCmd, "spectrum-x-configmap-name", GroupSpectrumX)

	setFlagGroup(generateCmd, "save-deployment-files", GroupGeneration)
	setFlagGroup(generateCmd, "network-namespaces", GroupGeneration)
	setFlagGroup(generateCmd, "enable-doca-driver", GroupGeneration)
	setFlagGroup(generateCmd, "workload-manifest", GroupGeneration)

	setFlagGroup(generateCmd, "deploy", GroupDeploy)
	setFlagGroup(generateCmd, "dry-run", GroupDeploy)
	setFlagGroup(generateCmd, "overwrite-existing", GroupDeploy)
	markGenerateTargetScopes()
}
