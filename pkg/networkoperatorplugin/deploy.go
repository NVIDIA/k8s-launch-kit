// Copyright 2025 NVIDIA CORPORATION & AFFILIATES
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

package networkoperatorplugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nvidia/k8s-launch-kit/pkg/bundle"
	"github.com/nvidia/k8s-launch-kit/pkg/config"
	pkgerrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	"github.com/nvidia/k8s-launch-kit/pkg/hostplatform"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/crstate"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/preflight"
	"github.com/nvidia/k8s-launch-kit/pkg/profiles"
	"github.com/nvidia/k8s-launch-kit/pkg/ui"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// defaultHelmInstallTimeout caps the helm install/upgrade wait when the
// caller doesn't supply a budget via DeployOptions.HelmTimeout. Kept on the
// higher side because the upstream chart's Wait covers the operator pod
// rollout, which on slow networks can take a few minutes.
const defaultHelmInstallTimeout = 10 * time.Minute

// DeployOptions bundles the knobs that `ApplyManifestsFromDir` needs beyond
// the manifest directory itself. Keeping them in one struct keeps the
// callsite readable as Phase 0 (helm install) and the existing four phases
// grow more parameters over time.
type DeployOptions struct {
	// Platform is selected once after config resolution and retained during retries.
	Platform hostplatform.Selection
	Config   *config.LaunchKitConfig
	// LaunchKitVersion is applied to resources rendered by Helm.
	LaunchKitVersion string

	// DryRun threads through to server-side dry-run for apply and to
	// action.Install.DryRun / action.Upgrade.DryRun for helm.
	DryRun bool
	// OverwriteExisting, when true, promotes the helm install path to
	// `helm upgrade --install` when a release already exists in the target
	// namespace with different user-supplied values. When false (default),
	// a value-conflict surfaces as an error pointing at this flag.
	OverwriteExisting bool
	// SkipHelmChart disables both Network Operator Helm installation and the
	// Helm-specific deploy preflight checks. Manifest apply and component/
	// stray-resource preflight checks remain enabled.
	SkipHelmChart bool
	// InstallOperators opts into applying the generated OLM install artifacts
	// (Namespace, OperatorGroup, Subscription) and waiting for the operators to
	// become ready before the rest of the deploy. Off by default: install
	// artifacts are excluded and the operators must already be installed.
	InstallOperators bool
	// RestConfig is required for Phase 0. When nil, Phase 0 is skipped
	// (backward-compatible: lets users keep managing the chart out-of-band).
	RestConfig *rest.Config
	// NetworkOperator carries the helm-install metadata: chart version
	// (from Version, "v" prefix stripped), repo URL, and namespace. When
	// nil or HelmRepoURL is empty, Phase 0 is skipped.
	NetworkOperator *config.NetworkOperatorConfig
	// DOCAVersion is the catalog's docaDriver.version, used by the
	// preflight component-versions check to compare against the
	// ofedDriver section of NicClusterPolicy / NicNodePolicy. Empty when
	// no release is pinned; the component check soft-skips its DOCA rows
	// in that case.
	DOCAVersion string
	// HelmTimeout caps the helm install/upgrade Wait. Zero means use
	// defaultHelmInstallTimeout. The deploy-wide timeout (set on ctx by
	// the caller) is the absolute ceiling for the entire run.
	HelmTimeout time.Duration
}

// deployPollInterval is the cadence of the state-machine deploy loop's
// polling between Validate calls. Matches the historical 3-second wait
// helper cadence so logs feel familiar.
const deployPollInterval = 3 * time.Second

// nicInterfaceNameTemplateReconcileTimeout bounds the retry window after a
// NicInterfaceNameTemplate first reports InterfaceNameMismatch. Initial NIC
// discovery and other ordinary in-progress states remain governed only by the
// deploy-wide context. A shorter deploy-wide context deadline still wins.
const nicInterfaceNameTemplateReconcileTimeout = 5 * time.Minute

// cudnReconcileTimeout bounds the retry window after OVN-Kubernetes reports
// NetworkCreated=False. The condition flips to False transiently while the
// NetworkAttachmentDefinitions are being created, so a failure is only
// terminal once it persists for this long.
const cudnReconcileTimeout = 2 * time.Minute

// appliedManifest pairs immutable desired intent for an applied "other" manifest with the
// information phase 4 needs to gate on controller observation:
// awaitObservationAfterRV holds the resourceVersion the server
// returned from our Patch when the apply bumped .metadata.generation
// (spec changed). The verify loop refuses to trust the live status
// until the live resourceVersion has advanced past that value —
// otherwise a re-deploy with new config would see the controller's
// stale `status: ready` from the previous reconcile and declare
// success before the operator had even noticed the new spec.
type appliedManifest struct {
	desired                 *unstructured.Unstructured
	awaitObservationAfterRV string
}

// DeployProfile is a thin wrapper that preserves the existing plugin call
// shape (profile arg unused). Delegates to ApplyManifestsFromDir, supplying
// the Phase 0 helm-install metadata from the plugin's own fields (populated
// by the launcher after ApplyOptionsToConfig has settled the config).
func (p *NetworkOperatorPlugin) DeployProfile(ctx context.Context, profile *profiles.Profile, kubeClient client.Client, manifestsDir string) error {
	_ = profile
	opts, err := p.deployOptions()
	if err != nil {
		return err
	}
	return ApplyManifestsFromDir(ctx, kubeClient, manifestsDir, opts)
}

func (p *NetworkOperatorPlugin) DeployBundle(ctx context.Context, kubeClient client.Client, artifacts *bundle.Bundle) error {
	opts, err := p.deployOptions()
	if err != nil {
		return err
	}
	return ApplyBundle(ctx, kubeClient, artifacts, opts)
}

func (p *NetworkOperatorPlugin) deployOptions() (DeployOptions, error) {
	var flavor string
	if p.LaunchKitConfig != nil {
		flavor = p.LaunchKitConfig.Flavor
	}
	platform, err := hostplatform.Select(flavor)
	if err != nil {
		return DeployOptions{}, err
	}
	return DeployOptions{
		Platform:          platform,
		Config:            p.LaunchKitConfig,
		LaunchKitVersion:  p.LaunchKitVersion,
		DryRun:            p.DryRun,
		OverwriteExisting: p.OverwriteExisting,
		SkipHelmChart:     p.NetworkOperator != nil && p.NetworkOperator.SkipHelmChart,
		RestConfig:        p.RESTConfig,
		NetworkOperator:   p.NetworkOperator,
		DOCAVersion:       p.DOCAVersion,
	}, nil
}

