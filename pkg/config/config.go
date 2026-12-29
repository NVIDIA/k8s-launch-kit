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

package config

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"math"
	"net"
	"strings"
	"sync"

	"github.com/go-logr/logr"
	"gopkg.in/yaml.v2"
	k8svalidation "k8s.io/apimachinery/pkg/util/validation"
)

//go:generate go run ../../hack/configgen -input ../../cluster-config.yaml -output default_config_generated.go

var (
	spectrumXPrefixDefaultsOnce sync.Once
	spectrumXPrefixDefaults     *SpectrumXConfig
	spectrumXPrefixDefaultsErr  error
)

// DefaultConfigYAML returns a copy of the embedded default configuration
// source. Discovery uses it to preserve field comments when no filesystem
// override is selected. The copy is safe for callers to mutate.
func DefaultConfigYAML() []byte {
	return bytes.Clone(defaultConfigYAML)
}

// DefaultLaunchKitConfig returns a freshly-parsed copy of the binary's
// embedded default configuration. Returned value is safe to mutate; each call
// re-parses to avoid sharing pointers between callers.
//
// This is the library-mode entry point: a Go caller that does not want to
// rely on any filesystem layout can construct a LaunchKitConfig with sensible
// defaults via this function alone, then optionally override fields in code.
func DefaultLaunchKitConfig() (*LaunchKitConfig, error) {
	var cfg LaunchKitConfig
	if err := yaml.Unmarshal(defaultConfigYAML, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse embedded cluster-config defaults: %w", err)
	}
	if err := ApplyFlavorDefaults(&cfg); err != nil {
		return nil, err
	}
	if cfg.Profile != nil && cfg.Profile.SpectrumX != nil {
		if err := NormalizeSpectrumXProfileConfig(cfg.Profile.SpectrumX); err != nil {
			return nil, fmt.Errorf("invalid embedded spectrum-x profile config: %w", err)
		}
	}
	if cfg.Profile != nil {
		NormalizeNaisProfileConfig(cfg.Profile.Nais)
	}
	if err := NormalizeMaintenance(&cfg); err != nil {
		return nil, fmt.Errorf("invalid embedded maintenance config: %w", err)
	}
	ApplyNvIpamDefaults(&cfg)
	if err := validateDOCADriverConfig(cfg.DOCADriver); err != nil {
		return nil, fmt.Errorf("invalid embedded docaDriver config: %w", err)
	}
	cfg.Validation = NormalizeValidationConfig(cfg.Validation)
	if err := ValidateValidationConfig(cfg.Validation); err != nil {
		return nil, fmt.Errorf("invalid embedded validation config: %w", err)
	}
	return &cfg, nil
}

// MachineLabelKey is the node label `l8k discover` writes onto every node
// whose group has both machineType and gpuType resolved. Its value is the
// group's generated identifier, so per-source-group NodeSelectors and
// generated names use the same stable identity.
const MachineLabelKey = "nvidia.kubernetes-launch-kit.machine"

// GPULabelKey is the node label `l8k discover` writes onto every node
// whose group has gpuType resolved. The value is the literal `<gpuType>`
// (e.g. `NVIDIA-H100-NVL`) — same shape as `nvidia.com/gpu.product`. Used
// as the auto-merged-group `NodeSelector` when source groups span
// machineTypes but share a GPU type.
const GPULabelKey = "nvidia.kubernetes-launch-kit.gpu"

const (
	// MaxLabelValueLength is the Kubernetes hard limit for label values.
	MaxLabelValueLength = 63
	// MaxGeneratedIdentifierLength leaves room for prefixes added to generated
	// resource names and label values while retaining a collision-resistant hash.
	MaxGeneratedIdentifierLength = 30
	// generatedIdentifierHashLength is the number of FNV-32a hex digits kept
	// in shortened generated identities. The leading dash is additional.
	generatedIdentifierHashLength = 6
	// labelValueHashLength retains the existing hash width for GPU label values,
	// which continue to use Kubernetes' full label-value budget.
	labelValueHashLength = 8
)

const (
	RoutingDestinationBased = "destination-based"
	RoutingSourceBased      = "source-based"
)

const (
	SpectrumXTopology2Tier = "2-tier"
	SpectrumXTopology3Tier = "3-tier"
	SpectrumXIPVersionIPv4 = "ipv4"
	SpectrumXIPVersionIPv6 = "ipv6"
)

// GeneratedGroupIdentifier returns the shared identifier used by a source
// group and its MachineLabelKey node label. Normalization removes complete
// "nvidia" segments and shortens common machine segments ("thinksystem" to
// "ts", "poweredge" to "pe"). Long identities retain balanced prefixes from
// machineType and gpuType plus a deterministic 6-hex FNV-32a hash. If one
// component is shorter than half of the readable budget, the other component
// receives the unused space.
func GeneratedGroupIdentifier(machineType, gpuType string) string {
	if machineType == "" || gpuType == "" {
		return ""
	}

	machine := normalizeIdentifier(machineType)
	gpu := normalizeIdentifier(gpuType)
	if machine == "" {
		return truncateIdentifierWithHash(gpu)
	}
	if gpu == "" {
		return truncateIdentifierWithHash(machine)
	}

	raw := machine + "-" + gpu
	if len(raw) <= MaxGeneratedIdentifierLength {
		return raw
	}

	suffix := hashSuffix(raw, generatedIdentifierHashLength)
	readableBudget := MaxGeneratedIdentifierLength - len(suffix) - 1
	machineBudget := readableBudget / 2
	gpuBudget := readableBudget - machineBudget
	if len(machine) < machineBudget {
		machineBudget = len(machine)
		gpuBudget = readableBudget - machineBudget
	} else if len(gpu) < gpuBudget {
		gpuBudget = len(gpu)
		machineBudget = readableBudget - gpuBudget
	}

	return machine[:machineBudget] + "-" + gpu[:gpuBudget] + suffix
}

// MachineLabelValue returns the generated source-group identifier used as the
// MachineLabelKey node label. It is kept as a named helper for callers that
// construct selector values outside discovery.
func MachineLabelValue(machineType, gpuType string) string {
	return GeneratedGroupIdentifier(machineType, gpuType)
}

// GPULabelValue returns the gpu label value, applying the same
// truncate-with-hash rule as `MachineLabelValue` for long gpuType
// strings. Returns "" only when input is empty.
func GPULabelValue(gpuType string) string {
	if gpuType == "" {
		return ""
	}
	return truncateWithHash(gpuType, MaxLabelValueLength, labelValueHashLength)
}

// truncateWithHash returns s unchanged when it fits maxLen bytes. Longer
// values retain a readable prefix and the requested number of FNV-32a hash
// digits from the full input.
func truncateWithHash(s string, maxLen, hashLength int) string {
	if len(s) <= maxLen {
		return s
	}
	suffix := hashSuffix(s, hashLength)
	prefixBudget := maxLen - len(suffix)
	prefix := strings.TrimRight(s[:prefixBudget], "-_.")
	return prefix + suffix
}

func hashSuffix(s string, hashLength int) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	fullHash := fmt.Sprintf("%08x", h.Sum32())
	return "-" + fullHash[:hashLength]
}

// SanitizeIdentifier converts a product-type or label-value string into a
// valid K8s name component: lowercases the input, replaces spaces with
// hyphens, removes complete "nvidia" segments, and applies common segment
// shortenings before deterministically bounding the result to 30 bytes with a
// 6-hex hash when needed. Used for single-component generated identities such
// as auto-merged GPU groups.
func SanitizeIdentifier(s string) string {
	return truncateIdentifierWithHash(normalizeIdentifier(s))
}

func normalizeIdentifier(s string) string {
	s = strings.ToLower(s)
	// Map non-alphanumerics to '-' so the identifier is a valid RFC 1123 name
	// (it is used directly as metadata.name for CRs like NicNodePolicy).
	s = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			return r
		}
		return '-'
	}, s)
	segments := strings.Split(s, "-")
	filtered := segments[:0]
	for _, segment := range segments {
		switch segment {
		case "", "nvidia": // drop empties (collapse/trim hyphens) and vendor token
			continue
		case "thinksystem":
			segment = "ts"
		case "poweredge":
			segment = "pe"
		}
		filtered = append(filtered, segment)
	}
	return strings.Join(filtered, "-")
}

func truncateIdentifierWithHash(s string) string {
	return truncateWithHash(s, MaxGeneratedIdentifierLength, generatedIdentifierHashLength)
}

