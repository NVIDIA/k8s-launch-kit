// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestHostSetMatchesYAML(t *testing.T) {
	// Select the profiles shipped with this binary even when an older CLI is installed.
	t.Chdir(filepath.Join("..", ".."))
	dir := t.TempDir()
	const authored = `sriov: {numVfs: 16, resourceName: "00123"}
profile: {multirail: false}
maintenance: {maxUnavailable: "25%"}
networkOperator: {imagePullSecrets: [registry-key]}
networkNamespaces: [training, inference]
`
	const seed = `maintenance: {maxUnavailable: "101%"}
x-site: {comment: preserve}
`
	generate := func(command []string, name, source string, flags ...string) string {
		t.Helper()
		path := filepath.Join(dir, name+".yaml")
		require.NoError(t, os.WriteFile(path, []byte(source), 0600))
		output := filepath.Join(dir, name)
		args := append(command, "--for", "ThinkSystem-SR680a-V3-H200", "--node-selector", "test=worker",
			"--fabric", "ethernet", "--deployment-type", "sriov", "--user-config", path, "--save-deployment-files", output, "--output", "json")
		result, code := runCLIHelper(t, append(args, flags...)...)
		require.Zerof(t, code, "%s", result)
		actual, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, source, string(actual))
		return output
	}
	yamlDir := generate([]string{"generate"}, "from-yaml", authored)
	flags := []string{"--set", "sriov.numVfs=16", "--set", "sriov.resourceName=00123",
		"--set", "profile.multirail=false", "--set", "maintenance.maxUnavailable=25%",
		"--set", `networkOperator.imagePullSecrets=["registry-key"]`, "--set", `networkNamespaces=["training","inference"]`}
	for _, dir := range []string{generate([]string{"generate"}, "from-cli", seed, flags...), generate(nil, "from-root", seed, flags...)} {
		readBundle := func(root string) map[string]string {
			t.Helper()
			files := map[string]string{}
			require.NoError(t, fs.WalkDir(os.DirFS(root), ".", func(path string, entry fs.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				data, err := fs.ReadFile(os.DirFS(root), path)
				files[path] = string(data)
				return err
			}))
			return files
		}
		require.Equal(t, readBundle(yamlDir), readBundle(dir))
		cfg, err := config.LoadEffectiveConfig(config.EffectiveConfigPath(dir))
		require.NoError(t, err)
		require.Equal(t, 16, cfg.Sriov.NumVfs)
		require.Equal(t, "00123", cfg.Sriov.ResourceName)
		require.Equal(t, []string{"training", "inference"}, cfg.NetworkNamespaces)
	}
}

func TestInvalidHostSetFailsBeforeOutput(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "seed.yaml")
	require.NoError(t, os.WriteFile(source, []byte("{}\n"), 0600))
	for _, tc := range []struct{ path, value, yaml string }{
		{"sriov.numVfs", "-1", "sriov: {numVfs: -1}"},
		{"sriov.resourceName", "a/b", "sriov: {resourceName: a/b}"},
		{"maintenance.maxUnavailable", "101%", "maintenance: {maxUnavailable: 101%}"},
		{"networkNamespaces", "[]", "networkNamespaces: []"},
		{"networkNamespaces", `["training","training"]`, "networkNamespaces: [training, training]"},
		{"networkNamespaces", `["Training"]`, "networkNamespaces: [Training]"},
		{"networkOperator.imagePullSecrets", `["bad key"]`, "networkOperator: {imagePullSecrets: ['bad key']}"},
	} {
		bad := filepath.Join(dir, "bad.yaml")
		require.NoError(t, os.WriteFile(bad, []byte(tc.yaml), 0600))
		for _, flags := range [][]string{{"--user-config", bad}, {"--user-config", source, "--set", tc.path + "=" + tc.value}} {
			out := filepath.Join(dir, "output")
			args := []string{"generate", "--for", "ThinkSystem-SR680a-V3-H200", "--node-selector", "test=worker", "--save-deployment-files", out, "--output", "json"}
			result, code := runCLIHelper(t, append(args, flags...)...)
			require.Equalf(t, 2, code, "%s", result)
			require.Contains(t, result, tc.path)
			require.NoDirExists(t, out)
		}
	}
	result, code := runCLIHelper(t, "discover", "--spectrum-x", "RA2.2", "--set", "profile.multirail=false", "--output", "json")
	require.Equal(t, 2, code)
	require.Contains(t, result, "requires multirail=true")
	for _, command := range []string{"discover", "generate"} {
		result, code := runCLIHelper(t, command, "--target", "dpf", "--set", "sriov.numVfs=4")
		require.Equal(t, 2, code)
		require.Contains(t, result, "--set (targets: host)")
		result, code = runCLIHelper(t, command, "--set", "sriov.numVfs=4", "--set", "sriov.numVsf=8", "--output", "json")
		require.Equal(t, 2, code)
		require.Contains(t, result, "unsupported --set path")
	}
}
