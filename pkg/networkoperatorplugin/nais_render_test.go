// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package networkoperatorplugin

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
)

// naisTestRails returns the 4-rail x 2-plane mapping used by the reference
// cluster: r0p0 ... r3p1, PFs named en0 ... en7 on every server.
func naisTestRails(withPFs bool) []config.NaisRail {
	rails := make([]config.NaisRail, 0, 8)
	for rail := 0; rail < 4; rail++ {
		for plane := 0; plane < 2; plane++ {
			r := config.NaisRail{Name: fmt.Sprintf("r%dp%d", rail, plane)}
			if withPFs {
				r.NetworkInterface = fmt.Sprintf("en%d", rail*2+plane)
			}
			rails = append(rails, r)
		}
	}
	return rails
}

func naisTestProfile(mode string) *config.Profile {
	return &config.Profile{
		Fabric:     "ethernet",
		Deployment: "sriov",
		Multirail:  true,
		Nais: &config.ProfileNais{
			Enable: true,
			Mode:   mode,
			Rails:  naisTestRails(mode != config.NaisModeCUDNOnly),
		},
	}
}

func renderNais(t *testing.T, profile *config.Profile, mutate func(*config.LaunchKitConfig)) (map[string]string, error) {
	t.Helper()
	ctrllog.SetLogger(zap.New(zap.UseDevMode(true)))
	cfg, err := config.LoadFullConfig(filepath.Join("testdata", "grouping", "mixed-same-type.yaml"), ctrllog.Log)
	require.NoError(t, err)
	cfg.Profile = profile
	cfg.NetworkOperator.SelectedRelease = "27.1"
	if mutate != nil {
		mutate(cfg)
	}
	return (&NetworkOperatorPlugin{}).GenerateProfileDeploymentFiles(loadProfileFromDir(t, "nais-ew"), cfg)
}

func mustRenderNais(t *testing.T, profile *config.Profile, mutate func(*config.LaunchKitConfig)) map[string]string {
	t.Helper()
	rendered, err := renderNais(t, profile, mutate)
	require.NoError(t, err)
	return rendered
}

