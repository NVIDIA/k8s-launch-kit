// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: Apache-2.0

package crstate

import (
	"context"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestDMSPlanReadiness(t *testing.T) {
	registry := NewDefault()
	require.True(t, NeedsObservationGate(dmsPlanGVK))
	desired := makeUnstructured("dms.nvidia.com/v1alpha1", "DMSPlanParams", "ns", "plan", map[string]any{"spec/blueprintRef": "blueprint"})
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "blueprint", Namespace: "ns"}, Data: map[string]string{"blueprint.yaml": "example"}}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("example")))
	for _, tc := range []struct {
		name                                string
		gen                                 int64
		exclusive, resolved, reason, digest string
		expected                            CRState
	}{
		{"current", 2, "True", "True", "BindingsResolved", digest, StateSuccess},
		{"pending", 2, "True", "False", "PendingBindings", digest, StateInProgress},
		{"old generation", 1, "True", "True", "BindingsResolved", digest, StateInProgress},
		{"overlapping selectors", 2, "False", "True", "BindingsResolved", digest, StateError},
		{"invalid blueprint", 2, "True", "False", "InvalidInput", digest, StateError},
		{"updated ConfigMap", 2, "True", "True", "BindingsResolved", "old", StateInProgress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := desired.DeepCopy()
			live.SetUID("plan-uid")
			live.SetGeneration(2)
			live.Object["status"] = map[string]any{"blueprintDigest": tc.digest, "conditions": []any{
				map[string]any{"type": "NodeSelectorExclusive", "status": tc.exclusive, "observedGeneration": int64(2)},
				map[string]any{"type": "Resolved", "status": tc.resolved, "reason": tc.reason, "observedGeneration": tc.gen},
			}}
			result, err := registry.Validate(context.Background(), newClient(t, live, cm), desired)
			require.NoError(t, err)
			require.Equal(t, tc.expected, result.State)
		})
	}
}

func TestPlanReferencesMustConverge(t *testing.T) {
	template := nicTemplateManifest(nicopKindConfigurationTemplate, "tpl", "ns", nil)
	unstructured.RemoveNestedField(template.Object, "spec", "template")
	require.NoError(t, unstructured.SetNestedField(template.Object, "plan", "spec", "planRef"))
	device := makeUnstructured(nicopAPIVersion, "NicDevice", "ns", "dev", map[string]any{"spec/configuration/planRef": "stale"})
	ok, _ := deviceSpecReflectsTemplate(device, template, templateKindConfiguration)
	require.False(t, ok)
	require.NoError(t, unstructured.SetNestedField(device.Object, "plan", "spec", "configuration", "planRef"))
	ok, _ = deviceSpecReflectsTemplate(device, template, templateKindConfiguration)
	require.True(t, ok)
	pool := spcxManifest("rails", "ns")
	require.NoError(t, unstructured.SetNestedField(pool.Object, "plan", "spec", "dmsPlanParamsRef"))
	old := pool.DeepCopy()
	require.NoError(t, unstructured.SetNestedField(old.Object, "stale", "spec", "dmsPlanParamsRef"))
	require.NoError(t, unstructured.SetNestedField(old.Object, "Succeeded", "status", "syncStatus"))
	result, err := NewDefault().Validate(context.Background(), newClient(t, old), pool)
	require.NoError(t, err)
	require.Equal(t, StateInProgress, result.State)
}

func TestBlueprintContentReadiness(t *testing.T) {
	registry := NewDefault()
	obj := makeUnstructured("v1", "ConfigMap", "ns", "blueprint", map[string]any{"data/blueprint.yaml": "desired"})
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "blueprint", Namespace: "ns"}, Data: map[string]string{"blueprint.yaml": "old"}}
	check := func(expected CRState) {
		t.Helper()
		result, err := registry.Validate(context.Background(), newClient(t, cm), obj)
		require.NoError(t, err)
		require.Equal(t, expected, result.State)
	}
	check(StateSuccess) // ordinary ConfigMap
	obj.SetLabels(map[string]string{"network.nvidia.com/dms.blueprint": ""})
	check(StateInProgress)
	cm.Data["blueprint.yaml"] = "desired"
	check(StateSuccess)
}