// ApplyManifestsFromDir reads Kubernetes manifests from manifestsDir and
// applies them to the cluster in five phases:
//
//  0. Helm install — if `values.yaml` is present in manifestsDir AND opts
//     supplies a NetworkOperator config with HelmRepoURL, install or
//     upgrade the network-operator helm release into opts.NetworkOperator.
//     Namespace via the Helm Go SDK. Skipped silently when values.yaml is
//     absent, or when opts.RestConfig / opts.NetworkOperator are nil —
//     backward compatible with users managing the chart out of band.
//     A value-conflict against an existing release surfaces as an error
//     pointing at --overwrite-existing.
//  1. NicClusterPolicy — apply, then wait until the registry reports
//     success or error. NCP is upstream of every per-node component and
//     gates the rest of the deploy.
//  2. NicNodePolicy — apply each NNP and wait until it reports success
//     or error before moving on (preserves historical sequential
//     behavior since NNP-per-group manifests carry orthogonal node
//     selectors but downstream device plugins depend on each landing).
//  3. Remaining manifests — apply blueprint ConfigMaps and wait for each
//     DMS plan to resolve before submitting its consumers. All other
//     resources reconcile concurrently.
//  4. Verify — poll the registry for every manifest applied in phase 3
//     until each reaches a terminal state (success/error) or the deploy
//     context is cancelled. Skipped in dry-run mode.
//
// Most manifests have no per-resource deadline: the caller can thread a
// deploy-wide timeout into ctx, and without one the deploy waits indefinitely
// for long-running SR-IOV or driver reconciliation. NicInterfaceNameTemplate
// is the exception: it has a five-minute local window because its normal
// InterfaceNameMismatch condition is retryable, but a permanent udev rename
// failure must not block an otherwise-unbounded deployment forever.
//
// When opts.DryRun is true the apply path uses server-side dry-run
// (client.DryRunAll) so the cluster validates manifests without
// persisting them; phase 4 is skipped entirely. Phase 0's helm install
// also runs in dry-run mode (action.Install.DryRun).
func ApplyManifestsFromDir(ctx context.Context, kubeClient client.Client, manifestsDir string, opts DeployOptions) error {
	return applyManifestsFromDirWithInstaller(ctx, kubeClient, manifestsDir, opts, installOrUpgradeValues)
}

type helmValuesInstaller func(context.Context, *rest.Config, *config.NetworkOperatorConfig, []byte, map[string]any, string, bool, time.Duration, bool) error

func applyManifestsFromDirWithInstaller(ctx context.Context, kubeClient client.Client, manifestsDir string, opts DeployOptions, install helmValuesInstaller) error {
	artifacts, err := bundle.Load(os.DirFS(manifestsDir))
	if err != nil {
		return pkgerrors.NewValidationError("invalid deployment artifacts", err, "Correct the named file and rerun deploy")
	}
	return applyBundleWithInstaller(ctx, kubeClient, artifacts, opts, install)
}

func ApplyBundle(ctx context.Context, kubeClient client.Client, artifacts *bundle.Bundle, opts DeployOptions) error {
	return applyBundleWithInstaller(ctx, kubeClient, artifacts, opts, installOrUpgradeValues)
}

// operatorReadinessError augments a failed operator readiness check, when
// --manage-operators generated install artifacts, with how to apply them; deploy
// does not install operators itself.
func operatorReadinessError(err error, cfg *config.LaunchKitConfig) error {
	if err == nil || !manageOCPOperators(cfg) {
		return err
	}
	return pkgerrors.NewValidationError(
		"required OpenShift operators are not installed and ready",
		err,
		"Apply the generated operator-install artifacts (00-operator-namespaces.yaml, 00-operatorgroups.yaml, 00-subscriptions.yaml) and wait for the operators to be Ready, then re-run deploy.")
}

