// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: Apache-2.0

package configflags

import (
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/require"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/nvidia/k8s-launch-kit/pkg/options"
)

func TestSetAssignments(t *testing.T) {
	collect := func(scope Scope, args ...string) (*config.LaunchKitConfig, error) {
		t.Helper()
		var opts options.Options
		flags := pflag.NewFlagSet(string(scope), pflag.ContinueOnError)
		require.NoError(t, Bind(flags, &opts, scope))
		if err := flags.Parse(args); err != nil {
			return nil, err
		}
		if err := Collect(flags, &opts); err != nil {
			return nil, err
		}
		cfg := &config.LaunchKitConfig{}
		return cfg, config.ApplyOverrides(cfg, opts.ConfigInputs.Overrides)
	}
	cfg, err := collect(ScopeGenerate, "--set", "sriov.numVfs=7", "--set", "sriov.numVfs=0",
		"--set", "profile.multirail=false", "--set", "sriov.resourceName=001=a,b",
		"--set", "maintenance.maxUnavailable=25%", "--set", "networkOperator.imagePullSecrets=[]",
		"--set", `networkNamespaces=["training","inference"]`)
	require.NoError(t, err)
	require.Zero(t, cfg.Sriov.NumVfs)
	require.True(t, cfg.Profile.MultirailSet)
	require.False(t, cfg.Profile.Multirail)
	require.Equal(t, "001=a,b", cfg.Sriov.ResourceName)
	require.Equal(t, "25%", cfg.Maintenance.MaxUnavailable.String())
	require.Equal(t, []string{}, cfg.NetworkOperator.ImagePullSecrets)
	require.Equal(t, []string{"training", "inference"}, cfg.NetworkNamespaces)

	for _, args := range [][]string{
		{"--set", "bad"}, {"--set", "=4"}, {"--set", "sriov.numVsf=16"},
		{"--set", "sriov.numVfs=8.5", "--set", "sriov.numVfs=4"},
		{"--set", "sriov.numVfs=9223372036854775808"}, {"--set", "profile.multirail=1"},
		{"--set", "maintenance.maxUnavailable=2147483648"}, {"--set", "maintenance.maxUnavailable=1.5%"},
		{"--set", "networkNamespaces=null"}, {"--set", "networkNamespaces=[null]"},
		{"--set", "networkNamespaces=[1]"}, {"--set", "networkNamespaces=[] trailing"},
		{"--set", "networkNamespaces[0]=ns"}, {"--set", "clusterConfig=[]"},
		{"--set", "profile.multirail=false", "--multirail"}, {"--multirail", "--set", "profile.multirail=false"},
		{"--network-namespaces=one", "--set", "networkNamespaces=[]"},
		{"--image-pull-secrets=foo", "--set", "networkOperator.imagePullSecrets=[]"},
	} {
		_, err := collect(ScopeGenerate, args...)
		require.ErrorContains(t, err, "--set", "%q", args)
	}
	_, err = collect(ScopeDiscover, "--set", "networkNamespaces=[]")
	require.ErrorContains(t, err, "networkNamespaces")
	_, err = collect(ScopeValidate, "--set", "sriov.numVfs=8")
	require.ErrorContains(t, err, "unknown flag")
}
