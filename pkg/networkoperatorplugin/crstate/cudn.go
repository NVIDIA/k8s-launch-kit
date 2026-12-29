// Copyright 2026 NVIDIA CORPORATION & AFFILIATES
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//
// SPDX-License-Identifier: Apache-2.0

package crstate

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	cudnGroup            = "k8s.ovn.org"
	cudnVersion          = "v1"
	cudnKind             = "ClusterUserDefinedNetwork"
	cudnConditionCreated = "NetworkCreated"
)

// cudnValidator reads the OVN-Kubernetes `NetworkCreated` condition. OVN-K
// sets it to True once a NetworkAttachmentDefinition exists in every selected
// namespace, and to False (with a reason/message) when it cannot create them,
// for example because a namespace already holds a conflicting NAD.
//
// A CUDN with no conditions yet has not been reconciled: in-progress. When a
// condition carries observedGeneration (standard metav1.Condition field) and it
// is older than metadata.generation, the condition describes a previous spec
// (for example before a namespaceSelector change) and is treated as in-progress.
// Some OVN-Kubernetes versions do not populate observedGeneration; the check is
// then skipped, and `l8k deploy` relies on its resourceVersion observation gate.
func cudnValidator(ctx context.Context, c client.Client, obj *unstructured.Unstructured) (Result, error) {
	src := fmt.Sprintf("%s/%s", obj.GetKind(), obj.GetName())

	live := &unstructured.Unstructured{}
	live.SetGroupVersionKind(obj.GroupVersionKind())
	if err := c.Get(ctx, types.NamespacedName{Name: obj.GetName()}, live); err != nil {
		if apierrors.IsNotFound(err) {
			return Result{State: StateNotDeployed, Reason: "not found in cluster", Source: src}, nil
		}
		return Result{State: StateError, Reason: fmt.Sprintf("get error: %v", err), Source: src}, err
	}

	conditions, _, _ := unstructured.NestedSlice(live.Object, "status", "conditions")
	for _, raw := range conditions {
		cond, ok := raw.(map[string]any)
		if !ok || cond["type"] != cudnConditionCreated {
			continue
		}
		if observed, ok := cond["observedGeneration"].(int64); ok && observed > 0 && observed < live.GetGeneration() {
			return Result{
				State:  StateInProgress,
				Reason: fmt.Sprintf("%s reflects generation %d, waiting for generation %d", cudnConditionCreated, observed, live.GetGeneration()),
				Source: src,
			}, nil
		}
		status, _ := cond["status"].(string)
		reason, _ := cond["reason"].(string)
		message, _ := cond["message"].(string)
		switch status {
		case "True":
			return Result{State: StateSuccess, Reason: cudnConditionCreated, Source: src}, nil
		case "False":
			detail := message
			if detail == "" {
				detail = reason
			}
			if detail == "" {
				detail = cudnConditionCreated + "=False"
			}
			// OVN-K reports False transiently while it is still creating
			// NADs, so callers may poll under their own bounded policy.
			return Result{State: StateError, Reason: detail, Source: src, Retryable: true}, nil
		}
	}
	return Result{State: StateInProgress, Reason: "waiting for OVN-Kubernetes to report " + cudnConditionCreated, Source: src}, nil
}

func registerCUDNValidators(r *Registry) {
	r.Register(schema.GroupVersionKind{Group: cudnGroup, Version: cudnVersion, Kind: cudnKind}, cudnValidator)
}