func applyBundleWithInstaller(ctx context.Context, kubeClient client.Client, artifacts *bundle.Bundle, opts DeployOptions, install helmValuesInstaller) error {
	if ctx == nil {
		ctx = context.Background()
	}

	uiOutput := ui.FromContext(ctx)
	policy, err := deploymentPolicyFor(opts.Platform, opts.Config)
	if err != nil {
		return err
	}
	selected, err := policy.prepare(artifacts)
	if err != nil {
		return pkgerrors.NewValidationError("invalid deployment artifacts", err, "Correct the generated manifests and rerun deploy")
	}
	if len(selected.operatorInstall) > 0 && !opts.InstallOperators {
		uiOutput.Info("Skipping %d operator-install artifact(s); deploy does not manage operator installation — apply them and wait for the operators to be Ready first, or pass --install-operators.", len(selected.operatorInstall))
	}
	if err := checkLiveIPPoolCIDRs(ctx, kubeClient, artifacts, opts.Config); err != nil {
		return pkgerrors.NewValidationError(fmt.Sprintf("IPPool address collision check failed: %v", err), nil, "Choose non-overlapping subnets or correct cluster CIDR overrides and API access")
	}
	if err := checkBundleTargetScopes(ctx, kubeClient, artifacts, opts.Config); err != nil {
		return pkgerrors.NewValidationError("invalid hardware target scope", err, "Correct selectors and worker inventory, or regenerate legacy artifacts")
	}
	if err := policy.installOperators(ctx, kubeClient, selected, opts); err != nil {
		return err
	}
	if err := policy.checkPrerequisites(ctx, kubeClient, artifacts, opts.Config); err != nil {
		return err
	}

	// Inspect networking ownership before Helm or overwrite remediation.
	if err := checkSecondaryNetworkDeployment(ctx, kubeClient, selected.ncp, opts.Config, opts.Platform); err != nil {
		return err
	}

	if opts.Platform == hostplatform.OpenShift {
		if err := prepareOCPCleanDeployment(ctx, kubeClient, opts.Config, artifacts, &selected); err != nil {
			return fmt.Errorf("prepare OpenShift configuration ownership: %w", err)
		}
	}

	// Bootstrap stays after ownership checks and before common preflight.
	if err := policy.bootstrap(ctx, kubeClient, artifacts, opts, install); err != nil {
		return err
	}

	// Phase 0.5 — preflight checks (chart version, values, stray CRs,
	// NCP component versions). Surfaces every mismatch in one pass.
	// Without --overwrite-existing: fail fast with all failures listed.
	// With it: log + remediate strays (helm + NCP drift are resolved by
	// the Phase 0 install and the Phase 1 SSA apply respectively).
	if err := policy.preflight(ctx, kubeClient, artifacts, opts); err != nil {
		return err
	}

	ncpObj, nnpObjs, otherDocs := selected.ncp, selected.nnps, selected.others
	if err := policy.configureAfterPreflight(ctx, kubeClient, opts.Config, selected, opts.DryRun); err != nil {
		return err
	}

	dryRun := opts.DryRun
	readPolicy, err := resourceReadPolicyFor(opts.Platform)
	if err != nil {
		return err
	}
	registry := readPolicy.readiness()

	// Compute total phase count for the headers — skip empty phases so
	// users don't see "Phase 2/4" when there are no NNPs.
	phases := computePhases(ncpObj, nnpObjs, otherDocs, dryRun)
	uiOutput.Info("Deploying %d manifest(s): %d NicClusterPolicy, %d NicNodePolicy, %d other%s",
		phases.totalManifests, btoi(ncpObj != nil), len(nnpObjs), len(otherDocs), phases.dryRunSuffix)
	if deadline, ok := ctx.Deadline(); ok {
		uiOutput.Info("Deploy budget: %s (until %s)", time.Until(deadline).Round(time.Second), deadline.Format(time.RFC3339))
	} else {
		uiOutput.Info("Deploy budget: unbounded (no --deploy-timeout set)")
	}

	// Phase 1 — NicClusterPolicy.
	if ncpObj != nil {
		uiOutput.Section(fmt.Sprintf("Phase %d/%d — NicClusterPolicy", phases.next(), phases.total))
		if err := applyAndWait(ctx, kubeClient, registry, ncpObj, dryRun, manifestLabel(ncpObj, 0, 0), opts.Config, opts.Platform); err != nil {
			return err
		}
	}

	// Phase 2 — NicNodePolicies (sequential apply + wait per policy).
	if len(nnpObjs) > 0 {
		uiOutput.Section(fmt.Sprintf("Phase %d/%d — NicNodePolicies (%d)", phases.next(), phases.total, len(nnpObjs)))
		for i, obj := range nnpObjs {
			if err := applyAndWait(ctx, kubeClient, registry, obj, dryRun, manifestLabel(obj, i+1, len(nnpObjs)), opts.Config, opts.Platform); err != nil {
				return err
			}
		}
	}

	// NCO's CRDs are installed by NCP reconciliation. Check them only after
	// bootstrap, but before applying the doSPCX bundle or any NIC templates.
	// Dry-run cannot install missing APIs and must pass this live check too.
	if err := validateSpectrumXDeploymentAPI(ctx, kubeClient, otherDocs); err != nil {
		return pkgerrors.NewDeploymentError("Spectrum-X API compatibility check failed", err,
			"Install a compatible Network Operator/NIC Configuration Operator build and matching CRDs, then retry. Dry-run requires those APIs to be installed already; --overwrite-existing cannot bypass this check.")
	}

	// Phase 3 — apply remaining manifests, waiting only for DMS bindings.
	// Per manifest we capture (a) the pre-apply generation so the
	// verify phase knows whether the spec actually changed, and
	// (b) the resourceVersion the server returned from our Patch
	// — phase 4 then uses the same observation gate as phase 1/2
	// (don't trust status until live RV moves past the apply's
	// RV when the spec was new).
	appliedOthers := make([]appliedManifest, 0, len(otherDocs))
	var deferred []string
	if len(otherDocs) > 0 {
		uiOutput.Section(fmt.Sprintf("Phase %d/%d — Applying %d additional manifest(s)", phases.next(), phases.total, len(otherDocs)))
		for i, obj := range orderDMSInputs(otherDocs) {
			label := manifestLabel(obj, i+1, len(otherDocs))

			// Pre-apply Get: capture the existing object's
			// generation so we can tell post-apply whether
			// the spec changed. Failure = brand-new object;
			// preApplyGen stays 0 and post-apply gen >= 1
			// will trip the spec-changed branch.
			var preApplyGen int64
			pre := &unstructured.Unstructured{}
			pre.SetGroupVersionKind(obj.GroupVersionKind())
			if err := kubeClient.Get(ctx, client.ObjectKey{Namespace: obj.GetNamespace(), Name: obj.GetName()}, pre); err == nil {
				preApplyGen = pre.GetGeneration()
			}

			if _, err := inspectDesiredTargetScope(ctx, kubeClient, obj, opts.Config); err != nil {
				return fmt.Errorf("%s target scope: %w", label, err)
			}
			uiOutput.Info("Applying %s", label)
			log.Log.Info("Applying manifest",
				"kind", obj.GetKind(), "name", obj.GetName(), "namespace", obj.GetNamespace(),
				"index", i+1, "total", len(otherDocs))
			// Apply decodes its server response into the supplied object. Keep
			// desired selectors/source metadata immutable for polling and reapply.
			applied := obj.DeepCopy()
			if err := applyUnstructuredWithRetry(ctx, kubeClient, applied, dryRun, opts.Platform); err != nil {
				if meta.IsNoMatchError(err) && policy.canRetryDependentAPI(obj, ncpObj) {
					if dryRun {
						deferred = append(deferred, label)
						uiOutput.Warning("Deferred dry-run API validation for %s until NicClusterPolicy installs NV-IPAM", label)
						continue
					}
					if retried, retryErr := retryDependentAPI(ctx, kubeClient, obj, opts.Config); retryErr == nil {
						applied = retried
						err = nil
					} else {
						err = retryErr
					}
				}
				if err != nil {
					if isMissingCUDNAPI(obj, err) {
						err = fmt.Errorf("%w: the %s API is not installed; the NAIS east-west profile requires "+
							"NAIS (OVN-Kubernetes) to own the primary network and publish the ClusterUserDefinedNetwork CRD before "+
							"deploying", err, naisCUDNGVK.Group)
					}
					uiOutput.Error("Failed to apply %s: %v", label, err)
					return err
				}
			}

			am := appliedManifest{desired: obj}
			if applied.GetGeneration() > preApplyGen && crstate.NeedsObservationGate(obj.GroupVersionKind()) {
				am.awaitObservationAfterRV = applied.GetResourceVersion()
			}
			// NCO reports a missing host binding as SpecValidationFailed.
			// Wait for Spectrum-X to publish bindings before applying templates.
			if !dryRun && isDMSPlan(obj) {
				if err := pollUntilTerminal(ctx, kubeClient, registry, obj, label, am.awaitObservationAfterRV, opts.Config, opts.Platform); err != nil {
					return err
				}
			}
			appliedOthers = append(appliedOthers, am)
		}
		uiOutput.Success("Applied %d additional manifest(s)", len(appliedOthers))
	}

	// Phase 4 — verify remaining manifests reach a terminal state.
	// Dry-run skips this; nothing was actually persisted.
	if dryRun {
		if len(deferred) > 0 {
			return fmt.Errorf("dry-run deferred validation of %s: required API appears only after NicClusterPolicy reconciliation", strings.Join(deferred, ", "))
		}
		uiOutput.Info("Dry-run mode: skipping reconciliation verification")
		return nil
	}
	if len(appliedOthers) > 0 {
		uiOutput.Section(fmt.Sprintf("Phase %d/%d — Verifying %d manifest(s) reconcile", phases.next(), phases.total, len(appliedOthers)))
		for i, am := range appliedOthers {
			if err := pollUntilTerminal(ctx, kubeClient, registry, am.desired,
				manifestLabel(am.desired, i+1, len(appliedOthers)), am.awaitObservationAfterRV, opts.Config, opts.Platform); err != nil {
				return err
			}
		}
		uiOutput.Success("All %d additional manifest(s) reconciled", len(appliedOthers))
	}

	return nil
}