func renderedNames(rendered map[string]string) []string {
	names := make([]string, 0, len(rendered))
	for name := range rendered {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func TestNaisFullModeRendersCUDNsPoolsAndWorkload(t *testing.T) {
	rendered := mustRenderNais(t, naisTestProfile(config.NaisModeFull), nil)

	cudnName, cudnContent := fileMatching(t, rendered, "clusteruserdefinednetwork")
	cudns := parseDocs(t, cudnName, cudnContent)
	require.Len(t, cudns, 8, "one CUDN per rail; file names: %v", renderedNames(rendered))
	for i, doc := range cudns {
		rail := fmt.Sprintf("r%dp%d", i/2, i%2)
		require.Equal(t, "k8s.ovn.org/v1", doc["apiVersion"])
		require.Equal(t, "ClusterUserDefinedNetwork", doc["kind"])
		meta := requireMap(t, doc, "metadata")
		require.Equal(t, "ew-"+rail, meta["name"])
		require.Equal(t, NaisProfileLabelValue, requireMap(t, meta, "labels")[NaisProfileLabelKey])
		require.Equal(t, "nvidia.com/asap2_"+rail+"_vf",
			requireMap(t, meta, "annotations")["k8s.v1.cni.cncf.io/resourceName"])

		spec := requireMap(t, doc, "spec")
		selector := requireMap(t, spec, "namespaceSelector")
		exprs, ok := selector["matchExpressions"].([]any)
		require.True(t, ok, "default selector must target networkNamespaces: %v", selector)
		require.Equal(t, map[string]any{
			"key": "kubernetes.io/metadata.name", "operator": "In", "values": []any{"default"},
		}, exprs[0])
		network := requireMap(t, spec, "network")
		require.Equal(t, "Localnet", network["topology"])
		localnet := requireMap(t, network, "localnet")
		require.Equal(t, "Secondary", localnet["role"])
		require.Equal(t, rail, localnet["physicalNetworkName"])
		require.Equal(t, map[string]any{"mode": "DHCP"}, localnet["ipam"])
	}

	policyName, policyContent := fileMatching(t, rendered, "sriovnetworknodepolicy")
	policies := parseDocs(t, policyName, policyContent)
	require.NotEmpty(t, policies)
	require.Zero(t, len(policies)%8, "every source group renders one policy per rail")
	seenPools := map[string]bool{}
	for _, doc := range policies {
		require.Equal(t, "SriovNetworkNodePolicy", doc["kind"])
		spec := requireMap(t, doc, "spec")
		require.Equal(t, "netdevice", spec["deviceType"])
		require.Equal(t, true, spec["isRdma"])
		selector := requireMap(t, spec, "nicSelector")
		pf := selector["pfNames"].([]any)[0].(string)
		pool := spec["resourceName"].(string)
		seenPools[pool] = true
		var rail int
		_, err := fmt.Sscanf(pf, "en%d", &rail)
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf("asap2_r%dp%d_vf", rail/2, rail%2), pool, "PF %s must serve its mapped rail pool", pf)
	}
	require.Len(t, seenPools, 8)

	ncpName, ncpContent := fileMatching(t, rendered, "nicclusterpolicy")
	ncp := parseDocs(t, ncpName, ncpContent)
	require.Len(t, ncp, 1)
	spec := requireMap(t, ncp[0], "spec")
	secondary := requireMap(t, spec, "secondaryNetwork")
	require.Contains(t, secondary, "multus")
	require.NotContains(t, spec, "nvIpam", "rails use DHCP, not NV-IPAM")
	require.NotContains(t, spec, "spectrumXOperator")
	require.NotContains(t, spec, "nicConfigurationOperator")

	values := rendered[helmValuesOutputName]
	require.Contains(t, values, "disablePlugins:")
	require.Contains(t, values, "sriovNetworkOperator:\n  enabled: true")

	dsName, dsContent := fileMatching(t, rendered, "example-daemonset")
	ds := parseDocs(t, dsName, dsContent)
	require.Len(t, ds, 1)
	podTemplate := requireMap(t, requireMap(t, ds[0], "spec"), "template")
	annotations := requireMap(t, requireMap(t, podTemplate, "metadata"), "annotations")
	require.Equal(t, "ew-r0p0,ew-r0p1,ew-r1p0,ew-r1p1,ew-r2p0,ew-r2p1,ew-r3p0,ew-r3p1",
		annotations["k8s.v1.cni.cncf.io/networks"])
	containers := requireMap(t, podTemplate, "spec")["containers"].([]any)
	requests := requireMap(t, requireMap(t, containers[0].(map[string]any), "resources"), "requests")
	for rail := 0; rail < 8; rail++ {
		require.Equal(t, "1", requests[fmt.Sprintf("nvidia.com/asap2_r%dp%d_vf", rail/2, rail%2)])
	}
}

func TestNaisCUDNOnlyModeRendersNoHostPools(t *testing.T) {
	rendered := mustRenderNais(t, naisTestProfile(config.NaisModeCUDNOnly), nil)

	require.Empty(t, fileNamesMatching(rendered, "sriovnetworknodepolicy"),
		"cudn-only leaves VF creation and pools to NAIS; files: %v", renderedNames(rendered))
	cudnName, cudnContent := fileMatching(t, rendered, "clusteruserdefinednetwork")
	require.Len(t, parseDocs(t, cudnName, cudnContent), 8)
	_, _ = fileMatching(t, rendered, "example-daemonset")
	require.Contains(t, rendered[helmValuesOutputName], "sriovNetworkOperator:\n  enabled: false")
	require.NotContains(t, rendered[helmValuesOutputName], "sriov-network-operator:")
}

func TestNaisMultusOwnershipFollowsSecondaryNetworkPolicy(t *testing.T) {
	rendered := mustRenderNais(t, naisTestProfile(config.NaisModeCUDNOnly), func(cfg *config.LaunchKitConfig) {
		cfg.NetworkOperator.SecondaryNetwork = &config.SecondaryNetworkPolicy{
			Multus:     config.ManagementExternal,
			CNIPlugins: config.ManagementExternal,
		}
	})
	require.Empty(t, fileNamesMatching(rendered, "nicclusterpolicy"),
		"NAIS-owned Multus must leave no NicClusterPolicy; files: %v", renderedNames(rendered))
	_, _ = fileMatching(t, rendered, "clusteruserdefinednetwork")
}

func TestNaisCustomNamesAndNamespaceSelector(t *testing.T) {
	profile := naisTestProfile(config.NaisModeFull)
	profile.Nais.ResourcePrefix = "example.com"
	profile.Nais.NamespaceSelector = map[string]string{"kubernetes.io/metadata.name": "vms"}
	profile.Nais.Rails[0].PhysicalNetworkName = "ovn-r0p0"
	profile.Nais.Rails[0].ResourceName = "custom_pool"
	rendered := mustRenderNais(t, profile, nil)

	cudnName, cudnContent := fileMatching(t, rendered, "clusteruserdefinednetwork")
	first := parseDocs(t, cudnName, cudnContent)[0]
	spec := requireMap(t, first, "spec")
	require.Equal(t, map[string]any{"kubernetes.io/metadata.name": "vms"},
		requireMap(t, requireMap(t, spec, "namespaceSelector"), "matchLabels"))
	require.Equal(t, "ovn-r0p0", requireMap(t, requireMap(t, spec, "network"), "localnet")["physicalNetworkName"])
	require.Equal(t, "example.com/custom_pool",
		requireMap(t, requireMap(t, first, "metadata"), "annotations")["k8s.v1.cni.cncf.io/resourceName"])
	require.Contains(t, rendered[helmValuesOutputName], `resourcePrefix: "example.com"`)
}

func TestNaisPCIAddressSelector(t *testing.T) {
	profile := naisTestProfile(config.NaisModeFull)
	for i := range profile.Nais.Rails {
		profile.Nais.Rails[i].NetworkInterface = ""
		profile.Nais.Rails[i].PciAddress = fmt.Sprintf("0000:%02x:00.0", 0x10+i)
	}
	rendered := mustRenderNais(t, profile, nil)
	name, content := fileMatching(t, rendered, "sriovnetworknodepolicy")
	first := parseDocs(t, name, content)[0]
	selector := requireMap(t, requireMap(t, first, "spec"), "nicSelector")
	require.Equal(t, "15b3", selector["vendor"])
	require.Equal(t, []any{"0000:10:00.0"}, selector["rootDevices"])
}

func TestNaisRejectsInvalidRailMapping(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*config.ProfileNais)
		wantErr string
	}{
		{"no rails", func(n *config.ProfileNais) { n.Rails = nil }, "profile.nais.rails is required"},
		{"duplicate rail", func(n *config.ProfileNais) { n.Rails[1].Name = n.Rails[0].Name }, "duplicates"},
		{"duplicate physical network", func(n *config.ProfileNais) { n.Rails[1].PhysicalNetworkName = "r0p0" }, "physicalNetworkName"},
		{"physical network with colon", func(n *config.ProfileNais) { n.Rails[0].PhysicalNetworkName = "ovn:r0p0" }, "must not contain"},
		{"duplicate pool", func(n *config.ProfileNais) { n.Rails[1].ResourceName = "asap2_r0p0_vf" }, "resourceName"},
		{"duplicate PF", func(n *config.ProfileNais) { n.Rails[1].NetworkInterface = n.Rails[0].NetworkInterface }, "PF"},
		{"missing PF in full mode", func(n *config.ProfileNais) { n.Rails[0].NetworkInterface = "" }, "networkInterface or pciAddress"},
		{"both selectors", func(n *config.ProfileNais) { n.Rails[0].PciAddress = "0000:10:00.0" }, "choose one"},
		{"bad PCI", func(n *config.ProfileNais) { n.Rails[0].NetworkInterface = ""; n.Rails[0].PciAddress = "10:00.0" }, "pciAddress"},
		{"bad rail name", func(n *config.ProfileNais) { n.Rails[0].Name = "R0P0" }, "DNS-1123"},
		{"bad mode", func(n *config.ProfileNais) { n.Mode = "bogus" }, "profile.nais.mode"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			profile := naisTestProfile(config.NaisModeFull)
			test.mutate(profile.Nais)
			_, err := renderNais(t, profile, nil)
			require.ErrorContains(t, err, test.wantErr)
		})
	}
}

