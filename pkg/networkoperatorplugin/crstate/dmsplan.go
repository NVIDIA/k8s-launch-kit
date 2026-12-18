// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: Apache-2.0

package crstate

import (
	"context"
	"crypto/sha256"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
)

var dmsPlanGVK = schema.GroupVersionKind{Group: "dms.nvidia.com", Version: "v1alpha1", Kind: "DMSPlanParams"}

func matchingPlanRef(desired, live *unstructured.Unstructured, field string) (string, bool) {
	want, _, err := unstructured.NestedString(desired.Object, "spec", field)
	if err != nil {
		return "", false
	}
	got, _, err := unstructured.NestedString(live.Object, "spec", field)
	return want, err == nil && want == got
}

// The Network Operator checks selector exclusivity. Spectrum-X separately
// resolves host bindings and records the digest of the blueprint it read.
func dmsPlanValidator(ctx context.Context, c client.Client, obj *unstructured.Unstructured) (Result, error) {
	_, result, err := currentPlanRevision(ctx, c, client.ObjectKeyFromObject(obj), obj)
	return result, err
}

// NCO records the plan UID, generation and blueprint SHA-256 together after
// runtime apply. Recheck the live inputs when validating the NICs, since a
// same-name update leaves the template and NicDevice generations unchanged.
func currentPlanRevision(ctx context.Context, c client.Client, key client.ObjectKey, desired *unstructured.Unstructured) (string, Result, error) {
	src := "DMSPlanParams/" + key.Name
	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(dmsPlanGVK)
	if err := c.Get(ctx, key, live); err != nil {
		if apierrors.IsNotFound(err) {
			return "", Result{State: StateNotDeployed, Reason: "plan not found", Source: src}, nil
		}
		return "", Result{State: StateError, Reason: err.Error(), Source: src}, err
	}
	if desired != nil && !apiequality.Semantic.DeepEqual(live.Object["spec"], desired.Object["spec"]) {
		return "", Result{State: StateInProgress, Reason: "waiting for desired plan spec", Source: src}, nil
	}
	var plan struct {
		Spec struct {
			BlueprintRef string `json:"blueprintRef"`
		} `json:"spec"`
		Status struct {
			Conditions      []metav1.Condition `json:"conditions"`
			BlueprintDigest string             `json:"blueprintDigest"`
		} `json:"status"`
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(live.Object, &plan); err != nil {
		return "", Result{State: StateError, Reason: err.Error(), Source: src}, err
	}
	for _, name := range []string{"NodeSelectorExclusive", "Resolved"} {
		cond := meta.FindStatusCondition(plan.Status.Conditions, name)
		if cond == nil || cond.ObservedGeneration != live.GetGeneration() {
			return "", Result{State: StateInProgress, Reason: "waiting for current " + name + " condition", Source: src}, nil
		}
		if cond.Status != metav1.ConditionTrue {
			state := StateInProgress
			if cond.Status == metav1.ConditionFalse && (name == "NodeSelectorExclusive" || cond.Reason == "InvalidInput" || cond.Reason == "NoMatchingNodes") {
				state = StateError
			}
			return "", Result{State: state, Reason: name + ": " + cond.Reason, Source: src}, nil
		}
	}
	// Updating only the ConfigMap does not change the plan generation.
	cm := &corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: key.Namespace, Name: plan.Spec.BlueprintRef}, cm); err != nil {
		if apierrors.IsNotFound(err) {
			return "", Result{State: StateInProgress, Reason: "waiting for blueprint ConfigMap", Source: src}, nil
		}
		return "", Result{State: StateError, Reason: err.Error(), Source: src}, err
	}
	data := cm.Data[config.DMSBlueprintKey]
	if data == "" || fmt.Sprintf("%x", sha256.Sum256([]byte(data))) != plan.Status.BlueprintDigest {
		return "", Result{State: StateInProgress, Reason: "waiting for current blueprint bindings", Source: src}, nil
	}
	if live.GetUID() == "" || live.GetGeneration() <= 0 {
		return "", Result{State: StateError, Reason: "missing plan UID or generation", Source: src}, nil
	}
	revision := fmt.Sprintf("%s:%d:%s", live.GetUID(), live.GetGeneration(), plan.Status.BlueprintDigest)
	return revision, Result{State: StateSuccess, Reason: "host bindings resolved", Source: src}, nil
}

// A plan can be current for a different revision of a same-named blueprint.
// Compare the bundle's bytes separately from the controller's live digest.
func configMapValidator(ctx context.Context, c client.Client, obj *unstructured.Unstructured) (Result, error) {
	if _, blueprint := obj.GetLabels()[config.DMSBlueprintLabel]; !blueprint {
		return DefaultExistenceValidator(ctx, c, obj)
	}
	src := "ConfigMap/" + obj.GetName()
	want, _, err := unstructured.NestedString(obj.Object, "data", config.DMSBlueprintKey)
	if err != nil || want == "" {
		return Result{State: StateError, Reason: "missing or invalid blueprint.yaml", Source: src}, nil
	}
	live := &corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(obj), live); err != nil {
		if apierrors.IsNotFound(err) {
			return Result{State: StateNotDeployed, Reason: "blueprint not found", Source: src}, nil
		}
		return Result{State: StateError, Reason: err.Error(), Source: src}, err
	}
	if live.Data[config.DMSBlueprintKey] != want {
		return Result{State: StateInProgress, Reason: "waiting for desired blueprint", Source: src}, nil
	}
	return Result{State: StateSuccess, Reason: "blueprint matches", Source: src}, nil
}
