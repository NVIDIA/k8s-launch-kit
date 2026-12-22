// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestNormalizeNaisProfileFillsDefaults(t *testing.T) {
	n := &ProfileNais{Enable: true, Rails: []NaisRail{{Name: "r0p0", NetworkInterface: "en0"}}}
	NormalizeNaisProfileConfig(n)
	require.Equal(t, NaisModeFull, n.Mode)
	require.Equal(t, NaisDefaultResourcePrefix, n.ResourcePrefix)
	require.Equal(t, "r0p0", n.Rails[0].PhysicalNetworkName)
	require.Equal(t, "asap2_r0p0_vf", n.Rails[0].ResourceName)
	require.NoError(t, ValidateNaisProfile(n))
}

func TestNaisEnabledAndEffectiveMode(t *testing.T) {
	require.False(t, NaisEnabled(nil))
	require.False(t, NaisEnabled(&LaunchKitConfig{}))
	require.False(t, NaisEnabled(&LaunchKitConfig{Profile: &Profile{Nais: &ProfileNais{}}}))
	require.True(t, NaisEnabled(&LaunchKitConfig{Profile: &Profile{Nais: &ProfileNais{Enable: true}}}))
	require.Equal(t, NaisModeFull, (&ProfileNais{}).EffectiveMode())
	require.Equal(t, NaisModeCUDNOnly, (&ProfileNais{Mode: NaisModeCUDNOnly}).EffectiveMode())
}

func TestNaisProfileYAMLRoundTrip(t *testing.T) {
	src := `
fabric: ethernet
deployment: sriov
nais:
  enable: true
  mode: cudn-only
  resourcePrefix: nvidia.com
  namespaceSelector:
    kubernetes.io/metadata.name: vms
  rails:
    - name: r0p0
      physicalNetworkName: r0p0
`
	var p Profile
	require.NoError(t, yaml.Unmarshal([]byte(src), &p))
	require.NotNil(t, p.Nais)
	require.True(t, p.Nais.Enable)
	require.Equal(t, NaisModeCUDNOnly, p.Nais.Mode)
	require.Equal(t, "vms", p.Nais.NamespaceSelector["kubernetes.io/metadata.name"])
	require.Len(t, p.Nais.Rails, 1)

	out, err := yaml.Marshal(&p)
	require.NoError(t, err)
	var again Profile
	require.NoError(t, yaml.Unmarshal(out, &again))
	require.Equal(t, p.Nais, again.Nais)
}
