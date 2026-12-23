// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package resolve

import (
	"testing"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/nvidia/k8s-launch-kit/pkg/options"
	"github.com/stretchr/testify/require"
)

func naisResolvedConfig() *config.LaunchKitConfig {
	return &config.LaunchKitConfig{
		NetworkOperator: &config.NetworkOperatorConfig{SelectedRelease: "27.1"},
		Profile: &config.Profile{
			Fabric: "ethernet", Deployment: "sriov", Multirail: true,
			Nais: &config.ProfileNais{
				Enable: true,
				Rails: []config.NaisRail{
					{Name: "r0p0", NetworkInterface: "en0"},
					{Name: "r0p1", NetworkInterface: "en1"},
				},
			},
		},
	}
}

func TestValidateResolvedConfigAcceptsNais(t *testing.T) {
	require.NoError(t, ValidateResolvedConfig(naisResolvedConfig()))
}

func TestValidateResolvedConfigRejectsInvalidNais(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*config.LaunchKitConfig)
		wantErr string
	}{
		{"spectrum-x", func(c *config.LaunchKitConfig) {
			c.Profile.SpectrumX = &config.ProfileSpectrumX{Enable: true, SPCXVersion: "RA2.4"}
		}, "--spectrum-x"},
		{"infiniband", func(c *config.LaunchKitConfig) { c.Profile.Fabric = "infiniband" }, "ethernet fabric"},
		{"non-sriov", func(c *config.LaunchKitConfig) { c.Profile.Deployment = "rdma_shared" }, "sriov deployment"},
		{"source based routing", func(c *config.LaunchKitConfig) { c.Profile.Routing = config.RoutingSourceBased }, "--routing"},
		{"ignore arp", func(c *config.LaunchKitConfig) { c.Profile.IgnoreARP = true }, "--ignore-arp"},
		{"openshift", func(c *config.LaunchKitConfig) { c.Flavor = config.FlavorOCP }, "--flavor ocp"},
		{"missing release", func(c *config.LaunchKitConfig) { c.NetworkOperator.SelectedRelease = "" }, "--network-operator-release is required"},
		{"old release", func(c *config.LaunchKitConfig) { c.NetworkOperator.SelectedRelease = "26.7" }, "27.1 or later"},
		{"no rails", func(c *config.LaunchKitConfig) { c.Profile.Nais.Rails = nil }, "rails"},
		{"nais fields without enable", func(c *config.LaunchKitConfig) { c.Profile.Nais.Enable = false }, "nais"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := naisResolvedConfig()
			test.mutate(cfg)
			require.ErrorContains(t, ValidateResolvedConfig(cfg), test.wantErr)
		})
	}
}

func TestApplyHardwareDefaultsForNais(t *testing.T) {
	cfg := &config.LaunchKitConfig{Profile: &config.Profile{Nais: &config.ProfileNais{Enable: true}}}
	ApplyHardwareDefaults(cfg, options.Options{})
	require.Equal(t, "ethernet", cfg.Profile.Fabric)
	require.Equal(t, "sriov", cfg.Profile.Deployment)
	require.Equal(t, config.MinNetworkOperatorReleaseForNais, cfg.NetworkOperator.SelectedRelease)

	cfg = &config.LaunchKitConfig{
		NetworkOperator: &config.NetworkOperatorConfig{SelectedRelease: "27.4"},
		Profile:         &config.Profile{Nais: &config.ProfileNais{Enable: true}},
	}
	ApplyHardwareDefaults(cfg, options.Options{})
	require.Equal(t, "27.4", cfg.NetworkOperator.SelectedRelease, "explicit release must be kept")
}

func TestApplyHardwareDefaultsForNaisFlagWithoutConfigEnable(t *testing.T) {
	// --nais on the CLI: the config does not yet say enable=true because CLI
	// values are applied after hardware defaults.
	cfg := &config.LaunchKitConfig{Profile: &config.Profile{
		Nais: &config.ProfileNais{Rails: []config.NaisRail{{Name: "r0p0", NetworkInterface: "en0"}}},
	}}
	ApplyHardwareDefaults(cfg, options.Options{Nais: true})
	require.Equal(t, "ethernet", cfg.Profile.Fabric)
	require.Equal(t, "sriov", cfg.Profile.Deployment)
	require.Equal(t, config.MinNetworkOperatorReleaseForNais, cfg.NetworkOperator.SelectedRelease)
}

func TestValidateResolvedConfigAllowsEmptyDisabledNaisBlock(t *testing.T) {
	cfg := &config.LaunchKitConfig{Profile: &config.Profile{Nais: &config.ProfileNais{Enable: false}}}
	config.NormalizeNaisProfileConfig(cfg.Profile.Nais)
	require.NoError(t, ValidateResolvedConfig(cfg))
}
