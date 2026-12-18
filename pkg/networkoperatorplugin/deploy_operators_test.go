// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: Apache-2.0

package networkoperatorplugin

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/nvidia/k8s-launch-kit/pkg/bundle"
	"github.com/nvidia/k8s-launch-kit/pkg/config"
	pkgerrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	"github.com/nvidia/k8s-launch-kit/pkg/hostplatform"
	"github.com/nvidia/k8s-launch-kit/pkg/ui"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	testOperatorNamespaceDoc = "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: nvidia-network-operator\n"
	testOperatorGroupDoc     = "apiVersion: operators.coreos.com/v1\nkind: OperatorGroup\nmetadata:\n  name: nvidia-network-operator\n  namespace: nvidia-network-operator\nspec:\n  targetNamespaces: [\"nvidia-network-operator\"]\n"
	testSubscriptionDoc      = "apiVersion: operators.coreos.com/v1alpha1\nkind: Subscription\nmetadata:\n  name: nvidia-network-operator\n  namespace: nvidia-network-operator\nspec:\n  name: nvidia-network-operator\n"
	testNicClusterPolicyDoc  = "apiVersion: mellanox.com/v1alpha1\nkind: NicClusterPolicy\nmetadata:\n  name: nic-cluster-policy\n"
)

// TestOperatorReadinessErrorHintsWhenManaged verifies the deploy-time operator
// check is augmented with how to apply the generated install artifacts.
func TestOperatorReadinessErrorHintsWhenManaged(t *testing.T) {
	cfg := &config.LaunchKitConfig{OCPOperatorInstall: &config.OCPOperatorInstallConfig{Manage: true}}
	cause := errors.New("OpenShift nvidia-network-operator is not installed in nvidia-network-operator")

	err := operatorReadinessError(cause, cfg)
	require.Error(t, err)
	var se *pkgerrors.StructuredError
	require.ErrorAs(t, err, &se)
	assert.Contains(t, se.Suggestion, "Apply the generated operator-install artifacts")
	assert.ErrorIs(t, err, cause)
}

// TestOperatorReadinessErrorUnchangedWhenUnmanaged verifies the error is returned
// as-is when --manage-operators did not generate install artifacts.
func TestOperatorReadinessErrorUnchangedWhenUnmanaged(t *testing.T) {
	cause := errors.New("boom")
	assert.Equal(t, cause, operatorReadinessError(cause, &config.LaunchKitConfig{}))
	assert.Nil(t, operatorReadinessError(nil, &config.LaunchKitConfig{OCPOperatorInstall: &config.OCPOperatorInstallConfig{Manage: true}}))
}

// TestPrepareDeploymentObjectsExcludesOperatorInstall verifies the OLM install
// artifacts are classified apart from the apply loop, not into selected.others.
func TestPrepareDeploymentObjectsExcludesOperatorInstall(t *testing.T) {
	artifacts, err := bundle.FromFiles([]bundle.File{
		{Name: "00-operator-namespaces.yaml", Content: testOperatorNamespaceDoc},
		{Name: "00-operatorgroups.yaml", Content: testOperatorGroupDoc},
		{Name: "00-subscriptions.yaml", Content: testSubscriptionDoc},
		{Name: "10-nicclusterpolicy.yaml", Content: testNicClusterPolicyDoc},
	})
	require.NoError(t, err)

	selected, err := prepareDeploymentObjects(artifacts, true)
	require.NoError(t, err)
	assert.Len(t, selected.operatorInstall, 3, "install artifacts are classified separately")
	assert.Empty(t, selected.others, "install artifacts do not enter the apply loop")
	require.NotNil(t, selected.ncp)
}