// LaunchKitConfig represents the l8k-config.yaml structure
type LaunchKitConfig struct {
	// NVAIERelease selects a reviewed NVIDIA AI Enterprise compatibility cohort.
	NVAIERelease             string                          `yaml:"nvaieRelease,omitempty"`
	namespacePresence        flavorNamespacePresence         `yaml:"-"`
	Flavor                   string                          `yaml:"flavor,omitempty"`
	Cluster                  *ClusterNetworkConfig           `yaml:"cluster,omitempty"`
	NetworkOperator          *NetworkOperatorConfig          `yaml:"networkOperator,omitempty"`
	DOCADriver               *DOCADriverConfig               `yaml:"docaDriver,omitempty"`
	Maintenance              *MaintenanceConfig              `yaml:"maintenance,omitempty"`
	NFD                      *NFDConfig                      `yaml:"nfd,omitempty"`
	NvIpam                   *NvIpamConfig                   `yaml:"nvIpam,omitempty"`
	Sriov                    *SriovConfig                    `yaml:"sriov,omitempty"`
	Hostdev                  *HostdevConfig                  `yaml:"hostdev,omitempty"`
	RdmaShared               *RdmaSharedConfig               `yaml:"rdmaShared,omitempty"`
	Ipoib                    *IpoibConfig                    `yaml:"ipoib,omitempty"`
	Macvlan                  *MacvlanConfig                  `yaml:"macvlan,omitempty"`
	SpectrumX                *SpectrumXConfig                `yaml:"spectrumX,omitempty"`
	NicConfigurationOperator *NicConfigurationOperatorConfig `yaml:"nicConfigurationOperator,omitempty"`
	// OCPOperatorInstall is the opt-in OLM install block (--manage-operators):
	// when enabled, generate also emits the operators' Namespace, OperatorGroup,
	// and Subscription instead of assuming they are already installed.
	OCPOperatorInstall *OCPOperatorInstallConfig `yaml:"ocpOperatorInstall,omitempty"`
	// NetworkNamespaces is the set of namespaces the secondary-network CRs
	// (SriovNetwork, SriovIBNetwork, HostDeviceNetwork, MacvlanNetwork,
	// IPoIBNetwork) and their example test DaemonSets are rendered into —
	// one independent copy per namespace. Shared resources (IPPool,
	// NicNodePolicy, SriovNetworkNodePolicy, NicClusterPolicy, …) are NOT
	// duplicated. Empty defaults to a single "default" namespace.
	NetworkNamespaces []string `yaml:"networkNamespaces,omitempty"`
	// CurrentNetworkNamespace is transient render state. The renderer sets it
	// to one NetworkNamespaces entry while producing that namespace's copy;
	// it is never part of the persisted configuration schema.
	CurrentNetworkNamespace string `yaml:"-"`
	// ValidationGPUResourceCount is transient render state. The renderer
	// computes the largest GPU prefix required across every source group in a
	// DaemonSet render bucket so endpoint-specific CUDA indices remain visible
	// after compatible groups are merged. It is never persisted in user config.
	ValidationGPUResourceCount int                          `yaml:"-"`
	Workload                   *WorkloadConfig              `yaml:"workload,omitempty"`
	Validation                 *ValidationConfig            `yaml:"validation,omitempty"`
	Profile                    *Profile                     `yaml:"profile,omitempty"`
	ClusterConfig              []ClusterConfig              `yaml:"clusterConfig,omitempty"`
	DiscoveredSecondaryNetwork *SecondaryNetworkObservation `yaml:"discoveredSecondaryNetwork,omitempty"`
	DiscoveredOCPOperators     []DiscoveredOCPOperator      `yaml:"discoveredOCPOperators,omitempty"`
	DiscoveredDOCAHost         []DOCAHostObservation        `yaml:"discoveredDocaHost,omitempty"`
	DiscoveredDOCAHostScope    *DOCAHostScope               `yaml:"discoveredDocaHostScope,omitempty"`
}

// DiscoveredOCPOperator records one inspected installation independently of
// operator-management intent. Issue is empty when its CSV and API were ready;
// Version is the observed CSV version, checked against later release choices.
type DiscoveredOCPOperator struct {
	Package   string `yaml:"package"`
	Namespace string `yaml:"namespace"`
	CSV       string `yaml:"csv,omitempty"`
	Version   string `yaml:"version,omitempty"`
	Issue     string `yaml:"issue,omitempty"`
}

type NetworkOperatorConfig struct {
	SecondaryNetwork *SecondaryNetworkPolicy `yaml:"secondaryNetwork,omitempty"`
	Version          string                  `yaml:"version"`
	ComponentVersion string                  `yaml:"componentVersion"`
	// SkipHelmChart disables l8k's Network Operator Helm boundary. Generate
	// omits values.yaml, deploy skips chart installation and Helm preflight
	// checks, validate skips Helm release version and values checks, and clean
	// retains the externally-owned Helm release. Network Operator manifests,
	// component-version checks, and clean's CR deletion are unaffected.
	SkipHelmChart bool `yaml:"skipHelmChart"`
	// SelectedRelease is the catalog key (MAJOR.MINOR, e.g. "26.4") chosen via
	// --network-operator-release. Empty means "no release pinned"; templates
	// treat that as "latest" so existing configs render the newest gates by
	// default. When non-empty, ApplyOptionsToConfig has already populated
	// Version/ComponentVersion/Repository and DOCADriver.Version from the
	// embedded catalog.
	SelectedRelease string `yaml:"selectedRelease,omitempty"`
	Repository      string `yaml:"repository"`
	// OperatorRepository is the registry path for the network-operator
	// BINARY image itself, distinct from Repository (which is the
	// COMPONENT-images registry rendered into NicClusterPolicy /
	// NicNodePolicy). Populated by ApplyNetworkOperatorRelease from
	// the embedded catalog. Stable releases publish the operator
	// under `nvcr.io/nvidia/cloud-native`; staging keeps both at the
	// same path under `nvcr.io/nvstaging/mellanox`.
	OperatorRepository string   `yaml:"operatorRepository,omitempty"`
	Namespace          string   `yaml:"namespace"`
	ImagePullSecrets   []string `yaml:"imagePullSecrets,omitempty"`
	// HelmRepoURL is the Helm chart repository URL for the network-operator
	// chart. Populated by ApplyNetworkOperatorRelease from the embedded catalog;
	// users may override it in l8k-config.yaml. Empty means "no helm install"
	// — `l8k deploy` falls back to assuming the operator is managed out-of-band.
	HelmRepoURL string `yaml:"helmRepoURL,omitempty"`
}

type DOCADriverConfig struct {
	// Enable selects the container driver and defaults to true. After discovery,
	// an omitted choice resolves to false only when every inventory worker has
	// host DOCA-HOST installed.
	Enable                      bool   `yaml:"enable"`
	Version                     string `yaml:"version"`
	UnloadStorageModules        bool   `yaml:"unloadStorageModules"`
	EnableNFSRDMA               bool   `yaml:"enableNFSRDMA"`
	UnloadThirdPartyRDMAModules bool   `yaml:"unloadThirdPartyRDMAModules"`
	// SkipPreflightChecks controls the init container's module dependency check.
	// When false (l8k default), the check runs and any blocking dependency fails
	// the init container, preventing MOFED load. When true, the check is skipped
	// entirely and init succeeds immediately. The init container binary's own
	// default (`envDefault:"true"`) is overridden here because l8k is opinionated:
	// a deployment tool should surface hardware-compat issues early rather than
	// letting a broken MOFED reload happen silently downstream.
	SkipPreflightChecks bool `yaml:"skipPreflightChecks"`
	// Env is an advanced escape hatch for environment variables that are not
	// modeled by first-class DOCADriverConfig fields. Entries are forwarded to
	// the Network Operator's ofedDriver spec. When a name also has a generated
	// value (for example UNLOAD_STORAGE_MODULES), this value takes precedence.
	Env []DOCADriverEnvVar `yaml:"env,omitempty"`
}

// DOCADriverEnvVar is a literal environment variable forwarded to the
// Network Operator's ofedDriver configuration.
type DOCADriverEnvVar struct {
	Name  string `yaml:"name"`
	Value string `yaml:"value"`
}

// DefaultNvIpamPerNodeBlockSize is the address block reserved per node when
// nvIpam.perNodeBlockSize is omitted.
const DefaultNvIpamPerNodeBlockSize = 10

// DefaultNvIpamStartingGateway selects the first usable address of each subnet.
const DefaultNvIpamStartingGateway = 1

type NvIpamConfig struct {
	PoolName string `yaml:"poolName"`
	// PerNodeBlockSize is the number of addresses NV-IPAM reserves for each
	// node from an IPPool. Zero is treated as unspecified and defaults to 10.
	PerNodeBlockSize int                  `yaml:"perNodeBlockSize,omitempty"`
	Subnets          []NvIpamSubnetConfig `yaml:"subnets,omitempty"`
	StartingSubnet   string               `yaml:"startingSubnet,omitempty"`
	Mask             int                  `yaml:"mask,omitempty"`
	Offset           int                  `yaml:"offset,omitempty"`
	// StartingGateway is a positive host offset from each generated subnet's
	// network address. Manual subnet gateways take precedence.
	StartingGateway int `yaml:"startingGateway,omitempty"`
	// ReserveFirstIPs excludes the first N host addresses of EVERY subnet
	// (network address upward, e.g. 10 → .0–.9 on a /24). Applied to both
	// auto-generated and manually-listed subnets. Mask-agnostic.
	ReserveFirstIPs int `yaml:"reserveFirstIPs,omitempty"`
	// ReserveLastIPs excludes the last N host addresses of EVERY subnet
	// (broadcast address downward, e.g. 6 → .250–.255 on a /24).
	ReserveLastIPs int `yaml:"reserveLastIPs,omitempty"`
}