// isMissingCUDNAPI reports a NoMatch failure for the OVN-Kubernetes
// ClusterUserDefinedNetwork kind, i.e. NAIS is not (yet) running on the cluster.
func isMissingCUDNAPI(obj *unstructured.Unstructured, err error) bool {
	return meta.IsNoMatchError(err) && obj.GroupVersionKind() == naisCUDNGVK
}

func retryDependentAPI(ctx context.Context, c client.Client, desired *unstructured.Unstructured, cfg *config.LaunchKitConfig) (*unstructured.Unstructured, error) {
	return retryDependentAPIWithInterval(ctx, c, desired, cfg, 3*time.Second)
}

func retryDependentAPIWithInterval(ctx context.Context, c client.Client, desired *unstructured.Unstructured, cfg *config.LaunchKitConfig, interval time.Duration) (*unstructured.Unstructured, error) {
	deadline := time.NewTimer(5 * time.Minute)
	defer deadline.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Node labels can change while waiting for an API to be installed. Every
		// attempt uses original intent and a fresh pre-write membership check.
		if _, err := inspectDesiredTargetScope(ctx, c, desired, cfg); err != nil {
			return nil, fmt.Errorf("%s/%s target scope: %w", desired.GetKind(), desired.GetName(), err)
		}
		applied := desired.DeepCopy()
		err := applyUnstructured(ctx, c, applied, false, hostplatform.OpenShift)
		if err == nil {
			return applied, nil
		}
		if !meta.IsNoMatchError(err) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, fmt.Errorf("timed out waiting for %s API after NicClusterPolicy: %w", desired.GetKind(), err)
		case <-ticker.C:
		}
	}
}

// applyAndWait applies obj and then polls until the registry reports a
// terminal state, re-applying once if the object goes missing mid-flight.
// Used for NCP and per-NNP in phases 1 and 2.
//
// Captures the object's pre-apply generation and the resourceVersion
// the server returned from the Patch. When the spec changed (generation
// bumped), the poll loop won't trust the validator's verdict until the
// controller has written *something* post-apply (live RV differs from
// the apply-time RV) — without this gate the controller's stale
// `status.state: ready` from the previous deploy would make the state
// machine declare success before reconciliation of the new spec had
// even started. Network Operator's NicClusterPolicyStatus carries no
// `observedGeneration`, so this resourceVersion-bump heuristic is the
// closest signal we have that the controller has reacted.
func applyAndWait(ctx context.Context, c client.Client, registry *crstate.Registry, obj *unstructured.Unstructured, dryRun bool, label string, cfg *config.LaunchKitConfig, platform hostplatform.Selection) error {
	uiOutput := ui.FromContext(ctx)

	// Pre-apply observation: capture the object's current
	// generation so we can detect whether the apply changed the
	// spec or was idempotent. Failure to read = treat as
	// "first-time apply" (preApplyGen=0).
	var preApplyGen int64
	pre := &unstructured.Unstructured{}
	pre.SetGroupVersionKind(obj.GroupVersionKind())
	if err := c.Get(ctx, client.ObjectKey{Namespace: obj.GetNamespace(), Name: obj.GetName()}, pre); err == nil {
		preApplyGen = pre.GetGeneration()
	}

	if isNicClusterPolicy(obj) {
		if err := checkSecondaryNetworkDeployment(ctx, c, obj, cfg, platform); err != nil {
			return err
		}
	}
	// Keep desired intent immutable: Apply replaces this separate object
	// with the server response, whose metadata supplies observation gates.
	applied := obj.DeepCopy()
	progress := uiOutput.StartProgress(fmt.Sprintf("Applying %s", label))
	log.Log.Info("Applying manifest", "kind", obj.GetKind(), "name", obj.GetName(), "namespace", obj.GetNamespace())
	if err := applyUnstructured(ctx, c, applied, dryRun, platform); err != nil {
		progress.Fail(fmt.Sprintf("Failed to apply %s: %v", label, err))
		return err
	}
	progress.Success(fmt.Sprintf("Applied %s", label))

	if dryRun {
		return nil
	}

	// applyUnstructured does a server-side apply that returns the
	// server-decided object on `applied`. Its current resourceVersion
	// is "the version right after our apply". If the spec changed
	// AND this Kind's validator reads .status from the CR itself
	// (vs from companion CRs), any subsequent live RV != this
	// value means the controller has written status since.
	awaitObservationAfterRV := ""
	if applied.GetGeneration() > preApplyGen && crstate.NeedsObservationGate(obj.GroupVersionKind()) {
		awaitObservationAfterRV = applied.GetResourceVersion()
		log.Log.V(1).Info("Spec changed; gating poll on controller observation",
			"kind", obj.GetKind(), "name", obj.GetName(),
			"preApplyGeneration", preApplyGen,
			"appliedGeneration", applied.GetGeneration(),
			"appliedResourceVersion", awaitObservationAfterRV)
	}
	return pollUntilTerminal(ctx, c, registry, obj, label, awaitObservationAfterRV, cfg, platform)
}