// TestValidateBundleSkipsOperatorInstall verifies install artifacts are not
// validated as deployed state, since deploy does not apply them.
func TestValidateBundleSkipsOperatorInstall(t *testing.T) {
	artifacts, err := bundle.FromFiles([]bundle.File{
		{Name: "00-operator-namespaces.yaml", Content: testOperatorNamespaceDoc},
		{Name: "00-operatorgroups.yaml", Content: testOperatorGroupDoc},
		{Name: "00-subscriptions.yaml", Content: testSubscriptionDoc},
	})
	require.NoError(t, err)

	// A nil client also proves these artifacts are skipped before live reads.
	results, err := ValidateBundle(context.Background(), nil, artifacts, nil, hostplatform.OpenShift)
	require.NoError(t, err)
	assert.Empty(t, results, "install artifacts are not part of validated deployed state")
}

func TestApplyBundleRejectsStaleValuesBeforeInstallingOperators(t *testing.T) {
	artifacts, err := bundle.FromFiles([]bundle.File{
		{Name: "00-operator-namespaces.yaml", Content: testOperatorNamespaceDoc},
		{Name: "00-operatorgroups.yaml", Content: testOperatorGroupDoc},
		{Name: "00-subscriptions.yaml", Content: testSubscriptionDoc},
		{Name: "values.yaml", Content: "operator: {}\n"},
	})
	require.NoError(t, err)
	defer swapCheckOperatorsReady(func(context.Context, client.Client, *config.LaunchKitConfig, bool) error { return nil })()
	writes := 0
	count := func() error { writes++; return nil }
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error { return count() },
		Patch:  func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error { return count() },
		Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error { return count() },
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error { return count() },
		Apply:  func(context.Context, client.WithWatch, runtime.ApplyConfiguration, ...client.ApplyOption) error { return count() },
	}).Build()

	err = ApplyBundle(context.Background(), c, artifacts, DeployOptions{
		Platform: hostplatform.OpenShift, InstallOperators: true, Config: &config.LaunchKitConfig{Flavor: config.FlavorOCP},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "OpenShift deployment contains values.yaml")
	assert.Zero(t, writes, "invalid bundle is rejected before any cluster write")
}

func swapCheckOperatorsReady(fn func(context.Context, client.Client, *config.LaunchKitConfig, bool) error) func() {
	old := checkOperatorsReady
	checkOperatorsReady = fn
	return func() { checkOperatorsReady = old }
}

func swapOperatorReadyPollInterval(d time.Duration) func() {
	old := operatorReadyPollInterval
	operatorReadyPollInterval = d
	return func() { operatorReadyPollInterval = old }
}

func operatorInstallArtifacts(ns string) []*unstructured.Unstructured {
	return []*unstructured.Unstructured{
		ocpTestObject("v1", "Namespace", "", ns, nil),
		ocpTestObject("operators.coreos.com/v1", "OperatorGroup", ns, ns,
			map[string]interface{}{"spec": map[string]interface{}{"targetNamespaces": []interface{}{ns}}}),
		ocpTestObject("operators.coreos.com/v1alpha1", "Subscription", ns, "nvidia-network-operator",
			map[string]interface{}{"spec": map[string]interface{}{"name": "nvidia-network-operator", "channel": "v26.7"}}),
	}
}

// TestInstallOCPOperatorsAppliesAndWaits verifies the install artifacts are applied
// and the wait returns once the operators report ready.
func TestInstallOCPOperatorsAppliesAndWaits(t *testing.T) {
	ns := "nvidia-network-operator"
	c := fake.NewClientBuilder().Build()
	calls := 0
	defer swapCheckOperatorsReady(func(context.Context, client.Client, *config.LaunchKitConfig, bool) error {
		calls++
		if calls >= 2 {
			return nil
		}
		return errors.New("installing")
	})()
	defer swapOperatorReadyPollInterval(time.Millisecond)()

	err := installOCPOperators(context.Background(), c, operatorInstallArtifacts(ns),
		DeployOptions{Config: &config.LaunchKitConfig{Flavor: config.FlavorOCP}}, ui.NewSilent())
	require.NoError(t, err)
	assert.GreaterOrEqual(t, calls, 2, "polled until ready")

	sub := &unstructured.Unstructured{}
	sub.SetGroupVersionKind(schema.GroupVersionKind{Group: "operators.coreos.com", Version: "v1alpha1", Kind: "Subscription"})
	require.NoError(t, c.Get(context.Background(), client.ObjectKey{Namespace: ns, Name: "nvidia-network-operator"}, sub),
		"Subscription was applied")
}