type NvIpamSubnetConfig struct {
	Subnet  string `yaml:"subnet"`
	Gateway string `yaml:"gateway"`
	// Exclusions are IP ranges removed from the pool's allocatable set. The
	// computed ReserveFirstIPs/ReserveLastIPs ranges are prepended to any
	// ranges listed here (reserve first, then explicit).
	Exclusions []NvIpamExclusion `yaml:"exclusions,omitempty"`
}

// NvIpamExclusion is a contiguous [StartIP, EndIP] range (inclusive) excluded
// from an IPPool. Mirrors the NV-IPAM IPPool CRD's spec.exclusions[] shape.
type NvIpamExclusion struct {
	StartIP string `yaml:"startIP"`
	EndIP   string `yaml:"endIP"`
}

type SriovConfig struct {
	OperatorNamespace string `yaml:"operatorNamespace,omitempty"`
	EthernetMtu       int    `yaml:"ethernetMtu"`
	InfinibandMtu     int    `yaml:"infinibandMtu"`
	NumVfs            int    `yaml:"numVfs"`
	Priority          int    `yaml:"priority"`
	ResourceName      string `yaml:"resourceName"`
	NetworkName       string `yaml:"networkName"`
	DisableDrain      bool   `yaml:"disableDrain,omitempty"`
}

// ValidateSriovConfig checks SR-IOV settings shared by resolution and rendering.
func ValidateSriovConfig(cfg *SriovConfig) error {
	if cfg == nil {
		return nil
	}
	if cfg.NumVfs < 0 {
		return fmt.Errorf("sriov.numVfs must be nonnegative")
	}
	if cfg.ResourceName != "" {
		if problems := k8svalidation.IsQualifiedName("nvidia.com/" + cfg.ResourceName); len(problems) != 0 {
			return fmt.Errorf("invalid sriov.resourceName: %s", strings.Join(problems, ", "))
		}
	}
	return ValidateSriovMTU(cfg)
}

// ValidateNetworkNamespaces checks the names used as manifest and file identities.
func ValidateNetworkNamespaces(names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("networkNamespaces must contain at least one namespace")
	}
	seen := map[string]bool{}
	for _, name := range names {
		if problems := k8svalidation.IsDNS1123Label(name); len(problems) != 0 {
			return fmt.Errorf("invalid networkNamespaces entry %q: %s", name, strings.Join(problems, ", "))
		}
		if seen[name] {
			return fmt.Errorf("duplicate networkNamespaces entry %q", name)
		}
		seen[name] = true
	}
	return nil
}

// ValidateSriovMTU accepts zero to omit a policy MTU and positive values to set it.
func ValidateSriovMTU(cfg *SriovConfig) error {
	if cfg == nil {
		return nil
	}
	if cfg.EthernetMtu < 0 {
		return fmt.Errorf("sriov.ethernetMtu must be non-negative, got %d", cfg.EthernetMtu)
	}
	if cfg.InfinibandMtu < 0 {
		return fmt.Errorf("sriov.infinibandMtu must be non-negative, got %d", cfg.InfinibandMtu)
	}
	return nil
}

type SpectrumXConfig struct {
	// OVSConfig overrides ovs-vswitchd other_config entries for RA2.4, RA3.1 and RA3.2.
	OVSConfig   map[string]string                   `yaml:"ovsConfig,omitempty"`
	Overlay     string                              `yaml:"overlay"` // "none"
	SinglePlane *SpectrumXInterfaceNamePrefixConfig `yaml:"singlePlane,omitempty"`
	HWPLB       *SpectrumXInterfaceNamePrefixConfig `yaml:"hwplb,omitempty"`
	SWPLB       *SpectrumXInterfaceNamePrefixConfig `yaml:"swplb,omitempty"`
}

// SpectrumXInterfaceNamePrefixConfig contains the device-name templates for
// one Spectrum-X multiplane mode family.
type SpectrumXInterfaceNamePrefixConfig struct {
	NetdevPrefix string `yaml:"netdevPrefix"`
	RdmaPrefix   string `yaml:"rdmaPrefix"`
}

// SpectrumXInterfaceNamePrefixes returns the RDMA and network-device naming
// templates from the Spectrum-X block selected by the multiplane mode.
// Missing blocks or fields inherit from the matching block in the embedded
// cluster-config.yaml defaults, so file-backed and programmatic configs follow the same
// defaults while explicit per-mode values remain authoritative.
//
// Hardware PLB exposes one RDMA bond per rail while retaining one network
// device per rail-plane. Software PLB exposes both device types per rail-plane.
// The none mode exposes one device of each type per rail.
func SpectrumXInterfaceNamePrefixes(settings *SpectrumXConfig, multiplaneMode string) (string, string) {
	defaults, err := defaultSpectrumXInterfaceNamePrefixes()
	if err != nil {
		return "", ""
	}

	var selected, selectedDefaults *SpectrumXInterfaceNamePrefixConfig

	switch multiplaneMode {
	case "hwplb":
		selectedDefaults = defaults.HWPLB
		if settings != nil {
			selected = settings.HWPLB
		}
	case "swplb":
		selectedDefaults = defaults.SWPLB
		if settings != nil {
			selected = settings.SWPLB
		}
	default:
		selectedDefaults = defaults.SinglePlane
		if settings != nil {
			selected = settings.SinglePlane
		}
	}

	if selectedDefaults == nil {
		return "", ""
	}

	rdmaPrefix := selectedDefaults.RdmaPrefix
	netdevPrefix := selectedDefaults.NetdevPrefix
	if selected != nil {
		if selected.RdmaPrefix != "" {
			rdmaPrefix = selected.RdmaPrefix
		}
		if selected.NetdevPrefix != "" {
			netdevPrefix = selected.NetdevPrefix
		}
	}
	return rdmaPrefix, netdevPrefix
}

func defaultSpectrumXInterfaceNamePrefixes() (*SpectrumXConfig, error) {
	spectrumXPrefixDefaultsOnce.Do(func() {
		var defaults struct {
			SpectrumX *SpectrumXConfig `yaml:"spectrumX"`
		}
		if err := yaml.Unmarshal(defaultConfigYAML, &defaults); err != nil {
			spectrumXPrefixDefaultsErr = fmt.Errorf("failed to parse embedded Spectrum-X prefix defaults: %w", err)
			return
		}
		if defaults.SpectrumX == nil {
			spectrumXPrefixDefaultsErr = fmt.Errorf("embedded default config is missing spectrumX")
			return
		}
		spectrumXPrefixDefaults = defaults.SpectrumX
	})
	return spectrumXPrefixDefaults, spectrumXPrefixDefaultsErr
}

type NicConfigurationOperatorConfig struct {
	DeployNicConfigurationTemplate bool   `yaml:"deployNicConfigurationTemplate"`
	DeployNicInterfaceNameTemplate bool   `yaml:"deployNicInterfaceNameTemplate"`
	RdmaPrefix                     string `yaml:"rdmaPrefix"`   // e.g., "rdma_r%rail_id%"
	NetdevPrefix                   string `yaml:"netdevPrefix"` // e.g., "eth_r%rail_id%"
	// UpdateFW gates the firmware-update path of the NIC Configuration
	// Operator. Today it only controls whether the `nicFirmwareStorage` PVC
	// block is emitted in NicClusterPolicy (needed for the operator to stage
	// firmware images before flashing). When false (default), the storage
	// block is omitted so no PVC / StorageClass dependency is introduced.
	UpdateFW bool `yaml:"updateFW,omitempty"`
}

const DefaultOCPInstallPlanApproval = "Automatic"

// OCPOperatorInstallConfig is the opt-in OLM install block. Manage=false (or a
// nil parent) keeps generate's output byte-for-byte identical to today.
type OCPOperatorInstallConfig struct {
	// DiscoveryError defers an optional identity inspection failure until managed generation.
	DiscoveryError string                    `yaml:"discoveryError,omitempty"`
	Manage         bool                      `yaml:"manage"`
	Operators      []OCPOperatorSubscription `yaml:"operators,omitempty"`
	OperatorGroups []OCPOperatorGroup        `yaml:"operatorGroups,omitempty"`
}

// OCPOperatorGroup is one namespace's OLM OperatorGroup. Discovery reuses an
// existing group's name and target namespaces so apply updates it instead of
// creating a second group, which OLM rejects as TooManyOperatorGroups.
type OCPOperatorGroup struct {
	Name             string   `yaml:"name"`
	Namespace        string   `yaml:"namespace"`
	TargetNamespaces []string `yaml:"targetNamespaces"`
	// RetainOnClean preserves an existing installation reused by discovery.
	RetainOnClean bool `yaml:"retainOnClean,omitempty"`
}

// UniqueNamespaces lists each operator namespace once; the Namespace artifacts
// are deduplicated so operators sharing a namespace emit it only once.
func (c *OCPOperatorInstallConfig) UniqueNamespaces() []string {
	seen := make(map[string]bool, len(c.Operators))
	var namespaces []string
	for _, op := range c.Operators {
		if op.Namespace == "" || seen[op.Namespace] {
			continue
		}
		seen[op.Namespace] = true
		namespaces = append(namespaces, op.Namespace)
	}
	return namespaces
}

