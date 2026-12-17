// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package networkoperatorplugin

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/nvidia/k8s-launch-kit/pkg/config"

	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const spectrumXTemplateCRD = "nicconfigurationtemplates.configuration.net.nvidia.com"

func isDMSPlan(obj *unstructured.Unstructured) bool {
	return obj.GetAPIVersion() == "dms.nvidia.com/v1alpha1" && obj.GetKind() == "DMSPlanParams"
}

// Standalone bundles can use different filenames. Only move the referenced
// ConfigMaps and plans ahead of the other manifests, preserving their order.
func orderDMSInputs(objects []*unstructured.Unstructured) []*unstructured.Unstructured {
	var plans, blueprints, rest []*unstructured.Unstructured
	refs := make(map[client.ObjectKey]bool)
	for _, obj := range objects {
		if isDMSPlan(obj) {
			plans = append(plans, obj)
			name, _, _ := unstructured.NestedString(obj.Object, "spec", "blueprintRef")
			refs[client.ObjectKey{Namespace: obj.GetNamespace(), Name: name}] = true
		}
	}
	if len(plans) == 0 {
		return objects
	}
	for _, obj := range objects {
		switch {
		case isDMSPlan(obj):
			continue
		case obj.GetAPIVersion() == "v1" && obj.GetKind() == "ConfigMap" && refs[client.ObjectKeyFromObject(obj)]:
			blueprints = append(blueprints, obj)
		default:
			rest = append(rest, obj)
		}
	}
	return slices.Concat(blueprints, plans, rest)
}

// validateSpectrumXDeploymentAPI checks the bundle's requirements against the
// live CRD after NCP reconciliation has installed or upgraded it. Inspecting the
// manifests also protects standalone deploy without a resolved-config sidecar.
func validateSpectrumXDeploymentAPI(ctx context.Context, kubeClient client.Client, objects []*unstructured.Unstructured) error {
	checked := make(map[string]bool)
	for _, obj := range objects {
		if obj == nil {
			continue
		}
		gvk := obj.GroupVersionKind()
		var crdName, field string
		switch gvk.Group + "/" + gvk.Kind {
		case "dms.nvidia.com/DMSPlanParams":
			crdName, field = "dmsplanparams.dms.nvidia.com", "spec.blueprintRef"
		case "spectrumx.nvidia.com/SpectrumXRailPoolConfig":
			if _, found, err := unstructured.NestedString(obj.Object, "spec", "dmsPlanParamsRef"); err != nil {
				return err
			} else if !found {
				continue
			}
			crdName, field = "spectrumxrailpoolconfigs.spectrumx.nvidia.com", "spec.dmsPlanParamsRef"
		case "configuration.net.nvidia.com/NicConfigurationTemplate":
			crdName = spectrumXTemplateCRD
			if _, found, err := unstructured.NestedString(obj.Object, "spec", "planRef"); err != nil {
				return err
			} else if found {
				field = "spec.planRef"
			} else {
				ra, _, err := unstructured.NestedString(obj.Object, "spec", "template", "spectrumXOptimized", "version")
				if err != nil {
					return fmt.Errorf("inspect %s Spectrum-X version: %w", obj.GetName(), err)
				}
				_, hasPlatform, err := unstructured.NestedString(obj.Object, "spec", "template", "spectrumXOptimized", "platformType")
				if err != nil {
					return fmt.Errorf("inspect %s Spectrum-X platformType: %w", obj.GetName(), err)
				}
				if !config.SpectrumXUsesDospcx(ra) && !hasPlatform {
					continue
				}
				field = "spec.template.spectrumXOptimized.platformType"
			}
		default:
			continue
		}
		key := gvk.String() + "/" + field
		if checked[key] {
			continue
		}
		if err := requireSpectrumXField(ctx, kubeClient, crdName, gvk.Version, field); err != nil {
			return err
		}
		checked[key] = true
	}
	return nil
}

func requireSpectrumXField(ctx context.Context, kubeClient client.Client, crdName, version, path string) error {
	if kubeClient == nil {
		return fmt.Errorf("a Kubernetes client is required to verify %s in %s", path, crdName)
	}
	crd := &apiextv1.CustomResourceDefinition{}
	if err := kubeClient.Get(ctx, client.ObjectKey{Name: crdName}, crd); err != nil {
		return fmt.Errorf("cannot verify %s in CRD %s: %w", path, crdName, err)
	}
	for _, v := range crd.Spec.Versions {
		if v.Name != version || !v.Served || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
			continue
		}
		field := *v.Schema.OpenAPIV3Schema
		for _, key := range strings.Split(path, ".") {
			field = field.Properties[key]
		}
		if field.Type == "string" {
			return nil
		}
	}
	return fmt.Errorf("installed CRD %s does not serve %s with string field %s; install compatible operators and matching CRDs", crdName, version, path)
}