func TestNaisCUDNOnlyDoesNotRequirePFs(t *testing.T) {
	profile := naisTestProfile(config.NaisModeCUDNOnly)
	require.NoError(t, config.ValidateNaisProfile(profile.Nais))
}

func TestNaisCUDNScopeAndCleanLabelMatchTemplate(t *testing.T) {
	require.Equal(t, ScopeClusterWide, ScopeForKind("ClusterUserDefinedNetwork"))
	template, err := os.ReadFile(filepath.Join("..", "..", "profiles", "nais-ew", "50-clusteruserdefinednetwork.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(template), NaisProfileLabelKey+": "+NaisProfileLabelValue,
		"clean selects CUDNs by this label; the template must stamp it")
	kind, err := extractKindFromTemplate(string(template))
	require.NoError(t, err)
	require.Equal(t, "ClusterUserDefinedNetwork", kind)
}

func TestNaisRenderedManifestsAreValidMultiDocYAML(t *testing.T) {
	for _, mode := range config.SupportedNaisModes {
		t.Run(mode, func(t *testing.T) {
			rendered := mustRenderNais(t, naisTestProfile(mode), nil)
			for name, content := range rendered {
				if !strings.HasSuffix(name, ".yaml") || name == helmValuesOutputName {
					continue
				}
				docs := parseDocs(t, name, content)
				require.Equal(t, countKindLines(content), len(docs), "glued separator in %s:\n%s", name, content)
			}
		})
	}
}

func TestIsMissingCUDNAPI(t *testing.T) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(naisCUDNGVK)
	noMatch := &meta.NoKindMatchError{GroupKind: naisCUDNGVK.GroupKind()}
	require.True(t, isMissingCUDNAPI(obj, noMatch))
	require.False(t, isMissingCUDNAPI(obj, fmt.Errorf("other")))
	other := &unstructured.Unstructured{}
	other.SetAPIVersion("v1")
	other.SetKind("ConfigMap")
	require.False(t, isMissingCUDNAPI(other, noMatch))
}

func TestCUDNRetryableErrorWindow(t *testing.T) {
	cudn := &unstructured.Unstructured{}
	cudn.SetGroupVersionKind(naisCUDNGVK)
	require.Equal(t, cudnReconcileTimeout, manifestRetryableErrorTimeout(cudn),
		"a transient NetworkCreated=False must be polled, not abort the deploy")
	other := &unstructured.Unstructured{}
	other.SetAPIVersion("v1")
	other.SetKind("ConfigMap")
	require.Zero(t, manifestRetryableErrorTimeout(other))
}