// OCPOperatorSubscription is one operator's OLM install descriptor — enough to
// render its Namespace, OwnNamespace OperatorGroup, and Subscription offline.
type OCPOperatorSubscription struct {
	// Package is the OLM package selected by the Subscription's spec.name.
	Package string `yaml:"package"`
	// Name is the Subscription's metadata.name. Discovery reuses an existing
	// Subscription's name so apply updates it instead of creating a duplicate;
	// it defaults to Package otherwise.
	Name            string `yaml:"name,omitempty"`
	Namespace       string `yaml:"namespace"`
	Channel         string `yaml:"channel"`
	Source          string `yaml:"source"`
	SourceNamespace string `yaml:"sourceNamespace"`
	// InstallPlanApproval defaults to DefaultOCPInstallPlanApproval when empty.
	InstallPlanApproval string `yaml:"installPlanApproval,omitempty"`
	// RetainOnClean preserves an existing installation reused by discovery.
	RetainOnClean bool `yaml:"retainOnClean,omitempty"`
}

type HostdevConfig struct {
	ResourceName string `yaml:"resourceName"`
	NetworkName  string `yaml:"networkName"`
}

type RdmaSharedConfig struct {
	ResourceName string `yaml:"resourceName"`
	HcaMax       int    `yaml:"hcaMax"`
}

type IpoibConfig struct {
	NetworkName string `yaml:"networkName"`
}

type MacvlanConfig struct {
	NetworkName string `yaml:"networkName"`
}

type WorkloadConfig struct {
	Manifest string `yaml:"manifest,omitempty"`
}

const (
	ValidationModeQuick  = "quick"
	ValidationModeFull   = "full"
	ValidationModeStrict = "strict"

	ValidationCheckGateway   = "gateway"
	ValidationCheckICMP      = "icmp"
	ValidationCheckRPing     = "rping"
	ValidationCheckIBWriteBW = "ib_write_bw"

	DefaultValidationRPingIterations = 5
	DefaultValidationIBWriteSize     = 65536
	DefaultValidationIBWriteMinGbps  = 100
	DefaultGPUResourceType           = "nvidia.com/gpu"
)

// ValidationConfig controls `l8k validate` data-plane checks. Connectivity
// gates the example-DaemonSet matrix. Static manifest and version checks run
// when the deployment directory also contains their generated inputs. Checks
// selects the base families, while GPUDirect enables the DMA-BUF variant of
// ib_write_bw.
type ValidationConfig struct {
	Connectivity *bool                     `yaml:"connectivity,omitempty"`
	Mode         string                    `yaml:"mode,omitempty"`
	Checks       []string                  `yaml:"checks,omitempty"`
	RDMA         *ValidationRDMAConfig     `yaml:"rdma,omitempty"`
	GPUDirect    ValidationGPUDirectConfig `yaml:"gpuDirect"`
}

// ValidationGPUDirectConfig controls the CUDA DMA-BUF variant of the
// ib_write_bw matrix. Enabled is deliberately non-optional: discovery writes
// its decision to the generated config and users may override that value
// before generation or validation.
type ValidationGPUDirectConfig struct {
	Enabled         bool   `yaml:"enabled"`
	GPUResourceType string `yaml:"gpuResourceType"`
}

type ValidationRDMAConfig struct {
	RPingIterations         int      `yaml:"rpingIterations,omitempty"`
	IBWriteSize             int      `yaml:"ibWriteSize,omitempty"`
	IBWriteMinBandwidthGbps *float64 `yaml:"ibWriteMinBandwidthGbps,omitempty"`
}

func defaultBool(v bool) *bool {
	return &v
}

func defaultFloat64(v float64) *float64 {
	return &v
}

func DefaultValidationConfig() *ValidationConfig {
	return &ValidationConfig{
		Connectivity: defaultBool(true),
		Mode:         ValidationModeStrict,
		Checks:       []string{ValidationCheckGateway, ValidationCheckICMP, ValidationCheckRPing, ValidationCheckIBWriteBW},
		RDMA: &ValidationRDMAConfig{
			RPingIterations:         DefaultValidationRPingIterations,
			IBWriteSize:             DefaultValidationIBWriteSize,
			IBWriteMinBandwidthGbps: defaultFloat64(DefaultValidationIBWriteMinGbps),
		},
		GPUDirect: ValidationGPUDirectConfig{
			Enabled:         false,
			GPUResourceType: DefaultGPUResourceType,
		},
	}
}

func NormalizeValidationConfig(v *ValidationConfig) *ValidationConfig {
	return NormalizeValidationConfigWithPresence(v, nil)
}

// NormalizeValidationConfigWithPresence preserves explicit zero values so
// ValidateValidationConfig can report them instead of silently defaulting.
func NormalizeValidationConfigWithPresence(v *ValidationConfig, present PathSet) *ValidationConfig {
	if v == nil {
		return DefaultValidationConfig()
	}
	if v.Connectivity == nil && !present.Has("validation.connectivity") {
		v.Connectivity = defaultBool(true)
	}
	v.Mode = strings.TrimSpace(v.Mode)
	if v.Mode == "" && !present.Has("validation.mode") {
		v.Mode = ValidationModeStrict
	}
	if v.Checks == nil && !present.Has("validation.checks") {
		v.Checks = []string{ValidationCheckGateway, ValidationCheckICMP, ValidationCheckRPing, ValidationCheckIBWriteBW}
	} else {
		v.Checks = NormalizeValidationChecks(v.Checks)
	}
	if v.RDMA == nil {
		v.RDMA = &ValidationRDMAConfig{}
	}
	if v.RDMA.RPingIterations <= 0 && !present.Has("validation.rdma.rpingIterations") {
		v.RDMA.RPingIterations = DefaultValidationRPingIterations
	}
	if v.RDMA.IBWriteSize <= 0 && !present.Has("validation.rdma.ibWriteSize") {
		v.RDMA.IBWriteSize = DefaultValidationIBWriteSize
	}
	if v.RDMA.IBWriteMinBandwidthGbps == nil {
		v.RDMA.IBWriteMinBandwidthGbps = defaultFloat64(DefaultValidationIBWriteMinGbps)
	}
	v.GPUDirect.GPUResourceType = strings.TrimSpace(v.GPUDirect.GPUResourceType)
	if v.GPUDirect.GPUResourceType == "" && !present.Has("validation.gpuDirect.gpuResourceType") {
		v.GPUDirect.GPUResourceType = DefaultGPUResourceType
	}
	return v
}

func NormalizeValidationChecks(checks []string) []string {
	if checks == nil {
		return nil
	}
	out := make([]string, 0, len(checks))
	seen := map[string]bool{}
	for _, check := range checks {
		check = strings.TrimSpace(check)
		if check == "" || seen[check] {
			continue
		}
		seen[check] = true
		out = append(out, check)
	}
	return out
}

func ValidateValidationConfig(v *ValidationConfig) error {
	if v == nil {
		return nil
	}
	switch v.Mode {
	case ValidationModeQuick, ValidationModeFull, ValidationModeStrict:
	default:
		return fmt.Errorf("validation.mode must be one of: %s, %s, %s",
			ValidationModeQuick, ValidationModeFull, ValidationModeStrict)
	}
	if v.RDMA != nil && v.RDMA.IBWriteMinBandwidthGbps != nil && *v.RDMA.IBWriteMinBandwidthGbps < 0 {
		return fmt.Errorf("validation.rdma.ibWriteMinBandwidthGbps must be greater than or equal to 0")
	}
	if v.RDMA != nil && v.RDMA.RPingIterations <= 0 {
		return fmt.Errorf("validation.rdma.rpingIterations must be greater than 0")
	}
	if v.RDMA != nil && v.RDMA.IBWriteSize <= 0 {
		return fmt.Errorf("validation.rdma.ibWriteSize must be greater than 0")
	}
	resourceType := v.GPUDirect.GPUResourceType
	if !strings.Contains(resourceType, "/") {
		return fmt.Errorf("validation.gpuDirect.gpuResourceType must be a qualified extended resource name, got %q", resourceType)
	}
	if errs := k8svalidation.IsQualifiedName(resourceType); len(errs) > 0 {
		return fmt.Errorf("validation.gpuDirect.gpuResourceType %q is invalid: %s", resourceType, strings.Join(errs, "; "))
	}
	for _, check := range v.Checks {
		switch check {
		case ValidationCheckGateway, ValidationCheckICMP, ValidationCheckRPing, ValidationCheckIBWriteBW:
		default:
			return fmt.Errorf("validation.checks contains unsupported check %q (supported: %s, %s, %s, %s)",
				check, ValidationCheckGateway, ValidationCheckICMP, ValidationCheckRPing, ValidationCheckIBWriteBW)
		}
	}
	return nil
}