// pollUntilTerminal polls the registry's Validator for obj until it
// reports StateSuccess or StateError. not-deployed transitions trigger a
// re-apply (object vanished between apply and poll). Besides a terminal
// state or ctx.Done(), retryable errors with a configured local window exit if
// they do not reconcile before that window expires.
//
// awaitObservationAfterRV is the resourceVersion the server returned
// from the apply Patch. When non-empty, the poll loop refuses to act
// on any terminal verdict until the live object's resourceVersion
// has advanced past this value — that's the closest signal we have
// (without controller observedGeneration support) that the controller
// has written status since the apply landed. Avoids the deploy state
// machine declaring success on the previous reconcile's stale
// status.state=ready before the operator has even noticed the new
// spec.
//
// A spinner shows "Waiting for <label> to reconcile" so operators have
// a visible heartbeat. Reason transitions are emitted as discrete
// uiOutput.Info() lines — the StandardOutput now shares a mutex with
// the spinner goroutine and clears the spinner row before printing, so
// log lines land cleanly *above* the spinner instead of being glued
// onto the same row. The reason is deduped against the previous tick
// so a noisy 3-second polling loop only emits a fresh line when
// something actually changed.
func pollUntilTerminal(ctx context.Context, c client.Client, registry *crstate.Registry, obj *unstructured.Unstructured, label, awaitObservationAfterRV string, cfg *config.LaunchKitConfig, platform hostplatform.Selection) error {
	return pollUntilTerminalWithRetryableErrorTimeout(
		ctx, c, registry, obj, label, awaitObservationAfterRV,
		manifestRetryableErrorTimeout(obj), deployPollInterval, cfg, platform,
	)
}

func pollUntilTerminalWithRetryableErrorTimeout(
	ctx context.Context,
	c client.Client,
	registry *crstate.Registry,
	obj *unstructured.Unstructured,
	label, awaitObservationAfterRV string,
	retryableErrorTimeout time.Duration,
	pollInterval time.Duration,
	cfg *config.LaunchKitConfig,
	platform hostplatform.Selection,
) error {
	uiOutput := ui.FromContext(ctx)
	progress := uiOutput.StartProgress(fmt.Sprintf("Waiting for %s to reconcile", label))
	log.Log.Info("Waiting for manifest to reconcile", "kind", obj.GetKind(), "name", obj.GetName(), "namespace", obj.GetNamespace())

	if pollInterval <= 0 {
		pollInterval = deployPollInterval
	}
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	var retryableErrorTimer *time.Timer
	var retryableErrorTimeoutC <-chan time.Time
	defer func() {
		if retryableErrorTimer != nil {
			retryableErrorTimer.Stop()
		}
	}()

	var lastReason string
	scopeWarningReported := false
	reportProgress := func(reason string) {
		if reason == lastReason || reason == "" {
			return
		}
		lastReason = reason
		// History line — scrollback record of every distinct
		// state transition. Always emitted.
		uiOutput.Info("  %s: %s", label, reason)
		log.Log.V(1).Info("manifest in-progress", "kind", obj.GetKind(), "name", obj.GetName(), "reason", reason)
		// Spinner-label update — TTY only. The spinner's paint
		// truncates the line to terminal width so long reasons
		// (e.g. "ready: 11/12; pending: state-OFED, …") render
		// on a single, in-place-redrawn line above which the
		// history scrolls. In non-TTY mode, progress.Update would
		// print a *duplicate* of the Info line above, so we skip
		// it here and rely on the history line alone.
		if uiOutput.IsTTY() {
			progress.Update(fmt.Sprintf("%s: %s", label, reason))
		}
	}
	startRetryableErrorTimer := func() {
		if retryableErrorTimeout <= 0 || retryableErrorTimer != nil {
			return
		}
		retryableErrorTimer = time.NewTimer(retryableErrorTimeout)
		retryableErrorTimeoutC = retryableErrorTimer.C
		uiOutput.Info("  %s retryable-error timeout: %s", label, retryableErrorTimeout)
	}
	stopRetryableErrorTimer := func() {
		if retryableErrorTimer == nil {
			return
		}
		if !retryableErrorTimer.Stop() {
			select {
			case <-retryableErrorTimer.C:
			default:
			}
		}
		retryableErrorTimer = nil
		retryableErrorTimeoutC = nil
	}
	timeoutError := func() error {
		progress.Fail(fmt.Sprintf("Timed out after %s while waiting for %s", retryableErrorTimeout, label))
		if lastReason != "" {
			return fmt.Errorf("%s timed out after %s waiting for retryable error to reconcile: %s",
				label, retryableErrorTimeout, lastReason)
		}
		return fmt.Errorf("%s timed out after %s waiting for retryable error to reconcile",
			label, retryableErrorTimeout)
	}
	waitForNextPoll := func() error {
		select {
		case <-ctx.Done():
			progress.Fail(fmt.Sprintf("Cancelled or timed out while waiting for %s", label))
			return ctx.Err()
		case <-retryableErrorTimeoutC:
			return timeoutError()
		case <-ticker.C:
			return nil
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			progress.Fail(fmt.Sprintf("Cancelled or timed out while waiting for %s", label))
			return err
		}

		// Observation gate: when the spec changed during apply,
		// hold off on trusting the validator until the controller
		// has written status post-apply. Detection: the live
		// resourceVersion differs from the one Patch returned.
		// Once we've seen the controller write, clear the gate
		// and proceed with normal polling for the rest of the
		// reconciliation window.
		if awaitObservationAfterRV != "" {
			live := &unstructured.Unstructured{}
			live.SetGroupVersionKind(obj.GroupVersionKind())
			err := c.Get(ctx, client.ObjectKey{Namespace: obj.GetNamespace(), Name: obj.GetName()}, live)
			switch {
			case err != nil:
				// Get failure — let the validator handle it
				// uniformly below.
			case live.GetResourceVersion() == awaitObservationAfterRV:
				reportProgress("waiting for controller to observe new spec")
				if err := waitForNextPoll(); err != nil {
					return err
				}
				continue
			default:
				log.Log.V(1).Info("Controller observed apply; clearing gate",
					"kind", obj.GetKind(), "name", obj.GetName(),
					"appliedResourceVersion", awaitObservationAfterRV,
					"liveResourceVersion", live.GetResourceVersion())
				awaitObservationAfterRV = ""
			}
		}

		scopeMessage, scopeErr := inspectLiveTargetScope(ctx, c, obj, cfg)
		if scopeErr != nil {
			if err := ctx.Err(); err != nil {
				progress.Fail(err.Error())
				return err
			}
			if isRetryableTargetScopeReadError(scopeErr) {
				reportProgress(fmt.Sprintf("target scope unverified; retrying temporary read failure: %v", scopeErr))
				if err := waitForNextPoll(); err != nil {
					return err
				}
				continue
			}
			progress.Fail(scopeErr.Error())
			return fmt.Errorf("%s target scope: %w", label, scopeErr)
		}
		if scopeMessage == selectorOnlyWarning && !scopeWarningReported {
			uiOutput.Warning("%s: %s", label, scopeMessage)
			scopeWarningReported = true
		}
		res, err := registry.Validate(ctx, c, obj)
		if err != nil {
			log.Log.V(1).Info("Validate transient failure",
				"kind", obj.GetKind(), "name", obj.GetName(), "error", err.Error())
			reportProgress(fmt.Sprintf("transient validate error: %v", err))
		} else {
			switch res.State {
			case crstate.StateSuccess:
				progress.Success(fmt.Sprintf("%s reconciled (%s)", label, res.Reason))
				log.Log.Info("Manifest reconciled",
					"kind", obj.GetKind(), "name", obj.GetName(), "reason", res.Reason)
				return nil
			case crstate.StateError:
				if res.Retryable && retryableErrorTimeout > 0 {
					startRetryableErrorTimer()
					reportProgress(res.Reason)
					break
				}
				progress.Fail(fmt.Sprintf("%s error: %s", label, res.Reason))
				log.Log.Error(nil, "Manifest reported error",
					"kind", obj.GetKind(), "name", obj.GetName(), "reason", res.Reason)
				return fmt.Errorf("%s/%s: %s", obj.GetKind(), obj.GetName(), res.Reason)
			case crstate.StateNotDeployed:
				stopRetryableErrorTimer()
				// Object vanished between apply and poll (admission
				// webhook race, manual kubectl delete). Refresh effect
				// authorization before reapplying the retained desired object.
				uiOutput.Warning("%s went missing mid-flight; re-applying", label)
				log.Log.Info("Manifest reported not-deployed; re-applying",
					"kind", obj.GetKind(), "name", obj.GetName())
				if _, err := inspectDesiredTargetScope(ctx, c, obj, cfg); err != nil {
					progress.Fail(err.Error())
					return fmt.Errorf("%s target scope: %w", label, err)
				}
				if isNicClusterPolicy(obj) {
					if err := checkSecondaryNetworkDeployment(ctx, c, obj, cfg, platform); err != nil {
						progress.Fail(fmt.Sprintf("Re-apply of %s blocked: %v", label, err))
						return err
					}
				}
				applied := obj.DeepCopy()
				if err := applyUnstructured(ctx, c, applied, false, platform); err != nil {
					progress.Fail(fmt.Sprintf("Re-apply of %s failed: %v", label, err))
					return err
				}
				// The vanished instance's observation is obsolete. A restored
				// policy must be observed after this new apply response.
				awaitObservationAfterRV = ""
				if applied.GetGeneration() > 0 && crstate.NeedsObservationGate(obj.GroupVersionKind()) {
					awaitObservationAfterRV = applied.GetResourceVersion()
				}
				reportProgress("re-applied after disappearance")
			case crstate.StateInProgress:
				// The retryable mismatch cleared. Return to the normal,
				// deploy-wide reconciliation budget while other devices
				// continue initializing.
				stopRetryableErrorTimer()
				reportProgress(res.Reason)
			}
		}

		if err := waitForNextPoll(); err != nil {
			return err
		}
	}
}

