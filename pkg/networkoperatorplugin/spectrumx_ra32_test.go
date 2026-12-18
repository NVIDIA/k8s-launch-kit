// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: Apache-2.0

package networkoperatorplugin

import (
	"strconv"
	"strings"
	"testing"

	"github.com/nvidia/k8s-launch-kit/pkg/bundle"
	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/preflight"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/releases"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRA32SharedPlan(t *testing.T) {
	for _, tc := range []struct {
		mode, platform, profile, override string
		planes                            int
	}{
		{"hwplb", "GB300", "ra24-SPX_Multiplane", "", 2},
		{"swplb", "B300", "ra24-SPX_NetPlugin", "", 2},
		{"none", "H100", "ra24-single-plane", "", 1},
		{"none", "RTX", "ra24-rtx", "", 1},
		{"hwplb", "GB300", "custom", "custom", 4},
	} {
		t.Run(tc.profile, func(t *testing.T) {
			cfg, profile := dospcxConfigAndProfile(t, "RA3.2", tc.mode, tc.planes)
			cfg.Profile.SpectrumX.DMSProfile = tc.override
			expectedPlan := "test-blueprint"
			if tc.override != "" {
				expectedPlan = "stable-plan"
				cfg.Profile.SpectrumX.DMSPlanName = expectedPlan
			}
			cfg.Profile.SpectrumX.DMSParameters = map[string]string{"SP_XGS": "false"}
			if tc.mode == "hwplb" {
				cfg.Profile.SpectrumX.DMSParameters["dts_telemetry"] = "true"
			}
			for i := range cfg.ClusterConfig {
				cfg.ClusterConfig[i].GPUType = "NVIDIA-" + tc.platform
				if tc.platform == "RTX" {
					for j := range cfg.ClusterConfig[i].PFs {
						cfg.ClusterConfig[i].PFs[j].DeviceID = "1023"
					}
				}
			}
			for _, groups := range [][]string{nil, {cfg.ClusterConfig[0].Identifier}} {
				files, err := (&NetworkOperatorPlugin{Groups: groups}).GenerateProfileDeploymentFiles(profile, cfg)
				require.NoError(t, err)
				var inputs []bundle.File
				for name, content := range files {
					inputs = append(inputs, bundle.File{Name: name, Content: content})
				}
				b, err := bundle.FromFiles(inputs)
				require.NoError(t, err)
				byKind := map[string][]*unstructured.Unstructured{}
				for _, doc := range b.Documents() {
					o := doc.ObjectCopy()
					byKind[o.GetKind()] = append(byKind[o.GetKind()], o)
				}
				for _, kind := range []string{"ConfigMap", "DMSPlanParams", "SpectrumXRailPoolConfig"} {
					require.Len(t, byKind[kind], 1, kind)
					require.Equal(t, cfg.NetworkOperator.Namespace, byKind[kind][0].GetNamespace())
				}
				cm := byKind["ConfigMap"][0]
				require.Contains(t, cm.GetLabels(), config.DMSBlueprintLabel)
				require.NotContains(t, cm.GetLabels(), config.SpectrumXProfileLabel)
				require.Equal(t, "test", cm.GetAnnotations()["example.org/source"])
				require.Contains(t, vrManifestField(t, cm.Object, "data", config.DMSBlueprintKey), "formatVersion: dospcx/v1")
				plan := byKind["DMSPlanParams"][0]
				require.Equal(t, expectedPlan, plan.GetName())
				require.Equal(t, cm.GetName(), vrManifestField(t, plan.Object, "spec", "blueprintRef"))
				require.Equal(t, tc.profile, vrManifestField(t, plan.Object, "spec", "profile"))
				require.Equal(t, config.SpectrumXPlatformForGroup(cfg.ClusterConfig[0]), vrManifestField(t, plan.Object, "spec", "platformType"))
				require.NotContains(t, plan.Object["spec"], "targetMap")
				params, found, err := unstructured.NestedStringMap(plan.Object, "spec", "parameters")
				require.NoError(t, err)
				require.True(t, found)
				require.Equal(t, "1", params["num_vfs"])
				require.Equal(t, "l3", params["overlay"])
				require.Equal(t, "false", params["SP_XGS"])
				require.Equal(t, strconv.Itoa(tc.planes), params["planes"])
				if tc.mode == "hwplb" {
					require.Equal(t, "true", params["dts_telemetry"])
				}
				pool := byKind["SpectrumXRailPoolConfig"][0]
				require.Equal(t, plan.GetName(), vrManifestField(t, pool.Object, "spec", "dmsPlanParamsRef"))
				require.Equal(t, vrManifestField(t, pool.Object, "spec", "nodeSelector"), vrManifestField(t, plan.Object, "spec", "nodeSelector"))
				expected := len(cfg.ClusterConfig)
				if len(groups) > 0 {
					expected = 1
				}
				require.Len(t, byKind["NicConfigurationTemplate"], expected)
				for _, nct := range byKind["NicConfigurationTemplate"] {
					require.Equal(t, plan.GetName(), vrManifestField(t, nct.Object, "spec", "planRef"))
					require.NotContains(t, nct.Object["spec"], "template")
					require.NotEmpty(t, vrManifestField(t, nct.Object, "spec", "nicSelector", "pciAddresses"))
				}
			}
		})
	}
}

func TestRA32VRRequiresExplicitHostProfile(t *testing.T) {
	cfg, profile := vrConfigAndProfile(t, "RA3.2", false)
	plugin := &NetworkOperatorPlugin{}
	_, err := plugin.GenerateProfileDeploymentFiles(profile, cfg)
	require.ErrorContains(t, err, "explicit host-k8s profile")
	cfg.Profile.SpectrumX.DMSProfile = "test-host-vr"
	files, err := plugin.GenerateProfileDeploymentFiles(profile, cfg)
	require.NoError(t, err)
	for name, content := range files {
		if strings.HasPrefix(name, "29-dmsplanparams") {
			require.Contains(t, content, `profile: "test-host-vr"`)
			require.Contains(t, content, `platformType: "vr"`)
			return
		}
	}
	t.Fatal("missing DMSPlanParams")
}

func TestRA32RejectsMixedPlanPlatforms(t *testing.T) {
	cfg, _ := dospcxConfigAndProfile(t, "RA3.2", "hwplb", 2)
	cfg.ClusterConfig[1].MachineType = "machine-VR"
	err := validateSpectrumXPlaneBuckets(cfg, []RenderBucket{{Sources: cfg.ClusterConfig}})
	require.ErrorContains(t, err, "one platformType")
}

func TestPlanDaemonVersionChecks(t *testing.T) {
	rel, ok := releases.LookupRelease("27.1")
	require.True(t, ok)
	catalog := rel.NetworkOperator.ComponentVersion
	const override = "revision-aware"
	const ncp = `apiVersion: mellanox.com/v1alpha1
kind: NicClusterPolicy
metadata: {name: nic-cluster-policy}
spec:
  nicConfigurationOperator:
    configurationDaemon: {version: revision-aware}
    operator: {version: revision-aware}
`
	const nct = `apiVersion: configuration.net.nvidia.com/v1alpha1
kind: NicConfigurationTemplate
metadata: {name: east-west, namespace: network-operator}
spec:
  planRef: fabric
`
	for _, tc := range []struct {
		name, template, daemon, operator, mismatch, expected string
	}{
		{"matching override", nct, override, catalog, "", ""},
		{"daemon drift", nct, catalog, catalog, "configurationDaemon", override},
		{"operator stays pinned", nct, override, override, "operator", catalog},
		{"no plan", "", override, catalog, "configurationDaemon", catalog},
		{"inline template", strings.Replace(nct, "planRef: fabric", "template: {}", 1), override, catalog, "configurationDaemon", catalog},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := []bundle.File{{Name: "10-nicclusterpolicy.yaml", Content: ncp}}
			if tc.template != "" {
				files = append(files, bundle.File{Name: "20-template.yaml", Content: tc.template})
			}
			b, err := bundle.FromFiles(files)
			require.NoError(t, err)
			live := b.Documents()[0].ObjectCopy()
			for field, tag := range map[string]string{"operator": tc.operator, "configurationDaemon": tc.daemon} {
				require.NoError(t, unstructured.SetNestedField(live.Object, tag, "spec", "nicConfigurationOperator", field, "version"))
			}
			c := fake.NewClientBuilder().WithObjects(live).Build()
			in, err := buildPreflightInputs(c, b, DeployOptions{NetworkOperator: &config.NetworkOperatorConfig{
				SelectedRelease: "27.1", ComponentVersion: catalog, Namespace: "network-operator",
			}})
			require.NoError(t, err)
			deploy := preflight.CheckNCPComponentVersions(t.Context(), in)
			check, err := CheckComponentVersionsFromBundle(t.Context(), c, in.SelectedRelease, b)
			require.NoError(t, err)
			require.False(t, deploy.Skipped, deploy.Reason)
			require.False(t, check.Skipped, check.Reason)
			require.Len(t, check.Components, 2)
			require.Equal(t, tc.mismatch == "", check.AllMatch, "validate: %+v, deploy: %+v", check.Components, deploy.Mismatches)
			if tc.mismatch == "" {
				require.Empty(t, deploy.Mismatches)
				catalogOnly, err := CheckComponentVersions(t.Context(), c, in.OperatorNamespace, in.SelectedRelease)
				require.NoError(t, err)
				require.False(t, catalogOnly.AllMatch, "a caller without a bundle must still check the catalog")
				return
			}
			require.Len(t, deploy.Mismatches, 1)
			section := "nicConfigurationOperator." + tc.mismatch
			require.Equal(t, "NicClusterPolicy/nic-cluster-policy."+section, deploy.Mismatches[0].Path)
			require.Equal(t, tc.expected, deploy.Mismatches[0].Expected)
			for _, row := range check.Components {
				require.Equal(t, row.Section != section, row.Match)
				if !row.Match {
					require.Equal(t, tc.expected, row.Expected)
				}
			}
		})
	}
}
