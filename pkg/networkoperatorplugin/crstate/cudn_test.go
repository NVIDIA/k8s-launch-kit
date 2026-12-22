// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package crstate

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func cudnWithConditions(conditions ...map[string]any) *unstructured.Unstructured {
	obj := makeUnstructured("k8s.ovn.org/v1", "ClusterUserDefinedNetwork", "", "ew-r0p0", nil)
	if len(conditions) > 0 {
		items := make([]any, 0, len(conditions))
		for _, c := range conditions {
			items = append(items, c)
		}
		_ = unstructured.SetNestedSlice(obj.Object, items, "status", "conditions")
	}
	return obj
}

func TestCUDNValidator(t *testing.T) {
	manifest := makeUnstructured("k8s.ovn.org/v1", "ClusterUserDefinedNetwork", "", "ew-r0p0", nil)
	tests := []struct {
		name      string
		live      *unstructured.Unstructured
		want      CRState
		retryable bool
	}{
		{"absent", nil, StateNotDeployed, false},
		{"no status", cudnWithConditions(), StateInProgress, false},
		{"unrelated condition only", cudnWithConditions(map[string]any{"type": "Other", "status": "True"}), StateInProgress, false},
		{"created", cudnWithConditions(map[string]any{"type": "NetworkCreated", "status": "True"}), StateSuccess, false},
		{"failed", cudnWithConditions(map[string]any{
			"type": "NetworkCreated", "status": "False", "reason": "NADConflict", "message": "NAD already exists"}), StateError, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := newClient(t)
			if test.live != nil {
				c = newClient(t, test.live)
			}
			res, err := NewDefault().Validate(context.Background(), c, manifest)
			require.NoError(t, err)
			require.Equal(t, test.want, res.State, res.Reason)
			require.Equal(t, test.retryable, res.Retryable)
		})
	}
}

func TestCUDNNeedsObservationGate(t *testing.T) {
	require.True(t, NeedsObservationGate(schema.GroupVersionKind{Group: "k8s.ovn.org", Version: "v1", Kind: "ClusterUserDefinedNetwork"}))
}

func TestCUDNValidatorIgnoresStaleCondition(t *testing.T) {
	manifest := makeUnstructured("k8s.ovn.org/v1", "ClusterUserDefinedNetwork", "", "ew-r0p0", nil)
	stale := cudnWithConditions(map[string]any{"type": "NetworkCreated", "status": "True", "observedGeneration": int64(1)})
	stale.SetGeneration(2)
	res, err := NewDefault().Validate(context.Background(), newClient(t, stale), manifest)
	require.NoError(t, err)
	require.Equal(t, StateInProgress, res.State, res.Reason)

	current := cudnWithConditions(map[string]any{"type": "NetworkCreated", "status": "True", "observedGeneration": int64(2)})
	current.SetGeneration(2)
	res, err = NewDefault().Validate(context.Background(), newClient(t, current), manifest)
	require.NoError(t, err)
	require.Equal(t, StateSuccess, res.State, res.Reason)

	// Versions that do not publish observedGeneration keep working.
	unset := cudnWithConditions(map[string]any{"type": "NetworkCreated", "status": "True"})
	unset.SetGeneration(5)
	res, err = NewDefault().Validate(context.Background(), newClient(t, unset), manifest)
	require.NoError(t, err)
	require.Equal(t, StateSuccess, res.State, res.Reason)
}
