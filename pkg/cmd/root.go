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
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nvidia/k8s-launch-kit/pkg/configflags"
	apperrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	applog "github.com/nvidia/k8s-launch-kit/pkg/log"
	"github.com/nvidia/k8s-launch-kit/pkg/options"
	"github.com/nvidia/k8s-launch-kit/pkg/target"
	hosttarget "github.com/nvidia/k8s-launch-kit/pkg/target/host"
	"github.com/nvidia/k8s-launch-kit/pkg/ui"
)

var (
	rootConfigOptions        options.Options
	logLevel                 string
	logFile                  string
	configDir                string
	flavor                   string // Standalone deploy, validate, and clean flags.
	saveDeploymentFiles      string
	deploy                   bool
	kubeconfig               string
	userConfig               string
	discoverClusterConfig    bool
	saveClusterConfig        string
	logger                   = log.Log.WithName("l8k")
	enabledPlugins           string
	networkOperatorNamespace string
	groups                   []string
	gpuType                  string
	nodeSelector             string
	outputFormat             string
	yesFlag                  bool
	quietFlag                bool
	dryRunFlag               bool
	forPreset                string
	deployTimeoutRoot        time.Duration
	keepNamespace            bool
	collapseNicRails         bool
	skipNetworkOperatorHelm  bool
)

// collapseNicRailsFlagHelp is the shared help text for --collapse-nic-rails on
// both the root pipeline and the `discover` subcommand.
const collapseNicRailsFlagHelp = "Advertise one rail per NIC: collapse a NIC's multi-plane PFs to its master PF, keeping a rail per port only for NICs whose VPD model is genuinely dual-port (\"2-port\"/\"Dual-port\"). Set to false to keep the legacy one-rail-per-PF behaviour (dev setups)."

// forFlagHelp is intentionally static. --config-dir is parsed after command
// initialization, so enumerating presets here would always show the default
// source rather than the source selected by the user.
func forFlagHelp() string {
	return "Generate for a known server preset (replaces clusterConfig from the preset). Requires --node-selector. Run 'l8k preset list' with the same --config-dir to list available names."
}