func manifestRetryableErrorTimeout(obj *unstructured.Unstructured) time.Duration {
	if obj == nil {
		return 0
	}
	gvk := obj.GroupVersionKind()
	if gvk.Group == "configuration.net.nvidia.com" &&
		gvk.Version == "v1alpha1" &&
		gvk.Kind == "NicInterfaceNameTemplate" {
		return nicInterfaceNameTemplateReconcileTimeout
	}
	if gvk == naisCUDNGVK {
		return cudnReconcileTimeout
	}
	return 0
}

// applyUnstructuredWithRetry wraps applyUnstructured with the legacy
// Pod-specific retry path (up to 3 attempts, 30s apart). Non-Pod kinds
// surface the first apply error unmodified.
func applyUnstructuredWithRetry(ctx context.Context, c client.Client, obj *unstructured.Unstructured, dryRun bool, platform hostplatform.Selection) error {
	uiOutput := ui.FromContext(ctx)
	err := applyUnstructured(ctx, c, obj, dryRun, platform)
	if err == nil || !strings.EqualFold(obj.GetKind(), "Pod") {
		return err
	}
	const maxAttempts = 3
	for attempt := 2; attempt <= maxAttempts && err != nil; attempt++ {
		uiOutput.Warning("    Retrying %s/%s (%d/%d)...", obj.GetKind(), obj.GetName(), attempt, maxAttempts)
		log.Log.Info("Pod apply failed, retrying",
			"name", obj.GetName(), "attempt", attempt, "delay", "30s", "error", err.Error())
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
		}
		err = applyUnstructured(ctx, c, obj, dryRun, platform)
	}
	return err
}

// phaseCounter tracks the active phase number for human-readable
// "Phase X/Y" headers, skipping phases with no manifests.
type phaseCounter struct {
	total          int
	current        int
	totalManifests int
	dryRunSuffix   string
}

func (p *phaseCounter) next() int {
	p.current++
	return p.current
}

func computePhases(ncp *unstructured.Unstructured, nnps []*unstructured.Unstructured, others []*unstructured.Unstructured, dryRun bool) *phaseCounter {
	pc := &phaseCounter{}
	if ncp != nil {
		pc.total++
		pc.totalManifests++
	}
	if len(nnps) > 0 {
		pc.total++
		pc.totalManifests += len(nnps)
	}
	if len(others) > 0 {
		pc.total++ // apply phase
		pc.totalManifests += len(others)
		if !dryRun {
			pc.total++ // verify phase
		}
	}
	if dryRun {
		pc.dryRunSuffix = " (dry-run)"
	}
	return pc
}

