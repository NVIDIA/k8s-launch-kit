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
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/nvidia/k8s-launch-kit/pkg/configflags"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/releases"
	"github.com/nvidia/k8s-launch-kit/pkg/target"
)

// commandSchema describes a subcommand for AI agent discovery.
type commandSchema struct {
	Description string `json:"description"`
	Example     string `json:"example"`
}

// schema represents the tool's capabilities in a machine-readable format.
type schema struct {
	Version                          string                   `json:"version"`
	Description                      string                   `json:"description"`
	Commands                         map[string]commandSchema `json:"commands"`
	DefaultTarget                    string                   `json:"defaultTarget"`
	Targets                          []targetSchema           `json:"targets"`
	Phases                           []string                 `json:"phases"`
	Fabrics                          []string                 `json:"fabrics"`
	DeploymentTypes                  []string                 `json:"deploymentTypes"`
	OutputFormats                    []string                 `json:"outputFormats"`
	SupportedNetworkOperatorReleases []string                 `json:"supportedNetworkOperatorReleases"`
	ExitCodes                        map[string]string        `json:"exitCodes"`
	Flags                            map[string]flagSchema    `json:"flags"`
}

type flagSchema struct {
	Type           string                         `json:"type"`
	Default        string                         `json:"default,omitempty"`
	Description    string                         `json:"description"`
	Required       bool                           `json:"required,omitempty"`
	Targets        []string                       `json:"targets"`
	ConfigPaths    []string                       `json:"configPaths,omitempty"`
	PathsByCommand map[configflags.Scope][]string `json:"pathsByCommand,omitempty"`
}

type targetSchema struct {
	Name        string                       `json:"name"`
	Description string                       `json:"description"`
	Default     bool                         `json:"default,omitempty"`
	Phases      map[string]target.Capability `json:"phases"`
}