// rootCmd represents the base command when called without any subcommands
var rootCmd = &cobra.Command{
	Use:   "l8k",
	Short: "NVIDIA Kubernetes Launch Kit",
	Long: `
K8s Launch Kit (l8k) is a CLI tool for deploying and managing NVIDIA cloud-native solutions on Kubernetes. The tool helps provide flexible deployment workflows for optimal network performance with SR-IOV, RDMA, and other networking technologies.

### Discover Cluster Configuration
Bootstrap a private NIC Configuration Daemon to discover your cluster's
network capabilities and hardware configuration with --discover-cluster-config.
This phase can be skipped if you provide your own configuration file by using --user-config.
This phase resolves credentials from --kubeconfig, $KUBECONFIG, or ~/.kube/config.
Fresh discovery fills profile settings from the detected hardware and built-in
defaults. With --user-config, discovery replaces clusterConfig and
discoveredSecondaryNetwork while preserving other settings. Explicit CLI overrides apply in both modes.

### Generate Deployment Files
Based on the discovered or provided configuration,
generate a complete set of YAML deployment files for the selected network profile.
Files can be saved to disk using --save-deployment-files.
The profile is defined with --fabric, --deployment-type and --multirail flags,
or via a profile section in the user-config file.

### Deploy to Cluster
For the Host target, apply the generated deployment files in this command with --deploy. Credentials resolve from --kubeconfig, $KUBECONFIG, or ~/.kube/config. Skip this phase by omitting --deploy. DPF uses a separate 'l8k deploy --target dpf' command after bundle review; the combined DPF pipeline is unavailable.

### AI Agent / Automation Support
Use --output json for a structured result from this root pipeline.
Subcommands have their own output contracts; validate emits a JSON stream.
Use --yes to auto-confirm prompts, --quiet to suppress informational output, and --dry-run to preview deployments.
Use 'l8k schema' to discover tool capabilities programmatically.`,
	Example: `  # Discover cluster and generate SR-IOV ethernet deployment
  l8k --kubeconfig ~/.kube/config --discover-cluster-config \
    --fabric ethernet --deployment-type sriov --save-deployment-files ./output

  # Generate from saved config (no cluster access needed)
  l8k --user-config cluster-config.yaml --fabric ethernet \
    --deployment-type sriov --save-deployment-files ./output

  # Discover + deploy Spectrum-X with JSON output for automation
  l8k --kubeconfig ~/.kube/config --discover-cluster-config \
    --spectrum-x RA2.3 --multiplane-mode hwplb --number-of-planes 4 \
    --spectrum-x-config ./spectrum-x-profile-configmap.yaml \
    --network-operator-release 26.7 --deploy --output json --yes

  # Dry-run: preview what would be deployed
  l8k --user-config cluster-config.yaml --fabric ethernet \
    --deployment-type sriov --deploy --dry-run --output json

  # Get tool capabilities as JSON (for AI agents)
  l8k schema`,
	Run: func(cmd *cobra.Command, args []string) {
		// Bare `l8k` invocation: print help instead of erroring on the
		// missing-config validation. Any flag or positional argument
		// signals the user wanted the full-pipeline behaviour.
		if cmd.Flags().NFlag() == 0 && len(args) == 0 {
			_ = cmd.Help()
			return
		}

		enabledPlugins := parseEnabledPlugins(enabledPlugins)
		// Config-backed fields are populated by the tag-driven binder. The
		// remaining fields control command execution rather than YAML.
		opts := collectConfigFlags(cmd, rootConfigOptions, args)
		opts.LaunchKitVersion = Version
		opts.LogLevel = logLevel
		opts.LogFile = logFile
		opts.ConfigDir = configDir
		opts.UserConfig = userConfig
		opts.DiscoverClusterConfig = discoverClusterConfig
		opts.Groups = groups
		opts.GpuType = gpuType
		opts.NodeSelector = nodeSelector
		opts.CollapseNicRails = collapseNicRails
		opts.ForPreset = forPreset
		opts.SaveDeploymentFiles = saveDeploymentFiles
		opts.Deploy = deploy
		opts.Kubeconfig = kubeconfig
		opts.DeployTimeout = deployTimeoutRoot
		opts.SaveClusterConfig = saveClusterConfig
		opts.EnabledPlugins = enabledPlugins
		opts.OutputFormat = outputFormat
		opts.Yes = yesFlag
		opts.Quiet = quietFlag
		opts.DryRun = dryRunFlag
		logger.Info("SaveConfig", "val", opts)
		runTargetCommand(cmd, target.Pipeline, hosttarget.NewPipelineAdapter(
			hosttarget.LauncherRequest{Options: opts},
			hosttarget.NewLauncherRunner(),
		))
	},
}

// Execute adds all child commands to the root command and sets flags appropriately.
// This is called by main.main(). It only needs to happen once to the rootCmd.
func Execute() {
	err := rootCmd.Execute()
	if err != nil {
		os.Exit(1)
	}
}