// manifestLabel formats a manifest identifier for log lines. When n > 0,
// "[i/n]" is appended so users can see batch progress at a glance.
func manifestLabel(obj *unstructured.Unstructured, i, n int) string {
	kindName := fmt.Sprintf("%s/%s", obj.GetKind(), obj.GetName())
	if ns := obj.GetNamespace(); ns != "" {
		kindName = fmt.Sprintf("%s/%s in %s", obj.GetKind(), obj.GetName(), ns)
	}
	if n > 0 {
		return fmt.Sprintf("%s [%d/%d]", kindName, i, n)
	}
	return kindName
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func applyUnstructured(ctx context.Context, c client.Client, obj *unstructured.Unstructured, dryRun bool, platform hostplatform.Selection) error {
	if platform == hostplatform.OpenShift {
		return applyOCPUnstructured(ctx, c, obj, dryRun)
	}
	opts := []client.ApplyOption{client.FieldOwner("l8k"), client.ForceOwnership}
	if dryRun {
		opts = append(opts, client.DryRunAll)
	}
	return c.Apply(ctx, client.ApplyConfigurationFromUnstructured(obj), opts...)
}

// operatorReadyPollInterval is how often installOCPOperators re-checks operator
// readiness while waiting for OLM to converge. A package var so tests can shorten it.
var operatorReadyPollInterval = 5 * time.Second

// checkOperatorsReady is the readiness probe used by the install wait, indirected
// through a package var so tests can drive the wait loop without a live OLM.
var checkOperatorsReady = CheckOCPOperators

// installOCPOperators applies the generated OLM install artifacts and waits for the
// operators to become ready. Artifacts are applied Namespace, then OperatorGroup,
// then Subscription so an object never lands before its prerequisites. The wait
// reuses CheckOCPOperators and is bounded by the deploy budget on ctx.
func installOCPOperators(ctx context.Context, c client.Client, artifacts []*unstructured.Unstructured, opts DeployOptions, out ui.Output) error {
	for _, kind := range []string{"Namespace", "OperatorGroup", "Subscription"} {
		for _, obj := range artifacts {
			if obj.GetKind() != kind {
				continue
			}
			out.Info("Applying %s %s", obj.GetKind(), manifestLabel(obj, 0, 0))
			if err := applyUnstructured(ctx, c, obj, opts.DryRun, hostplatform.OpenShift); err != nil {
				return pkgerrors.NewDeploymentError(
					fmt.Sprintf("apply %s %s", obj.GetKind(), obj.GetName()), err,
					"Check OLM catalog availability and RBAC for the operator install artifacts, then retry")
			}
		}
	}
	if opts.DryRun {
		out.Info("Dry-run: skipping operator readiness wait")
		return nil
	}
	return waitForOCPOperatorsReady(ctx, c, opts.Config, out)
}

// waitForOCPOperatorsReady polls until every required operator reports Succeeded
// with its API established, or the deploy budget on ctx expires.
func waitForOCPOperatorsReady(ctx context.Context, c client.Client, cfg *config.LaunchKitConfig, out ui.Output) error {
	out.Info("Waiting for operators to reach Succeeded...")
	for {
		lastErr := checkOperatorsReady(ctx, c, cfg, true)
		if lastErr == nil {
			out.Success("Operators installed and ready")
			return nil
		}
		if apierrors.IsForbidden(lastErr) || apierrors.IsUnauthorized(lastErr) {
			return pkgerrors.NewDeploymentError(
				"cannot inspect operator readiness", lastErr,
				"Grant read access to ClusterServiceVersions, Subscriptions and CustomResourceDefinitions, then retry")
		}
		select {
		case <-ctx.Done():
			return pkgerrors.NewDeploymentError(
				"operators did not become ready before the deploy deadline", lastErr,
				"Raise --deploy-timeout, verify the OLM catalog and InstallPlan approval, or install the operators manually")
		case <-time.After(operatorReadyPollInterval):
		}
	}
}

// runHelmInstallPhaseWithInstaller performs Phase 0: install (or upgrade) the
// network-operator helm chart from values.yaml in the deployment dir. The
// phase is a no-op when:
//   - values.yaml is absent (user manages the chart out of band),
//   - opts.RestConfig is nil (no cluster wiring available),
//   - opts.NetworkOperator is nil or HelmRepoURL/Version are empty (no
//     catalog metadata to drive the install).
//
// A value-conflict against an existing release surfaces as a
// DeploymentError pointing at --overwrite-existing.
func runHelmInstallPhaseWithInstaller(ctx context.Context, artifacts *bundle.Bundle, opts DeployOptions, uiOutput ui.Output, install helmValuesInstaller) error {
	if opts.SkipHelmChart {
		log.Log.V(1).Info("Network Operator Helm management disabled; skipping operator install")
		return nil
	}

	valuesYAML, present := artifacts.ValuesContent()
	if !present {
		log.Log.V(1).Info("No helm values file found; skipping operator install")
		return nil
	}

	if opts.RestConfig == nil || opts.NetworkOperator == nil ||
		opts.NetworkOperator.HelmRepoURL == "" || opts.NetworkOperator.Version == "" {
		uiOutput.Warning("values.yaml is present but helm-install metadata is missing — skipping operator install.")
		uiOutput.Info("To install the network-operator chart, re-run with `l8k generate --deploy` (or pass --network-operator-release).")
		log.Log.Info("Skipping helm install phase",
			"hasRestConfig", opts.RestConfig != nil,
			"hasNetworkOperator", opts.NetworkOperator != nil)
		return nil
	}

	uiOutput.Section("Phase 0 — Helm install (network-operator chart)")
	uiOutput.Info("Installing network-operator chart from %s (version %s)",
		opts.NetworkOperator.HelmRepoURL, strings.TrimPrefix(opts.NetworkOperator.Version, "v"))

	timeout := opts.HelmTimeout
	if timeout == 0 {
		timeout = defaultHelmInstallTimeout
	}
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 && remaining < timeout {
			timeout = remaining
		}
	}

	values, _ := artifacts.ValuesCopy()
	err := install(ctx, opts.RestConfig, opts.NetworkOperator, []byte(valuesYAML), values, opts.LaunchKitVersion, opts.OverwriteExisting, timeout, opts.DryRun)
	if err == nil {
		if opts.DryRun {
			uiOutput.Success("Dry-run: helm install would create network-operator release in namespace %s",
				opts.NetworkOperator.Namespace)
		} else {
			uiOutput.Success("network-operator release ready in namespace %s", opts.NetworkOperator.Namespace)
		}
		return nil
	}
	if errors.Is(err, ErrReleaseStuckInPendingState) {
		return pkgerrors.NewDeploymentError(
			fmt.Sprintf("helm release %q in namespace %s is stuck in a pending state (a previous install/upgrade/rollback was interrupted)",
				"network-operator", opts.NetworkOperator.Namespace),
			nil,
			fmt.Sprintf("Unstick the release before re-running deploy. If a previous deployed revision exists: `helm rollback network-operator -n %[1]s`. Otherwise: `helm uninstall network-operator -n %[1]s`. Both commands require the helm CLI.",
				opts.NetworkOperator.Namespace),
		)
	}
	if errors.Is(err, ErrReleaseExistsWithDifferentValues) {
		// nil cause: the sentinel's message duplicates the user-facing
		// Message text we just wrote, and StructuredError.Error()
		// would append it as redundant tail noise. Callers don't
		// `errors.Is` against the sentinel through this wrap.
		return pkgerrors.NewDeploymentError(
			fmt.Sprintf("helm release %q in namespace %s has different values than the rendered values.yaml",
				"network-operator", opts.NetworkOperator.Namespace),
			nil,
			"Re-run with --overwrite-existing to upgrade the release to the new values, or align cluster-config.yaml with the deployed release.",
		)
	}
	if errors.Is(err, ErrReleaseExistsWithDifferentChartVersion) {
		return pkgerrors.NewDeploymentError(
			fmt.Sprintf("helm release %q in namespace %s is at a different chart version than %s",
				"network-operator", opts.NetworkOperator.Namespace, strings.TrimPrefix(opts.NetworkOperator.Version, "v")),
			nil,
			"Re-run with --overwrite-existing to upgrade the chart, or set --network-operator-release to the currently deployed version.",
		)
	}
	return err
}