type Profile struct {
	Fabric     string `yaml:"fabric"`
	Deployment string `yaml:"deployment"`
	Multirail  bool   `yaml:"multirail"`
	// Routing controls whether generated secondary-network CRs chain the CNI
	// source-based routing meta-plugin. destination-based preserves the kernel's
	// normal destination route lookup. source-based adds the automatic sbr plugin
	// after IPAM/tuning so each pod source address selects its matching rail.
	Routing string `yaml:"routing,omitempty"`
	// IgnoreARP controls whether generated secondary-network CRs chain the tuning
	// meta-plugin to make ARP ownership interface-local. This prevents a pod rail
	// from answering ARP for an IP that belongs to another rail.
	IgnoreARP bool `yaml:"ignoreARP,omitempty"`
	// IgnoreARPSet records whether ignoreARP was present in the source YAML.
	// This lets config rewrites preserve an explicit `ignoreARP: false`.
	IgnoreARPSet bool `yaml:"-"`
	// MultirailSet records whether multirail was present in the source YAML.
	// It is transient so the public YAML shape stays unchanged. The resolver
	// needs this bit to distinguish an omitted value (eligible for the true
	// default) from an explicit `multirail: false` (which must be preserved).
	// Programmatic callers that need an explicit false can set both fields.
	MultirailSet bool              `yaml:"-"`
	SpectrumX    *ProfileSpectrumX `yaml:"spectrumX,omitempty"`
	// Nais selects the NAIS east-west profile (NVKE/DSX OS, Network Operator 27.1+).
	Nais *ProfileNais `yaml:"nais,omitempty"`
}

// UnmarshalYAML preserves whether the multirail key was present. A plain bool
// cannot otherwise distinguish an omitted value from an explicit false, which
// would make a discover -> save -> discover round trip change user intent.
func (p *Profile) UnmarshalYAML(unmarshal func(interface{}) error) error {
	var raw struct {
		Fabric     string            `yaml:"fabric"`
		Deployment string            `yaml:"deployment"`
		Multirail  *bool             `yaml:"multirail"`
		Routing    string            `yaml:"routing,omitempty"`
		IgnoreARP  *bool             `yaml:"ignoreARP,omitempty"`
		SpectrumX  *ProfileSpectrumX `yaml:"spectrumX,omitempty"`
		Nais       *ProfileNais      `yaml:"nais,omitempty"`
	}
	if err := unmarshal(&raw); err != nil {
		return err
	}

	*p = Profile{
		Fabric:     raw.Fabric,
		Deployment: raw.Deployment,
		Routing:    raw.Routing,
		SpectrumX:  raw.SpectrumX,
		Nais:       raw.Nais,
	}
	if raw.Multirail != nil {
		p.Multirail = *raw.Multirail
		p.MultirailSet = true
	}
	if raw.IgnoreARP != nil {
		p.IgnoreARP = *raw.IgnoreARP
		p.IgnoreARPSet = true
	}
	return nil
}

func (p Profile) MarshalYAML() (interface{}, error) {
	var raw struct {
		Fabric     string            `yaml:"fabric"`
		Deployment string            `yaml:"deployment"`
		Multirail  bool              `yaml:"multirail"`
		Routing    string            `yaml:"routing,omitempty"`
		IgnoreARP  *bool             `yaml:"ignoreARP,omitempty"`
		SpectrumX  *ProfileSpectrumX `yaml:"spectrumX,omitempty"`
		Nais       *ProfileNais      `yaml:"nais,omitempty"`
	}
	raw.Fabric = p.Fabric
	raw.Deployment = p.Deployment
	raw.Multirail = p.Multirail
	raw.Routing = p.Routing
	raw.SpectrumX = p.SpectrumX
	raw.Nais = p.Nais
	if p.IgnoreARP || p.IgnoreARPSet {
		ignoreARP := p.IgnoreARP
		raw.IgnoreARP = &ignoreARP
	}
	return raw, nil
}

type ProfileSpectrumX struct {
	Enable               bool   `yaml:"enable"`         // must be true for Spectrum-X profiles to match
	SPCXVersion          string `yaml:"spcxVersion"`    // RA2.1, RA2.2, RA2.3, RA2.4, RA3.1 or RA3.2
	MultiplaneMode       string `yaml:"multiplaneMode"` // none, swplb, hwplb
	NumberOfPlanes       int    `yaml:"numberOfPlanes"` // 1, 2, 4 or 8
	TopologyType         string `yaml:"topologyType,omitempty"`
	IPVersion            string `yaml:"ipVersion,omitempty"`
	HostFirstOctet       int    `yaml:"hostFirstOctet,omitempty"`
	IPv6SiteID           int    `yaml:"ipv6SiteID,omitempty"` // VR IPv6 site nibble, 0..15
	TopologyFile         string `yaml:"topologyFile,omitempty"`
	ResolvedTopologyFile string `yaml:"-"`
	UseDRA               bool   `yaml:"useDRA"`                  // enable DRA ResourceClaimTemplate-based workload allocation
	ConfigMapName        string `yaml:"configMapName,omitempty"` // inferred from full ConfigMap input; required for raw RA2.3 data
	Profile              string `yaml:"profile,omitempty"`       // legacy RA2.3 profile body or full doSPCX ConfigMap

	DMSPlanName   string            `yaml:"dmsPlanName,omitempty"`   // defaults to the blueprint ConfigMap name
	DMSProfile    string            `yaml:"dmsProfile,omitempty"`    // optional RA3.2 blueprint profile override
	DMSParameters map[string]string `yaml:"dmsParameters,omitempty"` // additional RA3.2 plan parameters
}

// SpectrumXGroupConfig combines derived platform metadata and explicit rail assignments.
type SpectrumXGroupConfig struct {
	PlatformType  string      `yaml:"platformType"`            // derived from MachineType/GPUType; recomputed during discovery and resolution
	SwPlaneByRail map[int]int `yaml:"swPlaneByRail,omitempty"` // doSPCX software-plane assignments keyed by existing east-west rail ID
	// InterfaceNames is derived from the selected mode, naming overrides and
	// platform. Discovery persists it; resolution refreshes it before rendering.
	InterfaceNames *SpectrumXInterfaceNamePrefixConfig `yaml:"interfaceNames,omitempty"`
}

type ClusterConfig struct {
	SpectrumX   *SpectrumXGroupConfig `yaml:"spectrumX,omitempty"`
	Identifier  string                `yaml:"identifier"`
	MachineType string                `yaml:"machineType,omitempty"`
	GPUType     string                `yaml:"gpuType,omitempty"`
	// LinkType is the fabric type discovered for the group's east-west PFs:
	// "Ethernet" or "InfiniBand". Set only when *every* east-west PF probe
	// returns a confirmed verdict (port ACTIVE + matching link_layer + for
	// IB, a non-zero sm_lid) and the verdicts agree. Otherwise omitted —
	// the discovery couldn't prove the cluster is using a specific fabric,
	// and downstream code should treat the field's absence as "unknown".
	LinkType string `yaml:"linkType,omitempty"`
	// NetplanManaged is true when discovery finds, on any worker in the
	// group, an NVIDIA PF whose current MAC is selected by a host netplan
	// match.macaddress stanza with a non-empty set-name. Such naming may
	// conflict with udev rules deployed by NIC Configuration Operator, so
	// generation is rejected when a NicInterfaceNameTemplate would configure
	// this group. A false value is confirmed only when
	// NetplanManagementUnknown is false.
	NetplanManaged bool `yaml:"netplanManaged"`
	// NetplanManagementUnknown is true when discovery could not verify netplan
	// management on every worker in this group. Generation warns but still emits
	// a NicInterfaceNameTemplate when the profile requires it. Omitted
	// values in existing configs retain their prior behavior.
	NetplanManagementUnknown bool `yaml:"netplanManagementUnknown,omitempty"`
	PresetApplied            bool `yaml:"presetApplied,omitempty"`
	// PresetDeviation lists discrepancies between the matched preset and
	// the cluster's actually-discovered hardware. When non-empty, the
	// preset was applied (so rail/NUMA topology fields are populated) but
	// the cluster differs from the certified configuration. l8k re-warns
	// every time the config is loaded.
	PresetDeviation       []PresetDeviationEntry `yaml:"presetDeviation,omitempty"`
	Capabilities          *ClusterCapabilities   `yaml:"capabilities"`
	PFs                   []PFConfig             `yaml:"pfs"`
	WorkerNodes           []string               `yaml:"workerNodes"`
	NodeSelector          map[string]string      `yaml:"nodeSelector,omitempty"`
	ThirdPartyRDMAModules []string               `yaml:"thirdPartyRDMAModules,omitempty"`
	StorageModules        []string               `yaml:"storageModules,omitempty"`
	RailPciAddresses      [][]string             `yaml:"-"` // Transient: per-rail merged PCI addresses (not serialized)
	// MergedIdentifier is the bucket-level identifier shared by all source
	// groups that merge together by (gpuType, railCount). Used in templates
	// for shared-resource references (resourceName, networkName, poolName,
	// cidrPoolRef) so per-source NodePolicies under Mode B all register the
	// same kubelet resource. In Mode A this equals Identifier; in Mode B's
	// per-source render units it differs.
	MergedIdentifier string `yaml:"-"`
	// SourceMachineLabels lists the generated identifier/machine-label values
	// of every source group represented by the merged bucket. Populated only
	// when this is a merged render group and the filtered set is a strict subset
	// of its (gpuType, railCount) bucket; Scope-Aggregate templates use it to emit a
	// `matchExpressions In: [...]` selector. Empty in Mode A and for
	// per-source render units.
	SourceMachineLabels []string `yaml:"-"`
}

