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

package host

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"k8s.io/client-go/rest"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nvidia/k8s-launch-kit/pkg/bundle"
	"github.com/nvidia/k8s-launch-kit/pkg/config"
	apperrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	"github.com/nvidia/k8s-launch-kit/pkg/hostplatform"
	"github.com/nvidia/k8s-launch-kit/pkg/kubeclient"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/connectivity"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/preflight"
	"github.com/nvidia/k8s-launch-kit/pkg/networkoperatorplugin/releases"
	"github.com/nvidia/k8s-launch-kit/pkg/nvaie"
	"github.com/nvidia/k8s-launch-kit/pkg/presetmatch"
	"github.com/nvidia/k8s-launch-kit/pkg/ui"
)

const defaultOperatorNamespace = "nvidia-network-operator"

const skipNetworkOperatorHelmReason = "Network Operator Helm management disabled by configuration"

type validateRunner struct {
	assessNVAIE           func(context.Context, *rest.Config, string, []string, *nvaie.DOCAHostEvidence) *nvaie.Assessment
	newKubeClient         func(string) (ctrlclient.Client, *rest.Config, error)
	runConnectivityMatrix func(context.Context, ctrlclient.Client, *rest.Config, ui.Output, *bundle.Bundle, connectivity.Options) (*connectivity.MatrixResult, error)
}

// NewValidateRunner returns the production standalone Host validation service.
func NewValidateRunner() ValidateRunner {
	return validateRunner{
		newKubeClient:         kubeclient.New,
		runConnectivityMatrix: connectivity.RunMatrixBundle,
	}
}