// TestInstallOCPOperatorsTimesOut verifies the wait fails with a clear error when
// the operators never become ready before the deploy deadline.
func TestInstallOCPOperatorsTimesOut(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	defer swapCheckOperatorsReady(func(context.Context, client.Client, *config.LaunchKitConfig, bool) error {
		return errors.New("not ready")
	})()
	defer swapOperatorReadyPollInterval(time.Millisecond)()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()

	err := installOCPOperators(ctx, c, operatorInstallArtifacts("nvidia-network-operator"),
		DeployOptions{Config: &config.LaunchKitConfig{Flavor: config.FlavorOCP}}, ui.NewSilent())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not become ready")
}

func TestInstallOCPOperatorsFailsFastOnForbidden(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	calls := 0
	defer swapCheckOperatorsReady(func(context.Context, client.Client, *config.LaunchKitConfig, bool) error {
		calls++
		return fmt.Errorf("list CSVs: %w", apierrors.NewForbidden(schema.GroupResource{Group: "operators.coreos.com", Resource: "clusterserviceversions"}, "", errors.New("denied")))
	})()
	defer swapOperatorReadyPollInterval(time.Millisecond)()

	err := installOCPOperators(context.Background(), c, operatorInstallArtifacts("nvidia-network-operator"),
		DeployOptions{Config: &config.LaunchKitConfig{Flavor: config.FlavorOCP}}, ui.NewSilent())
	require.Error(t, err)
	assert.True(t, apierrors.IsForbidden(err))
	assert.Equal(t, 1, calls, "permission errors are not retried")
}

// TestInstallOCPOperatorsDryRunSkipsWait verifies dry-run does not wait for readiness.
func TestInstallOCPOperatorsDryRunSkipsWait(t *testing.T) {
	c := fake.NewClientBuilder().Build()
	calls := 0
	defer swapCheckOperatorsReady(func(context.Context, client.Client, *config.LaunchKitConfig, bool) error {
		calls++
		return nil
	})()

	err := installOCPOperators(context.Background(), c, operatorInstallArtifacts("nvidia-network-operator"),
		DeployOptions{DryRun: true, Config: &config.LaunchKitConfig{Flavor: config.FlavorOCP}}, ui.NewSilent())
	require.NoError(t, err)
	assert.Equal(t, 0, calls, "readiness wait skipped on dry-run")
}

// TestOpenShiftPolicyInstallOperatorsGated verifies the OpenShift policy only runs
// the install phase when opted in and artifacts are present.
func TestOpenShiftPolicyInstallOperatorsGated(t *testing.T) {
	calls := 0
	defer swapCheckOperatorsReady(func(context.Context, client.Client, *config.LaunchKitConfig, bool) error {
		calls++
		return nil
	})()
	ctx := context.Background()
	c := fake.NewClientBuilder().Build()
	selected := deploymentObjects{operatorInstall: operatorInstallArtifacts("nvidia-network-operator")}
	cfg := &config.LaunchKitConfig{Flavor: config.FlavorOCP}

	// Opted out: install phase is a no-op.
	require.NoError(t, openShiftDeploymentPolicy{}.installOperators(ctx, c, selected, DeployOptions{Config: cfg}))
	assert.Equal(t, 0, calls)

	// Opted in: install phase runs and waits.
	require.NoError(t, openShiftDeploymentPolicy{}.installOperators(ctx, c, selected, DeployOptions{Config: cfg, InstallOperators: true}))
	assert.Equal(t, 1, calls)

	// Kubernetes policy never installs operators.
	require.NoError(t, kubernetesDeploymentPolicy{}.installOperators(ctx, c, selected, DeployOptions{Config: cfg, InstallOperators: true}))
	assert.Equal(t, 1, calls)
}