// PresetDeviationEntry records a single field-level discrepancy between a
// preset and the cluster's actually-discovered hardware. Field is one of
// "pciAddress", "deviceID", or "pfCount".
type PresetDeviationEntry struct {
	Field    string `yaml:"field"`
	Expected string `yaml:"expected,omitempty"`
	Got      string `yaml:"got,omitempty"`
	Detail   string `yaml:"detail,omitempty"`
}

type ClusterCapabilities struct {
	Nodes *NodesCapabilities `yaml:"nodes"`
}

type NodesCapabilities struct {
	Sriov bool `yaml:"sriov"`
	Rdma  bool `yaml:"rdma"`
	Ib    bool `yaml:"ib"`
}

type PFConfig struct {
	DeviceID         string `yaml:"deviceID"`
	RdmaDevice       string `yaml:"rdmaDevice"`
	PciAddress       string `yaml:"pciAddress"`
	NetworkInterface string `yaml:"networkInterface"`
	Traffic          string `yaml:"traffic"`
	Rail             *int   `yaml:"rail,omitempty"`
	PSID             string `yaml:"psid,omitempty"`
	PartNumber       string `yaml:"partNumber,omitempty"`
	// Model is the human-readable NIC model/description string read from the
	// device VPD (e.g. "Nvidia ConnectX-7 NDR200/HDR QSFP112 2-port PCIe Gen5
	// x16 InfiniBand Adapter"). Populated during discovery from
	// NicDevice.Status.ModelName. It records why the rail-collapse decision was
	// made (a "2-port"/"Dual-port" model keeps one rail per port; anything else
	// collapses to one rail per NIC) and is empty when the daemon couldn't read
	// VPD.
	Model string `yaml:"model,omitempty"`
	// Topology fields (populated from presets when available)
	NumaNode               *int   `yaml:"numaNode,omitempty"`
	ConnectedGPU           string `yaml:"connectedGPU,omitempty"`
	ConnectedGPUPCIAddress string `yaml:"connectedGPUPCIAddress,omitempty"`
	GPUProximity           string `yaml:"gpuProximity,omitempty"`
}

// AggregateCapabilities computes the union of capabilities across all cluster config groups.
// If any group has a capability, the aggregate has it.
func AggregateCapabilities(groups []ClusterConfig) *ClusterCapabilities {
	result := &ClusterCapabilities{Nodes: &NodesCapabilities{}}
	for _, g := range groups {
		if g.Capabilities != nil && g.Capabilities.Nodes != nil {
			result.Nodes.Sriov = result.Nodes.Sriov || g.Capabilities.Nodes.Sriov
			result.Nodes.Rdma = result.Nodes.Rdma || g.Capabilities.Nodes.Rdma
			result.Nodes.Ib = result.Nodes.Ib || g.Capabilities.Nodes.Ib
		}
	}
	return result
}

// LoadFullConfig loads and parses the cluster configuration from the specified
// path. When configPath is empty, returns the embedded default configuration
// — the library-mode entry point that lets a caller produce a working
// LaunchKitConfig without any filesystem layout on the host. A non-empty path
// that does not exist remains an error (a typo'd --user-config should NOT
// silently fall back to defaults).
func LoadFullConfig(configPath string, logger logr.Logger) (*LaunchKitConfig, error) {
	cfg, _, err := LoadFullConfigWithSource(configPath, logger)
	return cfg, err
}

// LoadFullConfigWithSource loads and normalizes the same configuration as
// LoadFullConfig and also returns the exact YAML bytes that were parsed. The
// source snapshot lets in-place writers preserve comments without reading the
// file a second time.
func LoadFullConfigWithSource(configPath string, logger logr.Logger) (*LaunchKitConfig, []byte, error) {
	if configPath == "" {
		logger.Info("Loading embedded cluster-config defaults (no path provided)")
		cfg, err := DefaultLaunchKitConfig()
		if err != nil {
			return nil, nil, err
		}
		// emitPresetDeviationWarnings is a no-op for defaults (no
		// ClusterConfig entries yet) but kept for shape parity.
		emitPresetDeviationWarnings(cfg, logger)
		return cfg, DefaultConfigYAML(), nil
	}

	input, err := LoadInput(configPath, logger)
	if err != nil {
		return nil, nil, err
	}
	config := input.Config
	if err := config.recordFlavorNamespacePresence(input.SourceYAML); err != nil {
		return nil, nil, fmt.Errorf("inspect namespace fields in %s: %w", configPath, err)
	}
	if err := ApplyFlavorDefaults(config); err != nil {
		return nil, nil, fmt.Errorf("invalid flavor in %s: %w", configPath, err)
	}
	if config.Profile != nil && config.Profile.SpectrumX != nil {
		if err := NormalizeSpectrumXProfileConfig(config.Profile.SpectrumX); err != nil {
			return nil, nil, fmt.Errorf("invalid spectrum-x profile config in %s: %w", configPath, err)
		}
	}
	if config.Profile != nil {
		NormalizeNaisProfileConfig(config.Profile.Nais)
	}
	if err := NormalizeMaintenance(config); err != nil {
		return nil, nil, fmt.Errorf("invalid maintenance config in %s: %w", configPath, err)
	}
	if err := validateDOCADriverConfig(config.DOCADriver); err != nil {
		return nil, nil, fmt.Errorf("invalid docaDriver config in %s: %w", configPath, err)
	}

	if config.NetworkOperator != nil {
		logger.Info("Cluster configuration loaded successfully",
			"networkOperatorVersion", config.NetworkOperator.Version,
			"namespace", config.NetworkOperator.Namespace)
	} else {
		logger.Info("Cluster configuration loaded successfully")
	}

	if err := ValidateClusterNetworkConfig(config.Cluster); err != nil {
		return nil, nil, fmt.Errorf("invalid cluster network config in %s: %w", configPath, err)
	}
	ApplyNvIpamDefaults(config)
	if err := validateNvIpam(config.NvIpam); err != nil {
		return nil, nil, fmt.Errorf("invalid nvIpam config in %s: %w", configPath, err)
	}
	config.Validation = NormalizeValidationConfig(config.Validation)
	if err := ValidateValidationConfig(config.Validation); err != nil {
		return nil, nil, fmt.Errorf("invalid validation config in %s: %w", configPath, err)
	}

	// Finalize exclusions for explicitly-listed (manual) subnets. Auto-generated
	// subnets are finalized in the render path after GenerateSubnets. Config
	// write-back restores the source nvIpam form, so exclusions are applied once
	// per load without accumulating in the file.
	if config.NvIpam != nil && len(config.NvIpam.Subnets) > 0 {
		if err := ApplyReservedExclusions(
			config.NvIpam.Subnets, config.NvIpam.ReserveFirstIPs, config.NvIpam.ReserveLastIPs); err != nil {
			return nil, nil, fmt.Errorf("invalid nvIpam config in %s: %w", configPath, err)
		}
	}

	emitPresetDeviationWarnings(config, logger)

	return config, input.SourceYAML, nil
}

// emitPresetDeviationWarnings logs a warning for every group whose config
// records preset deviations. Designed to fire on every load — operators
// running against hardware that differs from the matched preset are
// reminded each run.
func emitPresetDeviationWarnings(cfg *LaunchKitConfig, logger logr.Logger) {
	for _, g := range cfg.ClusterConfig {
		if len(g.PresetDeviation) == 0 {
			continue
		}
		logger.Info(
			"WARNING: cluster differs from the matched preset — manifests are still produced, but the deployment is not certified",
			"group", g.Identifier,
			"machineType", g.MachineType,
			"gpuType", g.GPUType,
			"deviationCount", len(g.PresetDeviation),
		)
		for _, d := range g.PresetDeviation {
			logger.Info("  preset deviation",
				"group", g.Identifier,
				"field", d.Field,
				"expected", d.Expected,
				"got", d.Got,
				"detail", d.Detail,
			)
		}
	}
}

// ValidateClusterConfig validates that essential fields are present in the cluster config
func ValidateClusterConfig(config *LaunchKitConfig, profile string) error {
	// Public callers may construct a config directly instead of using
	// LoadFullConfig. Normalize again here so validation covers both paths.
	if err := NormalizeMaintenance(config); err != nil {
		return err
	}
	if err := validateDOCADriverConfig(config.DOCADriver); err != nil {
		return err
	}

	if config.NetworkOperator.Repository == "" {
		return fmt.Errorf("networkOperator.repository is required")
	}

	if config.NetworkOperator.ComponentVersion == "" {
		return fmt.Errorf("networkOperator.componentVersion is required")
	}

	if config.NetworkOperator.Namespace == "" {
		return fmt.Errorf("networkOperator.namespace is required")
	}

	if err := ValidateClusterConfigIdentifiers(config.ClusterConfig); err != nil {
		return err
	}

	// Validate Spectrum-X specific requirements
	if config.Profile != nil && config.Profile.SpectrumX != nil && config.SpectrumX != nil {
		if err := validateSpectrumXTemplates(config); err != nil {
			return err
		}
	}

	// Validate profile-specific requirements based on the selected profile
	if profile == "host-device-rdma" || profile == "hostdevice" {
		if config.Hostdev.ResourceName == "" {
			return fmt.Errorf("hostdev.resourceName is required for hostdevice profiles")
		}
		if config.Hostdev.NetworkName == "" {
			return fmt.Errorf("hostdev.networkName is required for hostdevice profiles")
		}
	}

	if profile == "sriov-rdma" || profile == "sriov-ib-rdma" {
		if config.Sriov.ResourceName == "" {
			return fmt.Errorf("sriov.resourceName is required for SR-IOV profiles")
		}
		if config.Sriov.NetworkName == "" {
			return fmt.Errorf("sriov.networkName is required for SR-IOV profiles")
		}
	}

	return nil
}