func (runner validateRunner) Run(operationContext context.Context, request ValidateRequest) (runErr error) {
	assessment := requestedNVAIE(request)
	var reportWriteErr error
	defer func() { emitNVAIE(assessment, request.OutputFormat) }()
	skipNetworkOperatorHelm := request.SkipNetworkOperatorHelm.Set && request.SkipNetworkOperatorHelm.Value

	// State accumulated during the run. exitWithReport captures it by
	// reference so every error path emits the HTML report with whatever was
	// observed before returning to the outer process boundary.
	var (
		versionCheck      *networkoperatorplugin.VersionCheck
		componentCheck    *networkoperatorplugin.ComponentVersionCheck
		helmValuesCheck   *networkoperatorplugin.HelmValuesCheck
		strayCheck        *preflight.Result
		results           []networkoperatorplugin.ValidationResult
		matrix            *connectivity.MatrixResult
		warnings          []string
		docaHostIssues    []string
		presetDeviations  []groupDeviationReport
		presetResults     []presetmatch.Result
		reportClient      ctrlclient.Client
		reportRestConfig  *rest.Config
		reportBundle      *bundle.Bundle
		reportConfig      *config.LaunchKitConfig
		cfgPath           string
		operatorNamespace = defaultOperatorNamespace
	)

	junitStarted := time.Now()
	junit := junitInput{}
	// The service returns errors; the outer CLI owns os.Exit. A deferred writer
	// therefore covers every return, including partial initialization failures.
	defer func() {
		if assessment != nil && reportWriteErr != nil {
			runErr = errors.Join(runErr, apperrors.NewGeneralError("failed to write NVAIE validation report", reportWriteErr))
		}
		if request.JUnitPath == "" {
			return
		}
		junit.Data = connectivity.ReportData{
			Release: versionCheck, ComponentCheck: componentCheck,
			HelmValues: helmValuesCheck, StrayCRs: strayCheck,
			Manifests: results, Matrix: matrix, PresetMatches: presetResults, NVAIE: assessment,
		}
		junit.RunError = runErr
		junit.DOCAHostIssues = docaHostIssues
		junit.Duration = time.Since(junitStarted)
		if err := writeJUnitReport(request.JUnitPath, junit); err != nil {
			if runErr == nil {
				runErr = apperrors.NewGeneralError("failed to write JUnit report", err)
			} else {
				// Preserve the original category/status, including silent exit
				// statuses; report the additional artifact failure on stderr.
				reportErr := fmt.Errorf("failed to write JUnit report %q: %w", request.JUnitPath, err)
				fmt.Fprintf(os.Stderr, "Error: %v\n", reportErr)
				runErr = errors.Join(runErr, reportErr)
			}
		}
	}()

	// exitWithReport flushes the HTML report synchronously (best-effort) before
	// returning the structured error, so the operator gets a partial report on
	// failure.
	exitWithReport := func(err *apperrors.StructuredError) error {
		if err != nil {
			warnings = append(warnings, err.Error())
		}
		// Compute the overall verdict from whatever inputs we
		// have at this exit point — verdict may not have been
		// computed yet on an early-error path, so build a
		// pessimistic FAIL with the error as the reason.
		overall := connectivity.OverallVerdict{Pass: false}
		if err != nil {
			overall.Reasons = append(overall.Reasons, err.Error())
		}
		overall = nvaieVerdict(overall, assessment)
		overall.Reasons = append(overall.Reasons, docaHostIssues...)
		emitVerdictBanner(overall, request.OutputFormat)
		reportWriteErr = writeHTMLReportIfWanted(context.Background(), reportClient, reportRestConfig,
			reportBundle, request.DeploymentFiles,
			operatorNamespace, versionCheck, componentCheck, helmValuesCheck, strayCheck, results, &matrix, &warnings,
			presetResults, overall, reportConfig, request.OutputFormat,
			request.ReportPath, request.Version, request.Kubeconfig, assessment)
		return err
	}

	presetCatalog, _, catalogErr := PresetCatalogForConfigDir(request.ConfigDir)
	if catalogErr != nil {
		return exitWithReport(apperrors.NewValidationError(
			"invalid --config-dir",
			catalogErr,
			"Provide an accessible directory; when present, l8k-config.yaml must be a file and presets/ a directory",
		))
	}
	log.Log.V(1).Info("Using topology preset catalog", "source", presetCatalog.Source())

	resolved, err := ResolveKubeconfig(request.Kubeconfig)
	if err != nil {
		return exitWithReport(apperrors.NewValidationError(
			"kubeconfig required for validate",
			err,
			"Set $KUBECONFIG or pass --kubeconfig <path>",
		))
	}

	manifestDir, err := ResolveDeploymentDir(request.DeploymentFiles)
	if err != nil {
		return exitWithReport(apperrors.NewValidationError(
			"deployment files directory not found",
			err,
			"Run 'l8k generate' first or pass --deployment-files <path>",
		))
	}
	reportBundle, err = bundle.Load(os.DirFS(manifestDir))
	if err != nil {
		return exitWithReport(apperrors.NewValidationError("invalid deployment artifacts", err, "Correct the named file and rerun validate"))
	}

	// Static validation keeps the historical best-effort config behavior.
	// Connectivity is stricter because routing and GPUDirect expectations
	// cannot be inferred safely from the workload or embedded defaults.
	selectedRelease := ""
	profileRouting := config.RoutingDestinationBased
	validationCfg := config.DefaultValidationConfig()
	var clusterConfig []config.ClusterConfig
	configInput := UserConfigInput{
		Explicit:        request.UserConfig,
		DeploymentFiles: request.DeploymentFiles,
		ConfigDir:       request.ConfigDir,
	}
	userOwnedCfgPath := UserConfigPathBeforeDefaults(configInput)
	cfg, loadedCfgPath, cfgErr := LoadUserConfig(configInput, validationOptions(request))
	cfgPath = loadedCfgPath
	if errors.Is(cfgErr, config.ErrInvalidInput) {
		return exitWithReport(apperrors.NewValidationError(cfgErr.Error(), nil, "Check the selected Host configuration file"))
	}
	if request.Flavor == config.FlavorOCP && cfg == nil {
		return exitWithReport(apperrors.NewValidationError("OpenShift validation requires a cluster config", nil,
			"Pass --user-config with flavor: ocp and operator namespaces"))
	}
	// Static validation historically retains parsed config when resolution fails.
	// Preserve its best-effort platform mapping for that partial input; deploy
	// instead requires successful resolution before strict platform selection.
	platform := hostplatform.Kubernetes
	if cfg != nil && cfg.Flavor == config.FlavorOCP {
		platform = hostplatform.OpenShift
	}
	ocp := platform == hostplatform.OpenShift
	// Preserve successfully parsed user input in partial reports even when a
	// release-catalog overlay fails. Operational validation still follows the
	// existing soft-failure path below and skips config-derived version checks.
	if cfg != nil {
		reportConfig = cfg
		if cfg.NetworkOperator != nil {
			skipNetworkOperatorHelm = cfg.NetworkOperator.SkipHelmChart
		}
		if ocp {
			skipNetworkOperatorHelm = true
		}
		validationCfg = config.NormalizeValidationConfig(cfg.Validation)
	}
	if cfgErr == nil && cfg != nil && cfg.NVAIERelease != "" {
		assessment = pendingNVAIE(cfg.NVAIERelease, "Live NVAIE observations have not completed")
	}
	if cfgErr != nil && (assessment != nil || request.NVAIERelease.Set) {
		if assessment != nil {
			assessment = pendingNVAIE(assessment.Release, "Configuration resolution failed: "+cfgErr.Error())
		}
		return exitWithReport(apperrors.NewValidationError("NVAIE configuration resolution failed", cfgErr, "Align nvaieRelease and the selected Network Operator release"))
	}
	if request.NVAIERelease.Set && strings.TrimSpace(request.NVAIERelease.Value) == "" {
		return exitWithReport(apperrors.NewValidationError("--nvaie-release must not be empty", nil, "Omit the flag to use saved intent"))
	}
	if cfgErr != nil {
		log.Log.V(1).Info("user-config not loaded; version check will be skipped",
			"path", cfgPath, "error", cfgErr.Error())
	} else if cfg != nil {
		if cfg.NetworkOperator != nil && cfg.NetworkOperator.Namespace != "" {
			operatorNamespace = cfg.NetworkOperator.Namespace
		}
		if cfg.NetworkOperator != nil {
			selectedRelease = cfg.NetworkOperator.SelectedRelease
		}
		if cfg.Profile != nil && cfg.Profile.Routing != "" {
			profileRouting = cfg.Profile.Routing
		}
		clusterConfig = cfg.ClusterConfig
	}
	// Compare the saved host package snapshot even when the container driver
	// was explicitly enabled. That override does not make incompatible host
	// DOCA releases match the selected Network Operator release SBOM.
	if cfg != nil {
		if err := config.ValidateDOCAHostObservations(cfg); err != nil {
			return exitWithReport(apperrors.NewValidationError("invalid host DOCA-HOST observations", err, "Run discovery again to refresh host package evidence"))
		}
		docaHostIssues = releases.DOCAHostIssues(cfg)
		if len(docaHostIssues) > 0 {
			// Retain known evidence if later initialization fails. A version
			// mismatch does not prevent independent live checks from running.
			if assessment != nil {
				assessment.Components = []nvaie.ComponentResult{nvaie.AssessDOCAHost(assessment.Release, *savedDOCAHost(cfg))}
			}
			if request.OutputFormat == "json" {
				_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"docaHostIssues": docaHostIssues})
			} else {
				fmt.Fprintf(os.Stderr, "DOCA-HOST compatibility failed (discovery snapshot): %s\n", strings.Join(docaHostIssues, "; "))
			}
		}
	}
	if err := applyValidationOverrides(request, validationCfg); err != nil {
		return exitWithReport(apperrors.NewValidationError(
			"invalid validation configuration",
			err,
			"Use --validation-mode quick|full|strict, --validation-checks gateway,icmp,rping,ib_write_bw, and positive RDMA parameter values",
		))
	}

	connectivityEnabled := validationConnectivityEnabled(validationCfg)
	connectivityChecks := connectivityChecksFromConfig(validationCfg)
	junit.Configured = true
	junit.Enabled = connectivityEnabled
	junit.Checks = connectivityChecks
	junit.RequireCoverage = ocp && connectivityEnabled
	junit.Fabric, _ = junitFabric(cfg)
	if request.JUnitPath != "" && connectivityEnabled {
		junit.Fabric, err = junitFabric(cfg)
		if err != nil {
			return exitWithReport(apperrors.NewValidationError("JUnit connectivity naming requires a fabric", err,
				"Set profile.fabric to ethernet or infiniband in the cluster config"))
		}
	}
	connectivityOnly := false
	if connectivityEnabled {
		if cfgErr != nil {
			return exitWithReport(apperrors.NewValidationError(
				"cluster config required for connectivity validation",
				cfgErr,
				"Provide a readable --user-config with profile.routing and validation.gpuDirect.enabled",
			))
		}
		if err := validateRequiredConnectivityConfig(userOwnedCfgPath, cfg, connectivityChecks); err != nil {
			return exitWithReport(apperrors.NewValidationError(
				"insufficient cluster config for connectivity validation",
				err,
				"Set profile.routing and validation.gpuDirect.enabled explicitly; GPUDirect also requires worker and rail topology",
			))
		}
		objects, refs, err := connectivity.ExampleDaemonSets(reportBundle)
		if err != nil {
			return exitWithReport(apperrors.NewValidationError(
				"invalid connectivity test workload",
				err,
				"Provide an apps/v1 test DaemonSet in an *example*.yaml file under --deployment-files",
			))
		}
		if err := validateConnectivityDaemonSets(objects, refs, connectivityChecks); err != nil {
			return exitWithReport(apperrors.NewValidationError(
				"invalid connectivity test workload",
				err,
				"Provide an apps/v1 test DaemonSet with a namespace and the containers required by the selected checks",
			))
		}
		hasDeploymentInputs := hasDeploymentValidationInputsBundle(reportBundle)
		connectivityOnly = !hasDeploymentInputs
		junit.RequireCoverage = junit.RequireCoverage || connectivityOnly
	}

	if !connectivityOnly && cfgErr == nil && cfg != nil {
		for _, g := range cfg.ClusterConfig {
			if len(g.PresetDeviation) == 0 {
				continue
			}
			presetDeviations = append(presetDeviations, groupDeviationReport{
				Group:       g.Identifier,
				MachineType: g.MachineType,
				GPUType:     g.GPUType,
				Deviations:  g.PresetDeviation,
			})
		}
		// Re-run preset matching only when the deployment-validation inputs
		// are present. A test-workload-only directory deliberately selects
		// connectivity-only validation.
		presetResults = presetmatch.MatchAllWithCatalog(cfg, presetCatalog)
	}

	log.Log.Info("Validating deployment",
		"kubeconfig", resolved,
		"manifestDir", manifestDir,
		"connectivityOnly", connectivityOnly,
		"operatorNamespace", operatorNamespace,
		"selectedRelease", selectedRelease)

	k8sClient, restConfig, err := runner.newKubeClient(resolved)
	if err != nil {
		return exitWithReport(apperrors.NewClusterError(
			"failed to create Kubernetes client",
			err,
			"Check that kubeconfig is valid and the cluster is reachable",
		))
	}
	reportClient = k8sClient
	reportRestConfig = restConfig
	if assessment != nil {
		workers := []string{}
		if cfg != nil {
			for _, group := range cfg.ClusterConfig {
				workers = append(workers, group.WorkerNodes...)
			}
		}
		observer := runner.assessNVAIE
		if observer == nil {
			observer = assessNVAIE
		}
		var docaHost *nvaie.DOCAHostEvidence
		installed, _, _ := config.DOCAHostCoverage(cfg)
		if installed > 0 || (cfg != nil && cfg.DOCADriver != nil && !cfg.DOCADriver.Enable) {
			docaHost = savedDOCAHost(cfg)
		}
		assessment = observer(operationContext, restConfig, assessment.Release, workers, docaHost)
	}

	ctx := operationContext
	verdict := validationVerdict{OK: true, VersionOK: true}
	componentMismatch := false
	helmValuesMismatch := false
	strayMismatch := false

	// emitReport writes the HTML file synchronously on every remaining exit
	// path, including success, in-progress no-op, and connectivity failure.
	emitReport := func() {
		overall := computeOverallVerdict(verdict, componentCheck, helmValuesCheck, strayCheck, matrix, presetResults,
			connectivityChecks, ocp && connectivityEnabled)
		if connectivityOnly {
			overall = connectivityOnlyVerdict(matrix, connectivityChecks)
		}
		overall = nvaieVerdict(overall, assessment)
		if len(docaHostIssues) > 0 {
			overall.Pass = false
			overall.Reasons = append(overall.Reasons, docaHostIssues...)
		}
		emitVerdictBanner(overall, request.OutputFormat)
		reportWriteErr = writeHTMLReportIfWanted(ctx, k8sClient, restConfig, reportBundle, request.DeploymentFiles,
			operatorNamespace, versionCheck, componentCheck, helmValuesCheck, strayCheck, results, &matrix, &warnings,
			presetResults, overall, reportConfig, request.OutputFormat,
			request.ReportPath, request.Version, request.Kubeconfig, assessment)
	}

	if !connectivityOnly {

		checkStarted := time.Now()
		if skipNetworkOperatorHelm {
			versionCheck = &networkoperatorplugin.VersionCheck{Skipped: true, Reason: skipNetworkOperatorHelmReason}
		} else {
			var vcErr error
			versionCheck, vcErr = networkoperatorplugin.CheckHelmReleaseVersion(ctx, k8sClient, operatorNamespace, selectedRelease)
			if vcErr != nil {
				return exitWithReport(apperrors.NewClusterError(
					"version check failed",
					vcErr,
					"Check that the kubeconfig has list-secrets permission in the operator namespace",
				))
			}
		}
		log.Log.V(1).Info("validation check completed", "check", "Network Operator version",
			"skipped", versionCheck.Skipped, "duration", time.Since(checkStarted).Round(time.Millisecond).String())

		// Cross-check the NicClusterPolicy + NicNodePolicy
		// component versions against the catalog and any plan daemon
		// override. A failed lookup turns into ComponentCheck.Skipped, not
		// a hard exit, because the underlying Helm release check
		// already covers the dominant "wrong operator version"
		// case. The per-component breakdown is most useful when
		// catching out-of-band kubectl edits or partial upgrades.
		checkStarted = time.Now()
		ccCheck, ccErr := networkoperatorplugin.CheckComponentVersionsFromBundle(ctx, k8sClient, selectedRelease, reportBundle)
		log.Log.V(1).Info("validation check completed", "check", "component versions",
			"success", ccErr == nil, "duration", time.Since(checkStarted).Round(time.Millisecond).String())
		if ccErr != nil {
			log.Log.V(1).Info("component-version check failed", "error", ccErr.Error())
		}
		componentCheck = ccCheck

		// Helm values drift: compare the deployed release's
		// user-supplied values against the values.yaml that
		// `l8k generate` produced. Mismatches mean re-running
		// `l8k deploy` would change the chart configuration —
		// exit code 4, same as a version mismatch.
		checkStarted = time.Now()
		var hvCheck *networkoperatorplugin.HelmValuesCheck
		var hvErr error
		if skipNetworkOperatorHelm {
			hvCheck = &networkoperatorplugin.HelmValuesCheck{Skipped: true, Reason: skipNetworkOperatorHelmReason}
		} else {
			hvCheck, hvErr = networkoperatorplugin.CheckHelmReleaseValuesFromBundle(ctx, restConfig, operatorNamespace, reportBundle)
		}
		log.Log.V(1).Info("validation check completed", "check", "Helm values drift",
			"success", hvErr == nil, "duration", time.Since(checkStarted).Round(time.Millisecond).String())
		if hvErr != nil {
			log.Log.V(1).Info("helm-values check failed", "error", hvErr.Error())
		}
		helmValuesCheck = hvCheck

		// Stray-CRs: any Network Operator-managed CR in the operator
		// namespace (or cluster-scoped Kinds cluster-wide) that l8k did
		// NOT render. Surfaces as a soft fail — the verdict picks it up,
		// the HTML report lists every offender, and the user can sweep
		// them with `l8k deploy --overwrite-existing`.
		checkStarted = time.Now()
		genRefs, scanErr := preflight.GeneratedManifestRefs(reportBundle)
		if scanErr != nil {
			return exitWithReport(apperrors.NewValidationError("invalid expected manifest inventory", scanErr, "Reload the deployment artifacts"))
		}
		stray := preflight.CheckStrayCRs(ctx, preflight.Inputs{
			KubeClient:         k8sClient,
			OperatorNamespace:  operatorNamespace,
			GeneratedManifests: genRefs,
		})
		log.Log.V(1).Info("validation check completed", "check", "stray custom resources",
			"success", scanErr == nil, "mismatches", len(stray.Mismatches),
			"duration", time.Since(checkStarted).Round(time.Millisecond).String())
		strayCheck = &stray

		var valErr error
		checkStarted = time.Now()
		results, valErr = networkoperatorplugin.ValidateBundle(ctx, k8sClient, reportBundle, cfg, platform)
		log.Log.V(1).Info("validation check completed", "check", "manifest readiness",
			"success", valErr == nil, "objects", len(results),
			"duration", time.Since(checkStarted).Round(time.Millisecond).String())
		if valErr != nil {
			return exitWithReport(apperrors.NewGeneralError(
				"manifest validation failed",
				valErr,
			))
		}

		// Optional `--wait`: poll until every in-progress manifest
		// reaches a terminal state (or the deadline elapses). The
		// loop re-runs the registry-backed validate every 10s. The
		// final results / verdict are emitted normally below.
		if request.Wait > 0 {
			results = waitForReconcile(ctx, ctrlclient.Client(k8sClient), reportBundle, results, request.Wait, platform, cfg)
		}

		verdict = emitValidationReport(versionCheck, results, presetDeviations, request.OutputFormat)
		emitComponentVersionReport(componentCheck, request.OutputFormat)
		emitPresetMatchReport(presetResults, request.OutputFormat)
		warnings = append(warnings, collectVerdictWarnings(verdict)...)
		if componentCheck != nil && !componentCheck.Skipped && !componentCheck.AllMatch {
			warnings = append(warnings, "Component versions in NicClusterPolicy / NicNodePolicy differ from the expected versions — see the report's components section.")
		}

		// `--connectivity` runs the data-plane matrix when no manifest
		// is broken (error or missing). Version mismatches (Helm
		// release or per-component) are *not* fatal here — the cluster
		// is still up, so the connectivity tests are still meaningful;
		// the final verdict picks up the mismatch as a fail reason.
		// In-progress (without errors) exits 0 for Kubernetes so
		// operators can re-run later. OpenShift requires connectivity
		// coverage and fails when the matrix cannot run yet.
		componentMismatch = componentCheck != nil && !componentCheck.Skipped && !componentCheck.AllMatch
		helmValuesMismatch = helmValuesCheck != nil && !helmValuesCheck.Skipped && !helmValuesCheck.AllMatch
		strayMismatch = strayCheck != nil && strayCheck.Failed()
		switch {
		case verdict.HasError || verdict.HasMissing:
			emitReport()
			return apperrors.NewExitStatus(apperrors.ExitDeployment)
		case verdict.HasInProgress:
			if request.OutputFormat != "json" {
				fmt.Fprintln(os.Stderr, "\nNote: some manifests are still reconciling. Re-run later or use --wait to block.")
			}
			if validationConnectivityEnabled(validationCfg) && request.OutputFormat != "json" {
				fmt.Fprintln(os.Stderr, "Connectivity matrix skipped — cluster has in-progress manifests.")
			}
			warnings = append(warnings, "Connectivity matrix skipped — cluster has in-progress manifests.")
			emitReport()
			if len(docaHostIssues) > 0 || assessment != nil && !assessment.Passed() || ocp && connectivityEnabled || !verdict.VersionOK || componentMismatch || helmValuesMismatch || strayMismatch {
				return apperrors.NewExitStatus(apperrors.ExitDeployment)
			}
			return nil
		}
	} else {
		log.Log.Info("Deployment validation inputs not found; running connectivity checks only",
			"manifestDir", manifestDir)
	}

	if connectivityEnabled {
		uiOutput, _ := ui.NewOutputForFormat(request.OutputFormat, request.AutoApprove)
		ctxWithUI := ui.WithOutput(ctx, uiOutput)
		m, err := runner.runConnectivityMatrix(ctxWithUI, k8sClient, restConfig, uiOutput, reportBundle, connectivity.Options{
			IPAMNamespace:           operatorNamespace,
			ManifestDir:             manifestDir,
			OpenShift:               ocp,
			Timeout:                 request.ConnectivityTime,
			Keep:                    request.Keep,
			Mode:                    connectivity.Mode(validationCfg.Mode),
			Routing:                 profileRouting,
			Checks:                  connectivityChecks,
			RPingIterations:         validationCfg.RDMA.RPingIterations,
			IBWriteSize:             validationCfg.RDMA.IBWriteSize,
			IBWriteMinBandwidthGbps: *validationCfg.RDMA.IBWriteMinBandwidthGbps,
			ClusterConfig:           clusterConfig,
		})
		matrix = m
		if err != nil {
			return exitWithReport(apperrors.NewClusterError(
				"connectivity matrix failed",
				err,
				"Re-run with --log-level trace for bounded command output; add --keep to inspect the test DaemonSet",
			))
		}
		if request.OutputFormat == "json" {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
				"connectivity": matrix,
			})
		}
		if matrix != nil && matrix.Skipped != nil {
			warnings = append(warnings, "Connectivity matrix skipped: "+matrix.Skipped.Reason)
		}
	}

	emitReport()
	if connectivityOnly && !connectivityOnlyVerdict(matrix, connectivityChecks).Pass {
		return apperrors.NewExitStatus(apperrors.ExitDeployment)
	}
	// Final exit code unifies every gating signal: matrix failures,
	// version/component mismatches, AND preset deviations all fail
	// the verdict, but the matrix still gets a chance to run when
	// the only problem is a stale Helm release / catalog mismatch
	// / hardware drift from the catalog preset.
	matrixFailed := matrix != nil && matrix.Summary.Failed > 0
	coverageFailed := ocp && connectivityEnabled && !connectivityOnlyVerdict(matrix, connectivityChecks).Pass
	if len(docaHostIssues) > 0 || assessment != nil && !assessment.Passed() || matrixFailed || coverageFailed || !verdict.VersionOK || componentMismatch || helmValuesMismatch || strayMismatch || hasPresetDeviation(presetResults) {
		return apperrors.NewExitStatus(apperrors.ExitDeployment)
	}
	return nil
}
