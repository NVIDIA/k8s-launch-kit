// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package profiles

import (
	"path/filepath"
	"testing"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestNaisProfileSelectionIsStrictOptIn(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	require.NoError(t, err)
	t.Chdir(repoRoot)
	capabilities := &config.ClusterCapabilities{Nodes: &config.NodesCapabilities{Sriov: true, Rdma: true}}
	nais := func() *config.Profile {
		return &config.Profile{Fabric: "ethernet", Deployment: "sriov", Multirail: true,
			Nais: &config.ProfileNais{Enable: true, Mode: config.NaisModeFull}}
	}

	t.Run("NAIS request selects the NAIS profile", func(t *testing.T) {
		for _, mode := range config.SupportedNaisModes {
			req := nais()
			req.Nais.Mode = mode
			profile, err := FindApplicableProfile(req, capabilities, "network-operator", "27.1", config.FlavorK8s)
			require.NoError(t, err)
			require.Equal(t, "NAIS East-West (NVKE / DSX OS)", profile.Name)
			for _, path := range profile.Templates {
				require.FileExists(t, path)
			}
		}
	})

	t.Run("release below 27.1 has no NAIS profile", func(t *testing.T) {
		_, err := FindApplicableProfile(nais(), capabilities, "network-operator", "26.7", config.FlavorK8s)
		require.ErrorContains(t, err, "no applicable profile found")
	})

	t.Run("plain sriov never selects the NAIS profile", func(t *testing.T) {
		req := &config.Profile{Fabric: "ethernet", Deployment: "sriov", Multirail: true}
		profile, err := FindApplicableProfile(req, capabilities, "network-operator", "27.1", config.FlavorK8s)
		if err == nil {
			require.NotContains(t, profile.Name, "NAIS")
		}
	})

	t.Run("NAIS combined with Spectrum-X is rejected", func(t *testing.T) {
		req := nais()
		req.SpectrumX = &config.ProfileSpectrumX{Enable: true, SPCXVersion: "RA2.4", MultiplaneMode: "none", NumberOfPlanes: 1}
		_, err := FindApplicableProfile(req, capabilities, "network-operator", "27.1", config.FlavorK8s)
		require.Error(t, err)
	})
}