// ValidateClusterConfigIdentifiers rejects clusterConfig groups that share an
// identifier. Each group's identifier keys the CRs and the per-source rendered
// files (e.g. NicInterfaceNameTemplate is ScopePerSource and its filename is
// derived from the identifier). Two groups with the same identifier silently
// collide on write and only the last group survives, so its NICs are the only
// ones configured. See https://github.com/NVIDIA/k8s-launch-kit/issues/234.
func ValidateClusterConfigIdentifiers(groups []ClusterConfig) error {
	seen := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		id := strings.TrimSpace(g.Identifier)
		if _, dup := seen[id]; dup {
			return fmt.Errorf("clusterConfig has duplicate identifier %q; each group must have a unique identifier", id)
		}
		seen[id] = struct{}{}
	}
	return nil
}

func validateDOCADriverConfig(driver *DOCADriverConfig) error {
	if driver == nil {
		return nil
	}
	for i, env := range driver.Env {
		if env.Name == "" {
			return fmt.Errorf("docaDriver.env[%d].name is required", i)
		}
		if problems := k8svalidation.IsEnvVarName(env.Name); len(problems) > 0 {
			return fmt.Errorf("docaDriver.env[%d].name %q is invalid: %s", i, env.Name, strings.Join(problems, "; "))
		}
	}
	return nil
}

// SupportedSPCXVersions lists the Spectrum-X RA versions for which l8k can
// emit non-`none` multiplane configurations. Release compatibility and defaults
// are defined by the shared SPC-X release policy. Order is preserved in errors.
var SupportedSPCXVersions = []string{"RA2.1", "RA2.2", "RA2.3", "RA2.4", "RA3.1", "RA3.2"}

// SupportedMultiplaneModes lists the Spectrum-X multiplane modes the CLI
// accepts. `none` collapses to one plane; `swplb` and `hwplb` require
// numberOfPlanes > 1.
var SupportedMultiplaneModes = []string{"none", "swplb", "hwplb"}

// SupportedNumberOfPlanes lists the values numberOfPlanes can take.
var SupportedNumberOfPlanes = []int{1, 2, 4, 8}

var SupportedSpectrumXTopologyTypes = []string{SpectrumXTopology2Tier, SpectrumXTopology3Tier}

var SupportedSpectrumXIPVersions = []string{SpectrumXIPVersionIPv4, SpectrumXIPVersionIPv6}

// validateSpectrumXTemplates validates that Spectrum-X templates have required placeholders
func validateSpectrumXTemplates(config *LaunchKitConfig) error {
	mode := config.Profile.SpectrumX.MultiplaneMode
	rdmaPrefix, netdevPrefix := SpectrumXInterfaceNamePrefixes(config.SpectrumX, mode)
	prefixSection := "singlePlane"
	switch mode {
	case "hwplb":
		prefixSection = "hwplb"
	case "swplb":
		prefixSection = "swplb"
	}

	if netdevPrefix == "" {
		return fmt.Errorf("spectrumX.%s.netdevPrefix must not be empty", prefixSection)
	}
	if rdmaPrefix == "" {
		return fmt.Errorf("spectrumX.%s.rdmaPrefix must not be empty", prefixSection)
	}

	// Non-`none` multiplane modes (swplb, hwplb) require a supported
	// RA version.
	if mode != "none" && mode != "" {
		got := config.Profile.SpectrumX.SPCXVersion
		supported := false
		for _, v := range SupportedSPCXVersions {
			if got == v {
				supported = true
				break
			}
		}
		if !supported {
			return fmt.Errorf("multiplane mode %s requires spcxVersion in %v, got %q",
				mode, SupportedSPCXVersions, got)
		}
	}

	isMultiplane := config.Profile.SpectrumX.NumberOfPlanes > 1
	isMultirail := config.Profile.Multirail

	// Check netdevPrefix (accept both %plane%/%rail% and %plane_id%/%rail_id%)
	hasPlaneInNetdev := containsPlaceholder(netdevPrefix, "%plane%") || containsPlaceholder(netdevPrefix, "%plane_id%")
	hasRailInNetdev := containsPlaceholder(netdevPrefix, "%rail%") || containsPlaceholder(netdevPrefix, "%rail_id%")

	if isMultiplane && !hasPlaneInNetdev {
		return fmt.Errorf("spectrumX.%s.netdevPrefix must contain %%plane_id%% placeholder when numberOfPlanes > 1 (multiplane mode)", prefixSection)
	}

	if isMultirail && !hasRailInNetdev {
		return fmt.Errorf("spectrumX.%s.netdevPrefix must contain %%rail_id%% placeholder when multirail is enabled", prefixSection)
	}

	// SWPLB exposes one RDMA device per plane. HWPLB exposes a single RDMA
	// bond per rail, so its correct prefix intentionally has no plane
	// placeholder even when numberOfPlanes > 1.
	hasPlaneInRdma := containsPlaceholder(rdmaPrefix, "%plane%") || containsPlaceholder(rdmaPrefix, "%plane_id%")
	hasRailInRdma := containsPlaceholder(rdmaPrefix, "%rail%") || containsPlaceholder(rdmaPrefix, "%rail_id%")

	if isMultiplane && mode == "swplb" && !hasPlaneInRdma {
		return fmt.Errorf("spectrumX.%s.rdmaPrefix must contain %%plane_id%% placeholder when multiplaneMode is swplb", prefixSection)
	}

	if isMultirail && !hasRailInRdma {
		return fmt.Errorf("spectrumX.%s.rdmaPrefix must contain %%rail_id%% placeholder when multirail is enabled", prefixSection)
	}

	return nil
}

// containsPlaceholder checks if a string contains a specific placeholder
func containsPlaceholder(s, placeholder string) bool {
	return len(s) > 0 && len(placeholder) > 0 &&
		len(s) >= len(placeholder) &&
		strings.Contains(s, placeholder)
}

// GenerateSubnets creates a list of subnet configurations by incrementing from a
// starting network address. Each subsequent subnet is offset by `offset` subnet-sized
// blocks. The gateway for each subnet is the first usable address (network + 1).
func GenerateSubnets(startingSubnet string, mask, offset, count int) ([]NvIpamSubnetConfig, error) {
	return GenerateSubnetsWithGateway(startingSubnet, mask, offset, count, DefaultNvIpamStartingGateway)
}

// GenerateSubnetsWithGateway creates subnet configurations with the gateway at
// startingGateway addresses above each network address. offset controls spacing
// between subnets; startingGateway must select a usable host within each subnet.
func GenerateSubnetsWithGateway(startingSubnet string, mask, offset, count, startingGateway int) ([]NvIpamSubnetConfig, error) {
	if count < 1 {
		return nil, fmt.Errorf("subnet count must be >= 1, got %d", count)
	}
	if mask < 1 || mask > 30 {
		return nil, fmt.Errorf("mask must be between 1 and 30, got %d", mask)
	}
	if offset < 1 {
		return nil, fmt.Errorf("offset must be >= 1, got %d", offset)
	}

	ip := net.ParseIP(startingSubnet)
	if ip == nil {
		return nil, fmt.Errorf("invalid starting subnet IP: %q", startingSubnet)
	}
	ip4 := ip.To4()
	if ip4 == nil {
		return nil, fmt.Errorf("starting subnet must be an IPv4 address, got %q", startingSubnet)
	}

	baseIP := binary.BigEndian.Uint32(ip4)
	blockSize := uint32(1) << uint(32-mask)
	hostMask := blockSize - 1
	if err := validateStartingGateway(startingGateway, mask); err != nil {
		return nil, err
	}

	// Verify the starting address is properly aligned (host bits must be zero)
	if baseIP&hostMask != 0 {
		return nil, fmt.Errorf("starting subnet %s is not aligned for /%d (host bits are not zero)", startingSubnet, mask)
	}

	// Check that the last subnet won't overflow the IPv4 address space
	maxSteps := (uint64(math.MaxUint32) - uint64(baseIP)) / uint64(blockSize)
	if uint64(count-1) > maxSteps/uint64(offset) {
		return nil, fmt.Errorf("subnet generation would overflow IPv4 address space: starting %s/%d, offset %d, count %d",
			startingSubnet, mask, offset, count)
	}

	subnets := make([]NvIpamSubnetConfig, count)
	for i := 0; i < count; i++ {
		networkAddr := uint32(uint64(baseIP) + uint64(i)*uint64(offset)*uint64(blockSize))
		subnetIP := make(net.IP, 4)
		binary.BigEndian.PutUint32(subnetIP, networkAddr)
		gatewayIP := make(net.IP, 4)
		binary.BigEndian.PutUint32(gatewayIP, networkAddr+uint32(startingGateway))

		subnets[i] = NvIpamSubnetConfig{
			Subnet:  fmt.Sprintf("%s/%d", subnetIP.String(), mask),
			Gateway: gatewayIP.String(),
		}
	}

	return subnets, nil
}