func init() {
	cobra.OnInitialize(initConfig)
	addTargetFlag(rootCmd)

	// Phase 0: Plugin flags
	rootCmd.Flags().StringVar(&enabledPlugins, "enabled-plugins", "network-operator", "Comma-separated list of plugins to enable")

	// Phase 1: Cluster discovery flags
	rootCmd.Flags().BoolVar(&discoverClusterConfig, "discover-cluster-config", false, "Bootstrap a private NIC Configuration Daemon to discover cluster capabilities")
	rootCmd.Flags().StringVar(&saveClusterConfig, "save-cluster-config", "", "Save discovered cluster configuration to the specified path (defaults to --user-config path if set, otherwise ./cluster-config.yaml)")
	rootCmd.Flags().StringVar(&userConfig, "user-config", "", "Use provided cluster configuration file (as base config for discovery or as full config without discovery)")
	mustBindConfigFlags(rootCmd, &rootConfigOptions, configflags.ScopeRoot)

	// Phase 2: Deployment generation flags
	rootCmd.Flags().StringSliceVar(&groups, "groups", nil, "Generate manifests only for the named source groups (comma-separated identifiers from cluster-config.yaml). Mutually exclusive with --gpu-type.")
	rootCmd.Flags().StringVar(&gpuType, "gpu-type", "", "Generate manifests only for source groups whose gpuType matches (case-insensitive). Mutually exclusive with --groups.")
	rootCmd.MarkFlagsMutuallyExclusive("groups", "gpu-type")
	rootCmd.Flags().StringVar(&nodeSelector, "node-selector", "feature.node.kubernetes.io/pci-15b3.present=true", "Node selector written into the saved cluster-config (used at deploy time). Does NOT gate discovery scheduling — the daemon runs on all nodes and discoverable NICs are detected via sysfs; restricted BlueFields are excluded")
	rootCmd.Flags().BoolVar(&collapseNicRails, "collapse-nic-rails", true, collapseNicRailsFlagHelp)
	rootCmd.Flags().StringVar(&forPreset, "for", "", forFlagHelp())
	rootCmd.Flags().StringVar(&saveDeploymentFiles, "save-deployment-files", "./deployment", "Save generated deployment files to the specified directory")

	// Phase 3: Cluster deployment flags
	rootCmd.Flags().BoolVar(&deploy, "deploy", false, "Deploy the generated files to the Kubernetes cluster")
	rootCmd.Flags().StringVar(&kubeconfig, "kubeconfig", "", "Path to kubeconfig file for cluster deployment (required when using --deploy; falls back to $KUBECONFIG, then ~/.kube/config)")
	rootCmd.Flags().DurationVar(&deployTimeoutRoot, "deploy-timeout", 0, "Maximum end-to-end wall-clock budget for the deploy phase (e.g. 45m, 2h). 0 (the default) means no deadline; the deploy polls until every manifest reaches a terminal state.")

	// Output control flags
	rootCmd.PersistentFlags().StringVar(&configDir, "config-dir", "", "Directory containing optional l8k-config.yaml and presets/ overrides")
	rootCmd.PersistentFlags().StringVar(&outputFormat, "output", "text", "Output format: text (default, human-readable) or json (structured, for automation and AI agents)")
	rootCmd.Flags().BoolVarP(&yesFlag, "yes", "y", false, "Auto-confirm all prompts without interactive input")
	rootCmd.Flags().BoolVarP(&quietFlag, "quiet", "q", false, "Suppress informational output (errors still shown)")
	rootCmd.Flags().BoolVar(&dryRunFlag, "dry-run", false, "Preview what would be deployed without applying changes to the cluster")

	// Logging flags
	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "", "Enable logging at specified level (trace, debug, info, warn, error)")
	rootCmd.PersistentFlags().StringVar(&logFile, "log-file", "", "Write logs to file instead of stderr")

	// Group the flags into labelled sections in --help output. The phase
	// comments above describe the same grouping; this propagates the intent
	// into the rendered help. installGroupedUsage propagates the template
	// to every subcommand via cobra's parent lookup.
	setFlagGroup(rootCmd, "enabled-plugins", GroupCommon)
	setFlagGroup(rootCmd, "config-dir", GroupCommon)
	setFlagGroup(rootCmd, "user-config", GroupCommon)
	setFlagGroup(rootCmd, "flavor", GroupCommon)
	setFlagGroup(rootCmd, "kubeconfig", GroupCommon)
	setFlagGroup(rootCmd, "network-operator-namespace", GroupCommon)
	setFlagGroup(rootCmd, "network-operator-release", GroupCommon)
	setFlagGroup(rootCmd, "nvaie-release", GroupCommon)
	setFlagGroup(rootCmd, "skip-network-operator-helm", GroupCommon)
	setFlagGroup(rootCmd, "manage-operators", GroupCommon)
	setFlagGroup(rootCmd, "node-selector", GroupCommon)
	setFlagGroup(rootCmd, "image-pull-secrets", GroupCommon)

	setFlagGroup(rootCmd, "discover-cluster-config", GroupDiscovery)
	setFlagGroup(rootCmd, "save-cluster-config", GroupDiscovery)
	setFlagGroup(rootCmd, "collapse-nic-rails", GroupDiscovery)

	setFlagGroup(rootCmd, "fabric", GroupProfile)
	setFlagGroup(rootCmd, "deployment-type", GroupProfile)
	setFlagGroup(rootCmd, "multirail", GroupProfile)
	setFlagGroup(rootCmd, "routing", GroupProfile)
	setFlagGroup(rootCmd, "ignore-arp", GroupProfile)
	setFlagGroup(rootCmd, "deploy-nic-configuration-template", GroupProfile)
	setFlagGroup(rootCmd, "spectrum-x", GroupProfile)
	setFlagGroup(rootCmd, "nais", GroupProfile)
	setFlagGroup(rootCmd, "nais-mode", GroupProfile)
	setFlagGroup(rootCmd, "groups", GroupProfile)
	setFlagGroup(rootCmd, "gpu-type", GroupProfile)
	setFlagGroup(rootCmd, "for", GroupProfile)

	setFlagGroup(rootCmd, "multiplane-mode", GroupSpectrumX)
	setFlagGroup(rootCmd, "number-of-planes", GroupSpectrumX)
	setFlagGroup(rootCmd, "topology-scheme", GroupSpectrumX)
	setFlagGroup(rootCmd, "ip-version", GroupSpectrumX)
	setFlagGroup(rootCmd, "topology-file", GroupSpectrumX)
	setFlagGroup(rootCmd, "spectrum-x-config", GroupSpectrumX)
	setFlagGroup(rootCmd, "spectrum-x-configmap-name", GroupSpectrumX)

	setFlagGroup(rootCmd, "save-deployment-files", GroupGeneration)
	setFlagGroup(rootCmd, "network-namespaces", GroupGeneration)
	setFlagGroup(rootCmd, "enable-doca-driver", GroupGeneration)
	setFlagGroup(rootCmd, "workload-manifest", GroupGeneration)

	setFlagGroup(rootCmd, "deploy", GroupDeploy)
	setFlagGroup(rootCmd, "deploy-timeout", GroupExecution)
	setFlagGroup(rootCmd, "dry-run", GroupExecution)

	setFlagGroup(rootCmd, "output", GroupOutputLogging)
	setFlagGroup(rootCmd, "yes", GroupOutputLogging)
	setFlagGroup(rootCmd, "quiet", GroupOutputLogging)
	setFlagGroup(rootCmd, "log-level", GroupOutputLogging)
	setFlagGroup(rootCmd, "log-file", GroupOutputLogging)
	markRootTargetScopes()

	installGroupedUsage(rootCmd)
}