var schemaCmd = &cobra.Command{
	Use:   "schema",
	Short: "Print tool capabilities as JSON (for AI agents and automation)",
	Long:  `Output a machine-readable JSON description of l8k's capabilities, flags, and exit codes. Designed for AI agents to programmatically discover what this tool can do.`,
	Run: func(cmd *cobra.Command, args []string) {
		s := schema{
			Version:     Version,
			Description: "CLI tool for deploying NVIDIA cloud-native networking solutions on Kubernetes",
			Commands: map[string]commandSchema{
				"discover": {
					Description: "Discover cluster network hardware; with --user-config, replace clusterConfig, discoveredSecondaryNetwork and explicit CLI overrides",
					Example:     "l8k discover --kubeconfig ~/.kube/config --fabric ethernet --save-cluster-config ./cluster-config.yaml",
				},
				"generate": {
					Description: "Generate deployment manifests for a network profile",
					Example:     "l8k generate --user-config cluster-config.yaml --fabric ethernet --deployment-type sriov --save-deployment-files ./output",
				},
				"deploy": {
					Description: "Apply previously generated manifests to a Kubernetes cluster (NicClusterPolicy → per-group NicNodePolicy → remaining)",
					Example:     "l8k deploy --deployment-files ./deployment --kubeconfig ~/.kube/config",
				},
				"clean": {
					Description: "Remove a Kubernetes Network Operator deployment or roll back an OpenShift deployment using its retained bundle",
					Example:     "l8k clean --flavor ocp --deployment-files ./ocp-deployment --kubeconfig ~/.kube/config",
				},
				"validate": {
					Description: "Verify target deployment state and connectivity. Host also supports connectivity-only example directories. DPF requires explicit inventory and retained deployment-files; connectivity=false selects resource-only scope and JSON emits one terminal result.",
					Example:     "l8k validate --user-config ./cluster-config.yaml --deployment-files ./deployment",
				},
				"sosreport": {
					Description: "Collect diagnostic sosreport from a Kubernetes cluster",
					Example:     "l8k sosreport --kubeconfig ~/.kube/config --output-dir ./sosreport",
				},
				"schema": {
					Description: "Print tool capabilities as JSON (this command)",
					Example:     "l8k schema",
				},
			},
			DefaultTarget:                    string(target.Host),
			Targets:                          targetCapabilitiesSchema(),
			Phases:                           []string{"discover", "generate", "deploy", "validate"},
			Fabrics:                          []string{"ethernet", "infiniband"},
			DeploymentTypes:                  []string{"sriov", "rdma_shared", "host_device"},
			OutputFormats:                    []string{"text", "json"},
			SupportedNetworkOperatorReleases: releases.SupportedReleases(),
			ExitCodes: map[string]string{
				"0": "success",
				"1": "general_error",
				"2": "validation_error",
				"3": "cluster_error",
				"4": "deployment_error",
				"5": "partial_success",
			},
			Flags: map[string]flagSchema{
				"--target": {
					Type:        "string",
					Default:     string(target.Host),
					Description: "Deployment target. Omission preserves the existing host workflow; inspect targets[].phases for availability.",
				},
				"--config-dir": {
					Type:        "string",
					Description: "Directory containing optional l8k-config.yaml and presets/ overrides",
				},
				"--kubeconfig": {
					Type:        "string",
					Description: "Path to kubeconfig file for cluster access",
				},
				"--discover-cluster-config": {
					Type:        "bool",
					Default:     "false",
					Description: "Bootstrap a private NIC Configuration Daemon to discover cluster capabilities",
				},
				"--user-config": {
					Type:        "string",
					Description: "Host: cluster configuration file (base for discovery or full config without discovery). DPF: optional supported overrides alongside required --inventory.",
				},
				"--flavor": {
					Type: "string", Default: "k8s", Description: "Cluster flavor: k8s or ocp. OpenShift uses certified operator installations and OpenShift profiles.",
				},
				"--fabric": {
					Type:        "string",
					Description: "Override the resolved fabric type: infiniband, ethernet. Accepted by discover and generate.",
				},
				"--deployment-type": {
					Type:        "string",
					Description: "Override the resolved deployment type: sriov, rdma_shared, host_device. Accepted by discover and generate.",
				},
				"--multirail": {
					Type:        "bool",
					Default:     "true when absent",
					Description: "Override multirail deployment. Explicit false values from YAML or --multirail=false are preserved.",
				},
				"--routing": {
					Type:        "string",
					Default:     config.RoutingDestinationBased,
					Description: "Secondary-network routing mode: destination-based or source-based. source-based chains the automatic sbr CNI meta-plugin. Not applied to Spectrum-X profiles.",
				},
				"--ignore-arp": {
					Type:        "bool",
					Default:     "false",
					Description: "Chain the tuning CNI meta-plugin to make ARP ownership interface-local and prevent ARP flux across pod rails. Not applied to Spectrum-X profiles.",
				},
				"--spectrum-x": {
					Type:        "string",
					Description: "Enable Spectrum-X by passing the SPC-X RA version (e.g. RA2.1, RA2.2, RA2.3, RA2.4, RA3.1, RA3.2). Implies ethernet, sriov, and multirail; hardware-derived mode and plane defaults are persisted by discover.",
				},
				"--nais": {
					Type:        "bool",
					Default:     "false",
					Description: "Enable the NAIS east-west profile for NVKE/DSX OS (Network Operator 27.1 or later). Implies ethernet and sriov. Requires the rail mapping in profile.nais.rails; NAIS owns the primary network.",
				},
				"--nais-mode": {
					Type:        "string",
					Default:     config.NaisModeFull,
					Description: "NAIS profile mode: full renders host east-west VF/resource-pool policies and localnet CUDNs; cudn-only renders only the CUDNs and leaves VFs and device-plugin pools to NAIS.",
				},
				"--multiplane-mode": {
					Type:        "string",
					Description: "Spectrum-X multiplane mode override: none, swplb, hwplb. Auto-derived from NIC device ID when omitted.",
				},
				"--number-of-planes": {
					Type:        "int",
					Description: "Spectrum-X plane count override: 1, 2, 4, or 8. Auto-derived from NIC device ID when omitted.",
				},
				"--topology-scheme": {
					Type:        "string",
					Description: "Spectrum-X topology scheme for guide-based IP allocation: 2-tier or 3-tier.",
				},
				"--ip-version": {
					Type:        "string",
					Default:     config.SpectrumXIPVersionIPv4,
					Description: "Spectrum-X host-to-leaf IP version for guide-based CIDRPool allocation: ipv4 or ipv6.",
				},
				"--topology-file": {
					Type:        "string",
					Description: "Path to spcx-gen/reference-generator or contract-compliant NVIDIA AIR topology JSON used to generate Spectrum-X CIDRPool host static allocations. The format is detected from the JSON structure.",
				},
				"--spectrum-x-config": {
					Type:        "string",
					Description: "RA2.3 accepts a legacy ConfigMap or raw data.profile YAML; RA2.4 and RA3.1 require a doSPCX archive ConfigMap. RA3.2 requires a blueprint ConfigMap. Required for SPC-X RA versions newer than RA2.2.",
				},
				"--spectrum-x-configmap-name": {
					Type:        "string",
					Description: "Spectrum-X profile ConfigMap name when --spectrum-x-config contains raw data.profile YAML.",
				},
				"--save-deployment-files": {
					Type:        "string",
					Default:     "./deployment",
					Description: "Save generated deployment files to the specified directory",
				},
				"--deploy": {
					Type:        "bool",
					Default:     "false",
					Description: "Deploy the generated files to the Kubernetes cluster",
				},
				"--skip-wait": {
					Type: "bool", Default: "false",
					Description: "Skip controller-specific waits and use legacy batch deletion during l8k clean",
				},
				"--clean-timeout": {
					Type: "duration", Default: "0s",
					Description: "Bound custom resource teardown during l8k clean",
				},
				"--keep-helm-chart": {
					Type:        "bool",
					Default:     "false",
					Description: "With l8k clean, delete custom resources but keep the network-operator Helm release installed regardless of config",
				},
				"--skip-network-operator-helm": {
					Type:        "bool",
					Default:     "false",
					Description: "Skip Network Operator Helm values generation, chart installation, and Helm-specific validation while retaining Network Operator manifest handling.",
				},
				"--manage-operators": {
					Type:        "bool",
					Default:     "false",
					Description: "Also generate OpenShift OLM install artifacts (Namespace, OperatorGroup, Subscription). Allows generation with recorded unmet operator prerequisites. Otherwise install prerequisites externally and rerun discovery.",
				},
				"--dry-run": {
					Type:        "bool",
					Default:     "false",
					Description: "Preview what would be deployed without applying changes (requires --deploy)",
				},
				"--output": {
					Type:        "string",
					Default:     "text",
					Description: "Output format: text (human-readable) or json (structured for automation)",
				},
				"--yes": {
					Type:        "bool",
					Default:     "false",
					Description: "Auto-confirm all prompts without interactive input",
				},
				"--quiet": {
					Type:        "bool",
					Default:     "false",
					Description: "Suppress informational output for the root pipeline and discovery. With validate, supported only for --target dpf; the terminal result and errors remain visible.",
				},
				"--groups": {
					Type:        "[]string",
					Description: "Generate manifests only for the named source groups (comma-separated identifiers from cluster-config.yaml). Mutually exclusive with --gpu-type.",
				},
				"--gpu-type": {
					Type:        "string",
					Description: "Generate manifests only for source groups whose gpuType matches (case-insensitive). Mutually exclusive with --groups.",
				},
				"--node-selector": {
					Type:        "string",
					Default:     "feature.node.kubernetes.io/pci-15b3.present=true",
					Description: "Node selector written into the saved cluster-config (used at deploy time). Does NOT gate discovery scheduling — the daemon runs on all nodes and discoverable NICs are detected via sysfs; restricted BlueFields are excluded",
				},
				"--image-pull-secrets": {
					Type:        "[]string",
					Description: "Image pull secret names for Network Operator components and authenticated Helm downloads (comma-separated)",
				},
				"--network-operator-release": {
					Type:        "string",
					Description: "Network Operator release line (MAJOR.MINOR). See supportedNetworkOperatorReleases for valid values; populates component versions and gates version-specific template sections.",
				},
				"--validation-checks": {
					Type:        "[]string",
					Default:     "inherit from validation.checks",
					Description: "Comma-separated checks to run during validate connectivity: gateway, icmp, rping, ib_write_bw. Enabled GPUDirect DMA-BUF validation follows ib_write_bw.",
				},
				"--validation-mode": {
					Type:        "string",
					Default:     "inherit from validation.mode",
					Description: "Connectivity validation mode: quick, full, or strict.",
				},
				"--rdma-rping-iterations": {
					Type:        "int",
					Default:     "0 (inherit from validation.rdma.rpingIterations)",
					Description: "Number of rping client iterations during validate connectivity.",
				},
				"--rdma-ib-write-size": {
					Type:        "int",
					Default:     "0 (inherit from validation.rdma.ibWriteSize)",
					Description: "Message size for ib_write_bw -s during validate connectivity.",
				},
				"--rdma-ib-write-min-bandwidth-gbps": {
					Type:        "float",
					Default:     "0 (inherit from validation.rdma.ibWriteMinBandwidthGbps)",
					Description: "Minimum observed ib_write_bw peak bandwidth in Gbps required for a validate connectivity test to pass. Use 0 to disable bandwidth gating.",
				},
			},
		}
		annotateSchemaFlagTargets(&s)
		data, _ := json.MarshalIndent(s, "", "  ")
		fmt.Println(string(data))
	},
}

