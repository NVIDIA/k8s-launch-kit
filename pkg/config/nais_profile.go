// Copyright 2026 NVIDIA CORPORATION & AFFILIATES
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
	"fmt"
	"regexp"
	"strings"
)

const (
	// NaisModeFull renders the host east-west VF/resource-pool policies
	// (NetOp owns them) together with the localnet CUDNs.
	NaisModeFull = "full"
	// NaisModeCUDNOnly renders only the localnet CUDNs. VF creation and the
	// SR-IOV device plugin pools stay owned by NAIS.
	NaisModeCUDNOnly = "cudn-only"

	// NaisDefaultResourcePrefix is the Kubernetes extended-resource domain
	// advertised by the NVIDIA SR-IOV device plugin.
	NaisDefaultResourcePrefix = "nvidia.com"

	// MinNetworkOperatorReleaseForNais is the first Network Operator release
	// that supports the NAIS east-west profile.
	MinNetworkOperatorReleaseForNais = "27.1"
)

// SupportedNaisModes lists the accepted values of profile.nais.mode.
var SupportedNaisModes = []string{NaisModeFull, NaisModeCUDNOnly}

var (
	naisRailNameRE     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	naisResourceNameRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_.-]{0,61}[A-Za-z0-9])?$`)
	naisPrefixRE       = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)
	naisPciAddressRE   = regexp.MustCompile(`^[0-9a-fA-F]{4}:[0-9a-fA-F]{2}:[0-9a-fA-F]{2}\.[0-7]$`)
)

// ProfileNais selects the NAIS east-west profile. NAIS owns the primary
// network (OVN-Kubernetes on the DPU); this profile configures the secondary
// east-west rails that attach host VFs through localnet
// ClusterUserDefinedNetworks.
type ProfileNais struct {
	// Enable must be true for the NAIS profile to match.
	Enable bool `yaml:"enable"`
	// Mode is "full" (default) or "cudn-only".
	Mode string `yaml:"mode,omitempty"`
	// ResourcePrefix is the device-plugin resource domain. Defaults to nvidia.com.
	ResourcePrefix string `yaml:"resourcePrefix,omitempty"`
	// NamespaceSelector selects the namespaces that receive the rail
	// networks (matchLabels). When empty, the rails target networkNamespaces.
	NamespaceSelector map[string]string `yaml:"namespaceSelector,omitempty"`
	// Rails is the validated, site-wide rail-to-NIC mapping. It is an explicit
	// input: rail identities are fixed by cabling and are never guessed.
	Rails []NaisRail `yaml:"rails,omitempty"`
}

// NaisRail describes one east-west rail/plane (for example r0p0).
type NaisRail struct {
	// Name is the logical rail name, e.g. r0p0. It names the CUDN and, by
	// default, the OVN physical network and the resource pool.
	Name string `yaml:"name"`
	// PhysicalNetworkName must match the DPU OVN bridge mapping for this
	// rail. Defaults to Name.
	PhysicalNetworkName string `yaml:"physicalNetworkName,omitempty"`
	// ResourceName is the device-plugin pool name without the domain prefix.
	// Defaults to asap2_<name>_vf.
	ResourceName string `yaml:"resourceName,omitempty"`
	// NetworkInterface is the host PF netdev name (full mode). Mutually
	// exclusive with PciAddress.
	NetworkInterface string `yaml:"networkInterface,omitempty"`
	// PciAddress is the host PF PCI address (full mode). Mutually exclusive
	// with NetworkInterface.
	PciAddress string `yaml:"pciAddress,omitempty"`
}

// EffectiveMode returns the configured mode or the default.
func (n *ProfileNais) EffectiveMode() string {
	if n == nil || n.Mode == "" {
		return NaisModeFull
	}
	return n.Mode
}

// NaisEnabled reports whether the NAIS profile is selected.
func NaisEnabled(cfg *LaunchKitConfig) bool {
	return cfg != nil && cfg.Profile != nil && cfg.Profile.Nais != nil && cfg.Profile.Nais.Enable
}

// DefaultNaisResourceName is the default pool name for a rail.
func DefaultNaisResourceName(rail string) string {
	return "asap2_" + rail + "_vf"
}

// NormalizeNaisProfileConfig fills omitted NAIS defaults in place. It never
// rewrites explicit values; validation of those is ValidateNaisProfile's job.
func NormalizeNaisProfileConfig(nais *ProfileNais) {
	// A disabled block is left untouched so that an empty `nais: {enable: false}`
	// is not mistaken for user-supplied NAIS settings by the inverse cohort check.
	if nais == nil || !nais.Enable {
		return
	}
	if nais.Mode == "" {
		nais.Mode = NaisModeFull
	}
	if nais.ResourcePrefix == "" {
		nais.ResourcePrefix = NaisDefaultResourcePrefix
	}
	for i := range nais.Rails {
		rail := &nais.Rails[i]
		if rail.Name == "" {
			continue
		}
		if rail.PhysicalNetworkName == "" {
			rail.PhysicalNetworkName = rail.Name
		}
		if rail.ResourceName == "" {
			rail.ResourceName = DefaultNaisResourceName(rail.Name)
		}
	}
}

// ValidateNaisProfile validates the resolved NAIS profile block. It returns
// the first violation with an actionable message.
func ValidateNaisProfile(nais *ProfileNais) error {
	if nais == nil || !nais.Enable {
		return nil
	}
	switch nais.EffectiveMode() {
	case NaisModeFull, NaisModeCUDNOnly:
	default:
		return fmt.Errorf("profile.nais.mode %q is invalid; supported: %v", nais.Mode, SupportedNaisModes)
	}
	if nais.ResourcePrefix != "" && !naisPrefixRE.MatchString(nais.ResourcePrefix) {
		return fmt.Errorf("profile.nais.resourcePrefix %q is not a valid resource domain (for example nvidia.com)", nais.ResourcePrefix)
	}
	for key := range nais.NamespaceSelector {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("profile.nais.namespaceSelector must not contain an empty label key")
		}
	}
	if len(nais.Rails) == 0 {
		return fmt.Errorf("profile.nais.rails is required: provide the validated rail mapping (name, and networkInterface or pciAddress in full mode); rail identities are never guessed from discovery")
	}

	full := nais.EffectiveMode() == NaisModeFull
	names := map[string]int{}
	physical := map[string]int{}
	resources := map[string]int{}
	pfs := map[string]int{}
	for i, rail := range nais.Rails {
		where := fmt.Sprintf("profile.nais.rails[%d]", i)
		if rail.Name == "" {
			return fmt.Errorf("%s.name is required", where)
		}
		if !naisRailNameRE.MatchString(rail.Name) {
			return fmt.Errorf("%s.name %q must be a lowercase DNS-1123 label (for example r0p0)", where, rail.Name)
		}
		if prev, ok := names[rail.Name]; ok {
			return fmt.Errorf("%s.name %q duplicates profile.nais.rails[%d]", where, rail.Name, prev)
		}
		names[rail.Name] = i

		physicalName := rail.PhysicalNetworkName
		if physicalName == "" {
			physicalName = rail.Name
		}
		if len(physicalName) > 253 || strings.ContainsAny(physicalName, " \t\r\n") {
			return fmt.Errorf("%s.physicalNetworkName %q must be non-empty, whitespace-free and at most 253 characters", where, physicalName)
		}
		// The ClusterUserDefinedNetwork CRD rejects these (OVS bridge-mapping syntax).
		if strings.ContainsAny(physicalName, ",:") {
			return fmt.Errorf("%s.physicalNetworkName %q must not contain ',' or ':'", where, physicalName)
		}
		if prev, ok := physical[physicalName]; ok {
			return fmt.Errorf("%s.physicalNetworkName %q duplicates profile.nais.rails[%d]; each rail needs its own DPU bridge mapping", where, physicalName, prev)
		}
		physical[physicalName] = i

		resourceName := rail.ResourceName
		if resourceName == "" {
			resourceName = DefaultNaisResourceName(rail.Name)
		}
		if !naisResourceNameRE.MatchString(resourceName) {
			return fmt.Errorf("%s.resourceName %q is not a valid device-plugin pool name", where, resourceName)
		}
		if prev, ok := resources[resourceName]; ok {
			return fmt.Errorf("%s.resourceName %q duplicates profile.nais.rails[%d]; each rail needs its own resource pool", where, resourceName, prev)
		}
		resources[resourceName] = i

		if rail.NetworkInterface != "" && rail.PciAddress != "" {
			return fmt.Errorf("%s sets both networkInterface and pciAddress; choose one", where)
		}
		if rail.PciAddress != "" && !naisPciAddressRE.MatchString(rail.PciAddress) {
			return fmt.Errorf("%s.pciAddress %q must look like 0000:3b:00.0", where, rail.PciAddress)
		}
		if full {
			selector := rail.NetworkInterface
			if selector == "" {
				selector = rail.PciAddress
			}
			if selector == "" {
				return fmt.Errorf("%s needs networkInterface or pciAddress in full mode so the host VFs can be prepared", where)
			}
			if prev, ok := pfs[selector]; ok {
				return fmt.Errorf("%s PF %q duplicates profile.nais.rails[%d]; a PF can serve only one rail", where, selector, prev)
			}
			pfs[selector] = i
		}
	}
	return nil
}
