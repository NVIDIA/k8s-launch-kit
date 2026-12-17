// Copyright 2026 NVIDIA CORPORATION & AFFILIATES
//
// SPDX-License-Identifier: Apache-2.0

package preflight

import (
	"fmt"

	"github.com/nvidia/k8s-launch-kit/pkg/bundle"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// GeneratedManifestRefs builds the expected inventory only from a complete
// validated snapshot. A nil snapshot must never become an empty inventory.
func GeneratedManifestRefs(artifacts *bundle.Bundle) ([]ObjectRef, error) {
	if artifacts == nil {
		return nil, fmt.Errorf("generated artifact bundle is nil")
	}
	var refs []ObjectRef
	for _, doc := range artifacts.Documents() {
		if doc.Role() != bundle.Deployment {
			continue
		}
		obj := doc.ObjectCopy()
		refs = append(refs, ObjectRef{GVK: obj.GroupVersionKind(), Namespace: obj.GetNamespace(), Name: obj.GetName()})
	}
	return refs, nil
}

// NICDaemonOverride pins the daemon for the named policy when a plan-backed
// template needs revision reporting ahead of the catalog release.
type NICDaemonOverride struct {
	policy, version string
}

// PlanDaemonOverride reads only the desired deployment, never the live NCP.
func PlanDaemonOverride(artifacts *bundle.Bundle) NICDaemonOverride {
	var daemon NICDaemonOverride
	var usesPlan bool
	for _, doc := range artifacts.Documents() {
		if doc.Role() != bundle.Deployment {
			continue
		}
		ref := doc.Ref()
		switch ref.Group + "/" + ref.Kind {
		case "configuration.net.nvidia.com/NicConfigurationTemplate":
			plan, _, _ := unstructured.NestedString(doc.ObjectCopy().Object, "spec", "planRef")
			usesPlan = usesPlan || plan != ""
		case "mellanox.com/NicClusterPolicy":
			if daemon.policy != "" {
				return NICDaemonOverride{} // No unique policy to override.
			}
			daemon.policy = ref.Name
			daemon.version, _, _ = unstructured.NestedString(doc.ObjectCopy().Object, "spec", "nicConfigurationOperator", "configurationDaemon", "version")
		}
	}
	if !usesPlan {
		return NICDaemonOverride{}
	}
	return daemon
}

// ComponentVersion leaves every other component pinned to its release.
func (d NICDaemonOverride) ComponentVersion(policy, section, catalog string) string {
	if section == "nicConfigurationOperator.configurationDaemon" && policy == d.policy && d.version != "" {
		return d.version
	}
	return catalog
}