func targetCapabilitiesSchema() []targetSchema {
	descriptors := targetDescriptors()
	result := make([]targetSchema, 0, len(descriptors))
	for _, descriptor := range descriptors {
		phases := make(map[string]target.Capability, len(target.PublicPhases()))
		for _, phase := range target.PublicPhases() {
			phases[string(phase)] = descriptor.Capability(phase)
		}
		result = append(result, targetSchema{
			Name:        string(descriptor.Name),
			Description: descriptor.Description,
			Default:     descriptor.Name == target.Host,
			Phases:      phases,
		})
	}
	return result
}

func annotateSchemaFlagTargets(s *schema) {
	if s == nil {
		return
	}
	// DPF-specific inputs use typed request fields rather than Host config
	// options. Discover their schema from registered flags and target metadata.
	for _, command := range []*cobra.Command{discoverCmd, generateCmd, deployCmd, validateCmd} {
		command.LocalNonPersistentFlags().VisitAll(func(flag *pflag.Flag) {
			if _, exists := s.Flags["--"+flag.Name]; exists {
				return
			}
			if !slices.Contains(flag.Annotations[flagTargetsAnnotation], string(target.DPF)) {
				return
			}
			s.Flags["--"+flag.Name] = flagSchema{Type: flag.Value.Type(), Default: flag.DefValue, Description: flag.Usage}
		})
	}
	for _, definition := range configflags.Definitions() {
		name := "--" + definition.FlagName
		if _, exists := s.Flags[name]; exists {
			continue
		}
		s.Flags[name] = flagSchema{
			Type:        definition.ValueType,
			Description: definition.Usage,
		}
	}
	s.Flags["--set"] = flagSchema{
		Type: "stringArray", Description: rootCmd.Flags().Lookup("set").Usage,
		PathsByCommand: map[configflags.Scope][]string{
			configflags.ScopeRoot:     configflags.SetPaths(configflags.ScopeRoot),
			configflags.ScopeGenerate: configflags.SetPaths(configflags.ScopeGenerate),
			configflags.ScopeDiscover: configflags.SetPaths(configflags.ScopeDiscover),
		},
	}
	for name, spec := range s.Flags {
		spec.Targets = schemaFlagTargets(name)
		spec.ConfigPaths = networkoperatorplugin.ConfigPathsForFlag(name)
		s.Flags[name] = spec
	}
}

func schemaFlagTargets(schemaName string) []string {
	flagName := strings.TrimPrefix(schemaName, "--")
	var targets []string
	for _, command := range []*cobra.Command{rootCmd, discoverCmd, generateCmd, deployCmd, validateCmd} {
		flag := command.Flags().Lookup(flagName)
		if flag == nil {
			flag = command.PersistentFlags().Lookup(flagName)
		}
		if flag == nil || len(flag.Annotations[flagTargetsAnnotation]) == 0 {
			continue
		}
		// The schema groups flags by name across commands. Include every
		// registered target, even when the root command is Host-only.
		for _, name := range flag.Annotations[flagTargetsAnnotation] {
			if !slices.Contains(targets, name) {
				targets = append(targets, name)
			}
		}
	}
	if len(targets) > 0 {
		return targets
	}
	// Commands outside the target-aware lifecycle, such as clean, retain
	// their existing host semantics until they are explicitly migrated.
	return []string{string(target.Host)}
}

func init() {
	rootCmd.AddCommand(schemaCmd)
}
