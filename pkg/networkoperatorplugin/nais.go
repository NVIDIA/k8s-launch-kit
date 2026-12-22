// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package networkoperatorplugin

import (
	"fmt"
	"strings"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
)

const (
	// NaisProfileLabelKey labels every generated NAIS east-west CUDN so that
	// l8k clean removes only the networks this profile created. CUDNs are
	// cluster-scoped and shared with NAIS (primary networks), so they must never
	// be selected by Kind alone.
	NaisProfileLabelKey = "nvidia.kubernetes-launch-kit/profile"
	// NaisProfileLabelValue is the value of NaisProfileLabelKey.
	NaisProfileLabelValue = "nais-ew"

	naisCUDNNamePrefix = "ew-"
)

// NaisRailView is the template-facing, defaulted view of one east-west rail.
type NaisRailView struct {
	// Name is the logical rail name (for example r0p0).
	Name string
	// CUDNName is the ClusterUserDefinedNetwork name. OVN-Kubernetes creates a
	// NetworkAttachmentDefinition of the same name in each selected namespace.
	CUDNName string
	// PhysicalNetworkName must match the DPU OVN bridge mapping.
	PhysicalNetworkName string
	// ResourceName is the device-plugin pool name without the domain.
	ResourceName string
	// ResourceKey is the full extended-resource name (domain/pool).
	ResourceKey string
	// NetworkInterface and PciAddress select the host PF (full mode).
	NetworkInterface string
	PciAddress       string
}

// naisCUDNName returns the ClusterUserDefinedNetwork name for a rail.
func naisCUDNName(rail string) string {
	return naisCUDNNamePrefix + rail
}

// naisRails validates the NAIS profile and returns its rails in configured
// order with all defaults applied. It is the single source of rail identity for
// the CUDN, pool-policy and example-workload templates, so they cannot drift.
func naisRails(nais *config.ProfileNais) ([]NaisRailView, error) {
	if nais == nil || !nais.Enable {
		return nil, fmt.Errorf("profile.nais is not enabled")
	}
	if err := config.ValidateNaisProfile(nais); err != nil {
		return nil, err
	}
	prefix := nais.ResourcePrefix
	if prefix == "" {
		prefix = config.NaisDefaultResourcePrefix
	}
	rails := make([]NaisRailView, 0, len(nais.Rails))
	for _, rail := range nais.Rails {
		view := NaisRailView{
			Name:                rail.Name,
			CUDNName:            naisCUDNName(rail.Name),
			PhysicalNetworkName: rail.PhysicalNetworkName,
			ResourceName:        rail.ResourceName,
			NetworkInterface:    rail.NetworkInterface,
			PciAddress:          rail.PciAddress,
		}
		if view.PhysicalNetworkName == "" {
			view.PhysicalNetworkName = rail.Name
		}
		if view.ResourceName == "" {
			view.ResourceName = config.DefaultNaisResourceName(rail.Name)
		}
		view.ResourceKey = prefix + "/" + view.ResourceName
		rails = append(rails, view)
	}
	return rails, nil
}

// naisNetworkNames returns the comma-separated NetworkAttachmentDefinition
// names for the pod networks annotation.
func naisNetworkNames(cfg *config.LaunchKitConfig) string {
	rails, err := naisRails(naisProfile(cfg))
	if err != nil {
		return ""
	}
	names := make([]string, 0, len(rails))
	for _, rail := range rails {
		names = append(names, rail.CUDNName)
	}
	return strings.Join(names, ",")
}

// naisResourceRequests returns one VF request per rail for a full-node pod.
func naisResourceRequests(cfg *config.LaunchKitConfig) map[string]string {
	rails, err := naisRails(naisProfile(cfg))
	if err != nil {
		return nil
	}
	resources := make(map[string]string, len(rails))
	for _, rail := range rails {
		resources[rail.ResourceKey] = "1"
	}
	return resources
}

func naisProfile(cfg *config.LaunchKitConfig) *config.ProfileNais {
	if !config.NaisEnabled(cfg) {
		return nil
	}
	return cfg.Profile.Nais
}

func isNais(cfg *config.LaunchKitConfig) bool {
	return config.NaisEnabled(cfg)
}