// evaluatePreflightResults reports the checks selected by the platform policy
// and either fails fast or remediates strays.
//
//   - Without --overwrite-existing, any non-skipped failure aborts the deploy
//     with a structured error listing every failed check. The user sees ALL
//     mismatches in one pass instead of fixing them one re-run at a time.
//   - With --overwrite-existing, the helm phase (already run above) takes
//     care of chart-version + values drift, the Phase 1 NCP/NNP apply with
//     ForceOwnership replaces component versions, and we delete every
//     stray CR here so the cluster state matches what l8k just rendered.
//
// Phase 0.5 is a no-op when no preflight check is actionable — typically a
// standalone `l8k deploy` with no l8k-config.yaml and no helm release in
// the namespace yet.
func evaluatePreflightResults(ctx context.Context, in preflight.Inputs, results []preflight.Result, opts DeployOptions, uiOutput ui.Output) error {
	failedCount := 0
	for _, r := range results {
		switch {
		case r.Skipped:
			log.Log.V(1).Info("preflight check skipped", "code", r.Code, "reason", r.Reason)
		case r.Failed():
			failedCount++
			log.Log.Info("preflight check failed", "code", r.Code, "reason", r.Reason, "mismatches", len(r.Mismatches))
		default:
			log.Log.V(1).Info("preflight check passed", "code", r.Code)
		}
	}
	if failedCount == 0 {
		return nil
	}

	uiOutput.Section(fmt.Sprintf("Phase 0.5 — Preflight checks (%d issue(s) found)", failedCount))
	for _, r := range results {
		if !r.Failed() {
			continue
		}
		uiOutput.Warning("  %s — %s", r.Name, r.Reason)
		for _, m := range r.Mismatches {
			uiOutput.Info("    • %s", m.String())
		}
	}

	if !opts.OverwriteExisting {
		return pkgerrors.NewDeploymentError(
			fmt.Sprintf("preflight found %d issue(s): %s",
				failedCount, strings.Join(preflight.FailedNames(results), "; ")),
			nil,
			"Re-run with --overwrite-existing to converge: upgrade the helm release, delete the conflicting Network Operator resources, and rewrite mismatched NicClusterPolicy fields. Or address each issue individually and re-run.",
		)
	}

	// Remediate strays. Chart-version / values drift was already handled
	// by Phase 0's `helm upgrade --install`; NCP component versions get
	// rewritten by Phase 1's SSA + ForceOwnership.
	if err := preflight.Remediate(ctx, in, results, preflight.RemediationOptions{DryRun: opts.DryRun}); err != nil {
		return fmt.Errorf("preflight remediation: %w", err)
	}
	uiOutput.Success("Preflight remediation applied")
	return nil
}

// buildPreflightInputs assembles the Inputs the four checks need from the
// deploy-level opts + manifestsDir. Unresolvable fields are left empty —
// individual checks soft-skip when an input is missing.
func buildPreflightInputs(kubeClient client.Client, artifacts *bundle.Bundle, opts DeployOptions) (preflight.Inputs, error) {
	in := preflight.Inputs{
		KubeClient:     kubeClient,
		RestConfig:     opts.RestConfig,
		SkipHelmChecks: opts.SkipHelmChart,
	}
	if opts.NetworkOperator != nil {
		in.OperatorNamespace = opts.NetworkOperator.Namespace
		in.SelectedRelease = opts.NetworkOperator.SelectedRelease
		in.ExpectedAppVersion = opts.NetworkOperator.Version
		in.ExpectedComponentVersion = opts.NetworkOperator.ComponentVersion
		in.NICDaemonOverride = preflight.PlanDaemonOverride(artifacts)
		in.ExpectedChartVersion = strings.TrimPrefix(opts.NetworkOperator.Version, "v")
	}
	if opts.DOCAVersion != "" {
		in.ExpectedDOCAVersion = opts.DOCAVersion
	}

	if !opts.SkipHelmChart {
		if raw, present := artifacts.ValuesContent(); present {
			in.GeneratedValuesYAML = []byte(raw)
			in.GeneratedValues, _ = artifacts.ValuesCopy()
		}
	}

	refs, err := preflight.GeneratedManifestRefs(artifacts)
	if err != nil {
		return in, fmt.Errorf("project generated manifests for preflight: %w", err)
	}
	in.GeneratedManifests = refs
	return in, nil
}