// validateStartingGateway requires a usable host offset for a valid IPv4 mask.
func validateStartingGateway(startingGateway, mask int) error {
	broadcastOffset := uint64(1)<<uint(32-mask) - 1
	if startingGateway < 1 || uint64(startingGateway) >= broadcastOffset {
		return fmt.Errorf("nvIpam.startingGateway must be between 1 and %d for /%d, got %d",
			broadcastOffset-1, mask, startingGateway)
	}
	return nil
}

// uint32ToIP renders a big-endian uint32 as a dotted-quad IPv4 string.
func uint32ToIP(v uint32) string {
	ip := make(net.IP, 4)
	binary.BigEndian.PutUint32(ip, v)
	return ip.String()
}

// reservedExclusions computes the low/high reserved IP ranges for a subnet CIDR.
// reserveFirst host addresses from the network address upward and reserveLast
// from the broadcast address downward are returned as inclusive ranges. Returns
// nil when both counts are <= 0.
func reservedExclusions(subnetCIDR string, reserveFirst, reserveLast int) ([]NvIpamExclusion, error) {
	if reserveFirst <= 0 && reserveLast <= 0 {
		return nil, nil
	}

	_, ipnet, err := net.ParseCIDR(subnetCIDR)
	if err != nil {
		return nil, fmt.Errorf("invalid subnet %q: %w", subnetCIDR, err)
	}
	ip4 := ipnet.IP.To4()
	if ip4 == nil {
		return nil, fmt.Errorf("subnet %q must be IPv4", subnetCIDR)
	}

	network := binary.BigEndian.Uint32(ip4)
	ones, bits := ipnet.Mask.Size()
	blockSize := uint32(1) << uint(bits-ones)
	broadcast := network + blockSize - 1

	if uint64(reserveFirst)+uint64(reserveLast) >= uint64(blockSize) {
		return nil, fmt.Errorf(
			"reserveFirstIPs (%d) + reserveLastIPs (%d) leaves no usable addresses in %s (block size %d)",
			reserveFirst, reserveLast, subnetCIDR, blockSize)
	}

	var out []NvIpamExclusion
	if reserveFirst > 0 {
		out = append(out, NvIpamExclusion{
			StartIP: uint32ToIP(network),
			EndIP:   uint32ToIP(network + uint32(reserveFirst) - 1),
		})
	}
	if reserveLast > 0 {
		out = append(out, NvIpamExclusion{
			StartIP: uint32ToIP(broadcast - uint32(reserveLast) + 1),
			EndIP:   uint32ToIP(broadcast),
		})
	}
	return out, nil
}

// ApplyReservedExclusions finalizes each subnet's Exclusions list by prepending
// the computed reserve ranges (ReserveFirstIPs/ReserveLastIPs) to any explicit
// exclusions already present. It is a no-op when both reserve counts are <= 0.
// Call exactly once per subnet slice (slices built by GenerateSubnets are fresh
// per render path; manual subnets are finalized once at load time).
func ApplyReservedExclusions(subnets []NvIpamSubnetConfig, reserveFirst, reserveLast int) error {
	if reserveFirst <= 0 && reserveLast <= 0 {
		return nil
	}
	for i := range subnets {
		reserved, err := reservedExclusions(subnets[i].Subnet, reserveFirst, reserveLast)
		if err != nil {
			return err
		}
		if len(reserved) > 0 {
			subnets[i].Exclusions = append(reserved, subnets[i].Exclusions...)
		}
	}
	return nil
}

// ApplyNvIpamDefaults applies defaults to a programmatically constructed
// nvIpam configuration that has no YAML presence information.
func ApplyNvIpamDefaults(cfg *LaunchKitConfig) {
	ApplyNvIpamDefaultsWithPresence(cfg, nil)
}

// ApplyNvIpamDefaultsWithPresence does not reinterpret an explicit zero as an
// omission; validation owns the meaning of explicitly supplied values.
func ApplyNvIpamDefaultsWithPresence(cfg *LaunchKitConfig, present PathSet) {
	if cfg == nil || cfg.NvIpam == nil {
		return
	}
	if cfg.NvIpam.StartingGateway == 0 && !present.Has("nvIpam.startingGateway") {
		cfg.NvIpam.StartingGateway = DefaultNvIpamStartingGateway
	}
	if cfg.NvIpam.PerNodeBlockSize == 0 && !present.Has("nvIpam.perNodeBlockSize") {
		cfg.NvIpam.PerNodeBlockSize = DefaultNvIpamPerNodeBlockSize
	}
}

// ValidateNvIpamStartingGateway validates the configured host offset without
// interpreting an omitted zero value as an explicit network-address request.
// Manual subnet entries retain their own gateways and ignore automatic bounds.
func ValidateNvIpamStartingGateway(nv *NvIpamConfig, present PathSet) error {
	if nv == nil {
		return nil
	}
	if nv.StartingGateway < 0 || (nv.StartingGateway == 0 && present.Has("nvIpam.startingGateway")) {
		return fmt.Errorf("nvIpam.startingGateway must be > 0, got %d", nv.StartingGateway)
	}
	if len(nv.Subnets) == 0 && nv.StartingSubnet != "" && nv.Mask >= 1 && nv.Mask <= 30 && nv.StartingGateway > 0 {
		return validateStartingGateway(nv.StartingGateway, nv.Mask)
	}
	return nil
}

// validateNvIpam checks the nvIpam settings before any rendering. It validates
// the block size, reserve counts, and any explicit per-subnet exclusion ranges.
func validateNvIpam(nv *NvIpamConfig) error {
	if nv == nil {
		return nil
	}
	if nv.PerNodeBlockSize < 0 {
		return fmt.Errorf("nvIpam.perNodeBlockSize must be >= 0, got %d", nv.PerNodeBlockSize)
	}
	if nv.ReserveFirstIPs < 0 {
		return fmt.Errorf("nvIpam.reserveFirstIPs must be >= 0, got %d", nv.ReserveFirstIPs)
	}
	if nv.ReserveLastIPs < 0 {
		return fmt.Errorf("nvIpam.reserveLastIPs must be >= 0, got %d", nv.ReserveLastIPs)
	}

	// For auto-generated subnets there are no entries to iterate at load time,
	// so verify the reserve counts are feasible against the configured mask up
	// front rather than failing mid-render.
	if len(nv.Subnets) == 0 && nv.StartingSubnet != "" && nv.Mask > 0 &&
		(nv.ReserveFirstIPs > 0 || nv.ReserveLastIPs > 0) {
		cidr := fmt.Sprintf("%s/%d", nv.StartingSubnet, nv.Mask)
		if _, err := reservedExclusions(cidr, nv.ReserveFirstIPs, nv.ReserveLastIPs); err != nil {
			return err
		}
	}

	for _, s := range nv.Subnets {
		var ipnet *net.IPNet
		if s.Subnet != "" {
			var err error
			if _, ipnet, err = net.ParseCIDR(s.Subnet); err != nil {
				return fmt.Errorf("nvIpam subnet %q is not valid CIDR: %w", s.Subnet, err)
			}
		}
		// Reserve counts must leave usable addresses in each manual subnet.
		if ipnet != nil && (nv.ReserveFirstIPs > 0 || nv.ReserveLastIPs > 0) {
			if _, err := reservedExclusions(s.Subnet, nv.ReserveFirstIPs, nv.ReserveLastIPs); err != nil {
				return err
			}
		}
		for _, ex := range s.Exclusions {
			start := net.ParseIP(ex.StartIP)
			end := net.ParseIP(ex.EndIP)
			if start == nil || start.To4() == nil {
				return fmt.Errorf("nvIpam exclusion has invalid IPv4 startIP %q", ex.StartIP)
			}
			if end == nil || end.To4() == nil {
				return fmt.Errorf("nvIpam exclusion has invalid IPv4 endIP %q", ex.EndIP)
			}
			if binary.BigEndian.Uint32(start.To4()) > binary.BigEndian.Uint32(end.To4()) {
				return fmt.Errorf("nvIpam exclusion startIP %q must be <= endIP %q", ex.StartIP, ex.EndIP)
			}
			// Explicit ranges must fall within their own subnet, else NV-IPAM
			// rejects the IPPool at apply time — surface it at config load.
			if ipnet != nil && (!ipnet.Contains(start) || !ipnet.Contains(end)) {
				return fmt.Errorf("nvIpam exclusion %s-%s is outside subnet %s", ex.StartIP, ex.EndIP, s.Subnet)
			}
		}
	}
	return nil
}