// validateConfig validates the CLI flag combinations
func validateConfig(options *options.Options) error {
	return hosttarget.ValidatePipelineOptions(options)
}

// validateProfileFlagValues validates profile enums that can be supplied to
// discover, generate, or the root pipeline before any cluster-side work.
// Partial profiles are valid because the resolution phase fills missing
// values from discovered hardware.
func validateProfileFlagValues(opts *options.Options) error {
	return hosttarget.ValidateProfileFlagValues(opts)
}

// applySpectrumXSyntaxChecks is the Phase 1 Spectrum-X enum/value validator. A
// Host adapter runs it while binding, before LoadFullConfig and
// ApplyHardwareDefaults, so it catches obvious typos (for example,
// `--multiplane-mode bogus`) without false positives from values that defaults
// are about to fill.
//
// Cohort/cross-flag rules ("RA2.1 requires release 26.1", "spectrum-x
// requires ethernet fabric", etc.) live in
// `pkg/resolve.ValidateResolvedConfig` and run AFTER defaults have a
// chance to fill them in.
//
// Implicit defaulting (Spectrum-X → fabric=ethernet etc.) lives in
// `pkg/resolve.ApplyHardwareDefaults`.
func applySpectrumXSyntaxChecks(opts *options.Options) error {
	return hosttarget.ValidateSpectrumXSyntax(opts)
}

