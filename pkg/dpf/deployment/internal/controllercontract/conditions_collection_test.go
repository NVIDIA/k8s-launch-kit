// Copyright 2026 NVIDIA CORPORATION & AFFILIATES
// SPDX-License-Identifier: Apache-2.0

package controllercontract

import "testing"

func TestConditionsCollectionDistinguishesMissingFromMalformed(t *testing.T) {
	for _, test := range []struct {
		name, requiredCode, optionalCode string
		present                          bool
		conditions                       any
	}{
		{name: "absent", requiredCode: "RESOURCE_CONDITIONS_MISSING"},
		{name: "empty list", present: true, conditions: []any{}},
		{name: "condition map", present: true, conditions: map[string]any{"Ready": "invalid"}, requiredCode: "RESOURCE_STATUS_INVALID", optionalCode: "RESOURCE_STATUS_INVALID"},
		{name: "scalar", present: true, conditions: "invalid", requiredCode: "RESOURCE_STATUS_INVALID", optionalCode: "RESOURCE_STATUS_INVALID"},
		{name: "scalar list entry", present: true, conditions: []any{"invalid"}, requiredCode: "RESOURCE_STATUS_INVALID", optionalCode: "RESOURCE_STATUS_INVALID"},
		{name: "invalid condition field", present: true, conditions: []any{map[string]any{"type": "Ready", "status": int64(1)}}, requiredCode: "RESOURCE_STATUS_INVALID", optionalCode: "RESOURCE_STATUS_INVALID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			status := map[string]any{}
			if test.present {
				status["conditions"] = test.conditions
			}
			object := dpfObject("DPUDevice", status)
			_, required := listConditions(object)
			_, optional := optionalConditions(object)
			if required.ReasonCode != test.requiredCode || optional.ReasonCode != test.optionalCode {
				t.Fatalf("required=%+v optional=%+v", required, optional)
			}
			if required.Ready != (test.requiredCode == "") || optional.Ready != (test.optionalCode == "") {
				t.Fatalf("invalid condition collection accepted: required=%+v optional=%+v", required, optional)
			}
		})
	}
}

func TestWorkloadConditionShapes(t *testing.T) {
	rules := testRules(t)
	for _, tc := range []struct {
		name       string
		conditions any
		want       string
	}{
		{"scalar", "malformed", "RESOURCE_STATUS_INVALID"},
		{"malformed list entry", []any{int64(1)}, "RESOURCE_STATUS_INVALID"},
		{"empty list", []any{}, "READINESS_CONDITION_MISSING"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := dpfObject("DPUService", map[string]any{"observedGeneration": int64(2), "conditions": tc.conditions})
			service.SetAPIVersion("svc.dpu.nvidia.com/v1alpha1")
			if got := rules.ValidationWorkloadReadiness(service); got.Ready || got.ReasonCode != tc.want {
				t.Errorf("service readiness = %+v, want %s", got, tc.want)
			}
			shard := dpfObject("NodeServiceInterfaces", map[string]any{
				"observedGeneration": int64(2),
				"conditions":         []any{conditionMap("Ready", "True", "Success", 2), conditionMap("NodeServiceInterfacesReconciled", "True", "Success", 2)},
				"interfaceStatuses":  []any{map[string]any{"name": "selected", "conditions": tc.conditions}},
			})
			shard.SetAPIVersion("svc.dpu.nvidia.com/v1alpha1")
			if got := rules.ValidationNSIEntryReady(shard, "selected"); got.Ready || got.ReasonCode != tc.want {
				t.Errorf("selected interface readiness = %+v, want %s", got, tc.want)
			}
		})
	}
}