func TestPlanRevisionOnEveryMatchedDevice(t *testing.T) {
	manifest := nicTemplateManifest(nicopKindConfigurationTemplate, "tpl", "ns", nil)
	unstructured.RemoveNestedField(manifest.Object, "spec", "template")
	require.NoError(t, unstructured.SetNestedField(manifest.Object, "plan", "spec", "planRef"))
	live := withMatchedDevices(manifest.DeepCopy(), "nic-a", "nic-b")
	plan := makeUnstructured("dms.nvidia.com/v1alpha1", "DMSPlanParams", "ns", "plan", map[string]any{"spec/blueprintRef": "blueprint"})
	plan.SetUID("plan-uid")
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "blueprint", Namespace: "ns"}, Data: map[string]string{"blueprint.yaml": "initial"}}
	resolve := func(gen int64) string {
		plan.SetGeneration(gen)
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(cm.Data["blueprint.yaml"])))
		plan.Object["status"] = map[string]any{"blueprintDigest": digest, "conditions": []any{
			map[string]any{"type": "NodeSelectorExclusive", "status": "True", "observedGeneration": gen},
			map[string]any{"type": "Resolved", "status": "True", "observedGeneration": gen},
		}}
		return fmt.Sprintf("%s:%d:%s", plan.GetUID(), gen, digest)
	}
	first := resolve(1)
	newDevice := func(name, pci string) *unstructured.Unstructured {
		dev := nicDevice(name, "ns", "node", []map[string]any{port(pci)}, false, false,
			[]map[string]any{conditionWithGeneration("ConfigUpdateInProgress", "False", "UpdateSuccessful", "", 4)})
		dev.SetGeneration(4)
		require.NoError(t, unstructured.SetNestedField(dev.Object, "plan", "spec", "configuration", "planRef"))
		dev.SetAnnotations(map[string]string{appliedPlanRevisionAnnotation: first})
		return dev
	}
	a, b := newDevice("nic-a", "0000:1a:00.0"), newDevice("nic-b", "0000:1b:00.0")
	check := func(expected CRState) Result {
		t.Helper()
		result, err := NewDefault().Validate(context.Background(), newClient(t, live, plan, cm, a, b), manifest)
		require.NoError(t, err)
		require.Equal(t, expected, result.State, result.Reason)
		return result
	}
	missing, err := NewDefault().Validate(context.Background(), newClient(t, live, a, b), manifest)
	require.NoError(t, err)
	require.Equal(t, StateInProgress, missing.State)
	check(StateSuccess)

	// A resolved plan can change while the device generations and conditions stay unchanged.
	require.NoError(t, unstructured.SetNestedField(plan.Object, "true", "spec", "parameters", "SP_XGS"))
	second := resolve(2)
	check(StateInProgress)
	a.SetAnnotations(map[string]string{appliedPlanRevisionAnnotation: second})
	check(StateInProgress)
	b.SetAnnotations(a.GetAnnotations())
	check(StateSuccess)

	cm.Data["blueprint.yaml"] = "updated"
	check(StateInProgress)
	third := resolve(2)
	check(StateInProgress)
	a.SetAnnotations(map[string]string{appliedPlanRevisionAnnotation: third})
	b.SetAnnotations(a.GetAnnotations())
	check(StateSuccess)

	plan.SetUID("recreated")
	resolve(2)
	check(StateInProgress)
	b.SetAnnotations(nil)
	require.Contains(t, check(StateError).Reason, "applied-plan-revision")
	// Never hide the device's own terminal error behind a stale revision.
	failed := conditionWithGeneration("ConfigUpdateInProgress", "False", "RuntimeConfigUpdateFailed", "apply failed", 4)
	require.NoError(t, unstructured.SetNestedSlice(b.Object, []any{failed}, "status", "conditions"))
	require.Contains(t, check(StateError).Reason, "apply failed")
}