// exitWithError prints the error and exits with the appropriate code.
// In JSON mode, emits a structured JSON error to stdout. In text mode,
// prints `Error: <message>` followed by `Suggestion: <suggestion>` on
// a separate line when the structured error carries one — surfaces the
// remediation hint without redundancy when the message already mentions
// the wrong state.
func exitWithError(se *apperrors.StructuredError, outputFormat string) {
	if outputFormat == "json" {
		errJSON, _ := json.Marshal(se)
		result := ui.JSONResult{
			Success: false,
			Error:   errJSON,
		}
		data, _ := json.MarshalIndent(result, "", "  ")
		fmt.Fprintf(os.Stdout, "%s\n", data)
		fmt.Fprintf(os.Stderr, "Error: %s\n", se.Error())
	} else {
		fmt.Fprintf(os.Stderr, "Error: %s\n", se.Error())
		if se.Suggestion != "" {
			fmt.Fprintf(os.Stderr, "Suggestion: %s\n", se.Suggestion)
		}
	}
	os.Exit(se.ExitCode)
}

func parseEnabledPlugins(enabledPlugins string) []string {
	return strings.Split(enabledPlugins, ",")
}

// defaultKubeconfigHomeFile is the kubectl-style default kubeconfig location
// ($HOME/.kube/config). Overridable in tests.
var defaultKubeconfigHomeFile = clientcmd.RecommendedHomeFile

// resolveKubeconfig resolves the kubeconfig path from flag or environment.
// Priority: 1) --kubeconfig flag, 2) $KUBECONFIG env var, 3) $HOME/.kube/config
// (the kubectl default — only returned when the file exists).
func resolveKubeconfig(flagValue string) (string, error) {
	if flagValue != "" {
		return flagValue, nil
	}
	if envVal := os.Getenv("KUBECONFIG"); envVal != "" {
		return envVal, nil
	}
	if defaultKubeconfigHomeFile != "" {
		if _, err := os.Stat(defaultKubeconfigHomeFile); err == nil {
			return defaultKubeconfigHomeFile, nil
		}
	}
	return "", fmt.Errorf("no kubeconfig found: set $KUBECONFIG, pass --kubeconfig <path>, or create %s", defaultKubeconfigHomeFile)
}

// initConfig reads in config file and ENV variables if set.
func initConfig() {
	// Detect if --log-level was explicitly set
	logLevelFlag := rootCmd.PersistentFlags().Lookup("log-level")
	loggingEnabled := logLevelFlag.Changed

	if loggingEnabled {
		applog.SetLoggingEnabled(true)
		if logLevel == "" {
			logLevel = "info" // default when enabled
		}
	} else {
		applog.SetLoggingEnabled(false)
	}

	// Configure log file if specified
	if logFile != "" {
		if err := applog.SetLogFile(logFile); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Failed to open log file: %v\n", err)
		}
	}

	// Initialize logging
	applog.InitLog()

	// Set log level if logging is enabled
	if loggingEnabled && logLevel != "" {
		if err := applog.SetLogLevel(logLevel); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Invalid log level %q: %v\n", logLevel, err)
		}
	}

	// Implementation for config initialization
	// This can be expanded later to read from config files
}
