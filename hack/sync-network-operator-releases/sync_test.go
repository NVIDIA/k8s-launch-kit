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

package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type fakeGitHub struct {
	branches map[string]bool
	files    map[string]string
	requests []string
}

func (f *fakeGitHub) ServeHTTP(response http.ResponseWriter, request *http.Request) {
	f.requests = append(f.requests, request.URL.RequestURI())

	const branchPrefix = "/repos/Mellanox/network-operator/branches/"
	if strings.HasPrefix(request.URL.Path, branchPrefix) {
		branch, err := url.PathUnescape(strings.TrimPrefix(request.URL.Path, branchPrefix))
		if err != nil {
			http.Error(response, err.Error(), http.StatusBadRequest)
			return
		}
		if !f.branches[branch] {
			http.NotFound(response, request)
			return
		}
		response.WriteHeader(http.StatusOK)
		_, _ = response.Write([]byte(`{}`))
		return
	}

	const contentsPath = "/repos/Mellanox/network-operator/contents/hack/release.yaml"
	if request.URL.Path == contentsPath {
		ref := request.URL.Query().Get("ref")
		releaseFile, ok := f.files[ref]
		if !ok {
			http.NotFound(response, request)
			return
		}
		response.WriteHeader(http.StatusOK)
		_, _ = response.Write([]byte(releaseFile))
		return
	}

	http.NotFound(response, request)
}

type catalogReleaseValues struct {
	NetworkOperator struct {
		Version            string `yaml:"version"`
		ComponentVersion   string `yaml:"componentVersion"`
		Repository         string `yaml:"repository"`
		OperatorRepository string `yaml:"operatorRepository"`
		HelmRepoURL        string `yaml:"helmRepoURL"`
	} `yaml:"networkOperator"`
	DOCADriver struct {
		Version string `yaml:"version"`
	} `yaml:"docaDriver"`
	XPlane struct {
		Repository string `yaml:"repository"`
		Version    string `yaml:"version"`
	} `yaml:"xPlane"`
	Validation struct {
		Image string `yaml:"image"`
	} `yaml:"validation"`
}

func TestSyncCatalogUpdatesAllReleasesAndFallsBackForLatest(t *testing.T) {
	catalogPath := writeTestCatalog(t, testCatalogYAML())
	fake := &fakeGitHub{
		branches: map[string]bool{
			"v26.1.x": true,
			"v26.7.x": false,
			"master":  true,
		},
		files: map[string]string{
			"v26.1.x": upstreamReleaseYAML(
				"v26.1.2",
				stableOperatorRepository,
				stableComponentRepository,
				"doca3.3.0-26.01-1.0.0.0-6",
			),
			"master": upstreamReleaseYAML(
				"v26.7.0-rc.1",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca3.5.0-26.07-0.5.1.0-0",
			),
		},
		requests: nil,
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	result, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "test-token",
		HTTPClient:  server.Client(),
	})
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Len(t, result.Updates, 2)
	assert.Equal(t, "v26.1.x", result.Updates[0].Ref)
	assert.Equal(t, fallbackBranch, result.Updates[1].Ref)

	updated := readTestCatalog(t, catalogPath)
	assert.Contains(t, string(updated), "# Test release catalog")

	var catalog struct {
		Releases map[string]catalogReleaseValues `yaml:"releases"`
	}
	require.NoError(t, yaml.Unmarshal(updated, &catalog))
	require.Len(t, catalog.Releases, 2)

	stable := catalog.Releases["26.1"]
	assert.Equal(t, "v26.1.2", stable.NetworkOperator.Version)
	assert.Equal(t, "network-operator-v26.1.2", stable.NetworkOperator.ComponentVersion)
	assert.Equal(t, stableComponentRepository, stable.NetworkOperator.Repository)
	assert.Equal(t, stableOperatorRepository, stable.NetworkOperator.OperatorRepository)
	assert.Equal(t, stableHelmRepoURL, stable.NetworkOperator.HelmRepoURL)
	assert.Equal(t, "doca3.3.0-26.01-1.0.0.0-6", stable.DOCADriver.Version)
	assert.Equal(t, "registry.example/validation:26.1", stable.Validation.Image)

	latest := catalog.Releases["26.7"]
	assert.Equal(t, "v26.7.0-rc.1", latest.NetworkOperator.Version)
	assert.Equal(t, "network-operator-v26.7.0-rc.1", latest.NetworkOperator.ComponentVersion)
	assert.Equal(t, stagingComponentRepository, latest.NetworkOperator.Repository)
	assert.Equal(t, stagingOperatorRepository, latest.NetworkOperator.OperatorRepository)
	assert.Equal(t, stagingHelmRepoURL, latest.NetworkOperator.HelmRepoURL)
	assert.Equal(t, "doca3.5.0-26.07-0.5.1.0-0", latest.DOCADriver.Version)
	assert.Equal(t, "registry.example/validation:26.7", latest.Validation.Image)

	beforeSecondRun := append([]byte(nil), updated...)
	secondResult, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "test-token",
		HTTPClient:  server.Client(),
	})
	require.NoError(t, err)
	assert.False(t, secondResult.Changed)
	assert.Empty(t, secondResult.Updates)
	assert.Equal(t, beforeSecondRun, readTestCatalog(t, catalogPath))
}

func TestSyncCatalogDoesNotFallbackForOlderRelease(t *testing.T) {
	catalogPath := writeTestCatalog(t, testCatalogYAML())
	fake := &fakeGitHub{
		branches: map[string]bool{
			"v26.1.x": false,
			"v26.7.x": true,
			"master":  true,
		},
		files:    map[string]string{},
		requests: nil,
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	_, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "",
		HTTPClient:  server.Client(),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `release branch "v26.1.x" does not exist`)
	assert.NotContains(t, strings.Join(fake.requests, "\n"), "/branches/master")
}

func TestSyncCatalogKeepsCurrentGAUntilCandidateIsGA(t *testing.T) {
	original := stable264CatalogYAML()
	catalogPath := writeTestCatalog(t, original)
	fake := &fakeGitHub{
		branches: map[string]bool{
			"v26.4.x": true,
		},
		files: map[string]string{
			"v26.4.x": upstreamReleaseYAML(
				"v26.4.2-rc.1",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca3.4.1-26.04-1.2.0.0-0",
			),
		},
		requests: nil,
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	result, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "",
		HTTPClient:  server.Client(),
	})
	require.NoError(t, err)
	assert.False(t, result.Changed)
	assert.Empty(t, result.Updates)
	require.Len(t, result.Preserved, 1)
	assert.Equal(t, "26.4", result.Preserved[0].Release)
	assert.Equal(t, "v26.4.x", result.Preserved[0].Ref)
	assert.Equal(t, "v26.4.1", result.Preserved[0].CurrentOperatorVersion)
	assert.Equal(t, "v26.4.2-rc.1", result.Preserved[0].CandidateOperatorVersion)
	assert.Equal(t, []byte(original), readTestCatalog(t, catalogPath))

	fake.files["v26.4.x"] = upstreamReleaseYAML(
		"v26.4.2",
		stableOperatorRepository,
		stableComponentRepository,
		"doca3.4.1-26.04-1.2.0.0-0",
	)

	result, err = syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "",
		HTTPClient:  server.Client(),
	})
	require.NoError(t, err)
	assert.True(t, result.Changed)
	require.Len(t, result.Updates, 1)
	assert.Empty(t, result.Preserved)

	var catalog struct {
		Releases map[string]catalogReleaseValues `yaml:"releases"`
	}
	require.NoError(t, yaml.Unmarshal(readTestCatalog(t, catalogPath), &catalog))
	updated := catalog.Releases["26.4"]
	assert.Equal(t, "v26.4.2", updated.NetworkOperator.Version)
	assert.Equal(t, "network-operator-v26.4.2", updated.NetworkOperator.ComponentVersion)
	assert.Equal(t, stableComponentRepository, updated.NetworkOperator.Repository)
	assert.Equal(t, stableOperatorRepository, updated.NetworkOperator.OperatorRepository)
	assert.Equal(t, stableHelmRepoURL, updated.NetworkOperator.HelmRepoURL)
	assert.Equal(t, "doca3.4.1-26.04-1.2.0.0-0", updated.DOCADriver.Version)
}

func TestSyncCatalogPreservesGAWhileUpdatingAnotherRelease(t *testing.T) {
	catalogPath := writeTestCatalog(t, testCatalogYAML())
	fake := &fakeGitHub{
		branches: map[string]bool{
			"v26.1.x": true,
			"v26.7.x": true,
		},
		files: map[string]string{
			"v26.1.x": upstreamReleaseYAML(
				"v26.1.2-rc.1",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca3.3.0-26.01-1.1.0.0-0",
			),
			"v26.7.x": upstreamReleaseYAML(
				"v26.7.0-rc.1",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca3.5.0-26.07-0.5.1.0-0",
			),
		},
		requests: nil,
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	result, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "",
		HTTPClient:  server.Client(),
	})
	require.NoError(t, err)
	assert.True(t, result.Changed)
	require.Len(t, result.Updates, 1)
	assert.Equal(t, "26.7", result.Updates[0].Release)
	require.Len(t, result.Preserved, 1)
	assert.Equal(t, "26.1", result.Preserved[0].Release)
	assert.Equal(t, "v26.1.1", result.Preserved[0].CurrentOperatorVersion)
	assert.Equal(t, "v26.1.2-rc.1", result.Preserved[0].CandidateOperatorVersion)

	var catalog struct {
		Releases map[string]catalogReleaseValues `yaml:"releases"`
	}
	require.NoError(t, yaml.Unmarshal(readTestCatalog(t, catalogPath), &catalog))

	preserved := catalog.Releases["26.1"]
	assert.Equal(t, "v26.1.1", preserved.NetworkOperator.Version)
	assert.Equal(t, "network-operator-v26.1.1", preserved.NetworkOperator.ComponentVersion)
	assert.Equal(t, stableComponentRepository, preserved.NetworkOperator.Repository)
	assert.Equal(t, stableOperatorRepository, preserved.NetworkOperator.OperatorRepository)
	assert.Equal(t, stableHelmRepoURL, preserved.NetworkOperator.HelmRepoURL)
	assert.Equal(t, "doca3.3.0-26.01-1.0.0.0-0", preserved.DOCADriver.Version)
	assert.Equal(t, "registry.example/validation:26.1", preserved.Validation.Image)

	updated := catalog.Releases["26.7"]
	assert.Equal(t, "v26.7.0-rc.1", updated.NetworkOperator.Version)
	assert.Equal(t, "doca3.5.0-26.07-0.5.1.0-0", updated.DOCADriver.Version)
}

func TestSyncCatalogRejectsMismatchedMasterWithoutWriting(t *testing.T) {
	original := testCatalogYAML()
	catalogPath := writeTestCatalog(t, original)
	fake := &fakeGitHub{
		branches: map[string]bool{
			"v26.1.x": true,
			"v26.7.x": false,
			"master":  true,
		},
		files: map[string]string{
			"v26.1.x": upstreamReleaseYAML(
				"v26.1.2",
				stableOperatorRepository,
				stableComponentRepository,
				"doca3.3.0-26.01-1.0.0.0-6",
			),
			"master": upstreamReleaseYAML(
				"v26.10.0-beta.1",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca3.6.0-26.10-0.1.0.0-0",
			),
		},
		requests: nil,
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	_, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "",
		HTTPClient:  server.Client(),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not belong to release line 26.7")
	assert.Equal(t, []byte(original), readTestCatalog(t, catalogPath))
}

func TestDesiredFromUpstreamRejectsInvalidArtifactMetadata(t *testing.T) {
	tests := []struct {
		name          string
		operatorRepo  string
		componentRepo string
		version       string
		expectedError string
	}{
		{
			name:          "unsupported operator repository",
			operatorRepo:  "registry.example.com/network-operator",
			componentRepo: stableComponentRepository,
			version:       "v26.4.1",
			expectedError: "unsupported NetworkOperator.repository",
		},
		{
			name:          "component version mismatch",
			operatorRepo:  stableOperatorRepository,
			componentRepo: stableComponentRepository,
			version:       "v26.7.0",
			expectedError: "does not belong to release line 26.4",
		},
		{
			name:          "component repository mismatch",
			operatorRepo:  stableOperatorRepository,
			componentRepo: stagingComponentRepository,
			version:       "v26.4.1",
			expectedError: "NetworkOperatorInitContainer.repository",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := desiredFromUpstream(
				"26.4",
				[]byte(upstreamReleaseYAML(
					test.version,
					test.operatorRepo,
					test.componentRepo,
					"doca3.4.1-26.04-1.1.0.0-1",
				)),
			)
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.expectedError)
		})
	}
}

func TestCatalogReleasesRequiresMajorMinorKeys(t *testing.T) {
	_, err := catalogReleases([]byte(`
releases:
  "26.01":
    networkOperator: {}
    docaDriver: {}
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must use MAJOR.MINOR format")
}

func TestLatestCatalogTag(t *testing.T) {
	tag, err := latestCatalogTag([]byte(testCatalogYAML()))
	require.NoError(t, err)
	assert.Equal(t, "v26.7.0-beta.4", tag)
}

func TestRequireNewerTag(t *testing.T) {
	require.NoError(t, requireNewerTag("v26.7.0-beta.5", "v26.7.0-beta.4"))
	require.NoError(t, requireNewerTag("v26.7.0-rc.1", "v26.7.0-beta.5"))
	require.NoError(t, requireNewerTag("v26.7.0", "v26.7.0-rc.1"))

	err := requireNewerTag("v26.7.0-beta.4", "v26.7.0-beta.5")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not newer")
}

func TestShouldKeepCurrentGA(t *testing.T) {
	tests := []struct {
		name      string
		current   string
		candidate string
		expected  bool
	}{
		{
			name:      "keep GA over release candidate",
			current:   "v26.4.1",
			candidate: "v26.4.2-rc.1",
			expected:  true,
		},
		{
			name:      "keep GA over beta",
			current:   "v26.4.1",
			candidate: "v26.4.2-beta.1",
			expected:  true,
		},
		{
			name:      "promote prerelease to GA",
			current:   "v26.4.2-rc.1",
			candidate: "v26.4.2",
			expected:  false,
		},
		{
			name:      "advance prerelease",
			current:   "v26.4.2-beta.1",
			candidate: "v26.4.2-rc.1",
			expected:  false,
		},
		{
			name:      "advance GA",
			current:   "v26.4.1",
			candidate: "v26.4.2",
			expected:  false,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual, err := shouldKeepCurrentGA(test.current, test.candidate)
			require.NoError(t, err)
			assert.Equal(t, test.expected, actual)
		})
	}
}

func writeTestCatalog(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "releases.yaml")
	require.NoError(t, os.WriteFile(path, []byte(contents), 0o644))
	return path
}

func readTestCatalog(t *testing.T, path string) []byte {
	t.Helper()
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	return contents
}

func testCatalogYAML() string {
	return `# Test release catalog
releases:
  "26.1":
    networkOperator:
      version: v26.1.1
      componentVersion: network-operator-v26.1.1
      repository: nvcr.io/nvidia/mellanox
      operatorRepository: nvcr.io/nvidia/cloud-native
      helmRepoURL: https://helm.ngc.nvidia.com/nvidia
    docaDriver:
      version: doca3.3.0-26.01-1.0.0.0-0
    validation:
      image: registry.example/validation:26.1
  "26.7":
    networkOperator:
      version: v26.7.0-beta.4
      componentVersion: network-operator-v26.7.0-beta.4
      repository: nvcr.io/nvstaging/mellanox
      operatorRepository: nvcr.io/nvstaging/mellanox
      helmRepoURL: https://helm.ngc.nvidia.com/nvstaging/mellanox
    docaDriver:
      version: doca3.5.0-26.07-0.4.2.0-0
    xPlane:
      repository: registry.example/xplane
      version: doca-3.5.0
    validation:
      image: registry.example/validation:26.7
`
}

func TestSyncCatalogAddsNewBetaReleaseFromMaster(t *testing.T) {
	catalogPath := writeTestCatalog(t, testCatalogYAML())
	fake := &fakeGitHub{
		branches: map[string]bool{
			"v26.1.x": true,
			"v26.7.x": true,
			"v27.1.x": false,
			"master":  true,
		},
		files: map[string]string{
			"v26.1.x": upstreamReleaseYAML(
				"v26.1.1",
				stableOperatorRepository,
				stableComponentRepository,
				"doca3.3.0-26.01-1.0.0.0-5",
			),
			"v26.7.x": upstreamReleaseYAML(
				"v26.7.0-beta.1",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca3.5.0-26.07-0.4.2.0-0",
			),
			"master": upstreamReleaseYAML(
				"v27.1.0-beta.1",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca4.0.0-27.01-016000-0",
			),
		},
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	result, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "test-token",
		HTTPClient:  server.Client(),
	})
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.NotEmpty(t, result.Updates)
	addedUpdate := result.Updates[len(result.Updates)-1]
	assert.Equal(t, "27.1", addedUpdate.Release)
	assert.Equal(t, fallbackBranch, addedUpdate.Ref)
	assert.Equal(t, "v27.1.0-beta.1", addedUpdate.NetworkOperatorVersion)
	assert.Equal(t, "doca4.0.0-27.01-016000-0", addedUpdate.DOCADriverVersion)

	updated := readTestCatalog(t, catalogPath)
	var catalog struct {
		Releases map[string]catalogReleaseValues `yaml:"releases"`
	}
	require.NoError(t, yaml.Unmarshal(updated, &catalog))
	require.Len(t, catalog.Releases, 3)

	added := catalog.Releases["27.1"]
	assert.Equal(t, "v27.1.0-beta.1", added.NetworkOperator.Version)
	assert.Equal(t, "network-operator-v27.1.0-beta.1", added.NetworkOperator.ComponentVersion)
	assert.Equal(t, stagingComponentRepository, added.NetworkOperator.Repository)
	assert.Equal(t, stagingOperatorRepository, added.NetworkOperator.OperatorRepository)
	assert.Equal(t, stagingHelmRepoURL, added.NetworkOperator.HelmRepoURL)
	assert.Equal(t, "doca4.0.0-27.01-016000-0", added.DOCADriver.Version)
	assert.Equal(t, "registry.example/xplane", added.XPlane.Repository)
	assert.Equal(t, "doca-3.5.0", added.XPlane.Version)
	assert.Equal(t, "registry.example/validation:26.7", added.Validation.Image)

	tag, err := latestCatalogTag(updated)
	require.NoError(t, err)
	assert.Equal(t, "v27.1.0-beta.1", tag)

	beforeSecondRun := append([]byte(nil), updated...)
	secondResult, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "test-token",
		HTTPClient:  server.Client(),
	})
	require.NoError(t, err)
	assert.False(t, secondResult.Changed)
	assert.Empty(t, secondResult.Updates)
	assert.Equal(t, beforeSecondRun, readTestCatalog(t, catalogPath))
}

func TestSyncCatalogAddsNewReleaseFromBranchWhenPresent(t *testing.T) {
	catalogPath := writeTestCatalog(t, stable264CatalogYAML())
	fake := &fakeGitHub{
		branches: map[string]bool{
			"v26.4.x": true,
			"v27.1.x": true,
			"master":  true,
		},
		files: map[string]string{
			"v26.4.x": upstreamReleaseYAML(
				"v26.4.1",
				stableOperatorRepository,
				stableComponentRepository,
				"doca3.4.1-26.04-1.1.0.0-1",
			),
			"master": upstreamReleaseYAML(
				"v27.1.0-beta.1",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca4.0.0-27.01-016000-0",
			),
			"v27.1.x": upstreamReleaseYAML(
				"v27.1.0-beta.2",
				stagingOperatorRepository,
				stagingComponentRepository,
				"doca4.0.0-27.01-017000-0",
			),
		},
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)

	result, err := syncCatalog(context.Background(), syncOptions{
		CatalogPath: catalogPath,
		APIBaseURL:  server.URL,
		Token:       "",
		HTTPClient:  server.Client(),
	})
	require.NoError(t, err)
	require.True(t, result.Changed)
	require.Len(t, result.Updates, 1)
	assert.Equal(t, "27.1", result.Updates[0].Release)
	assert.Equal(t, "v27.1.x", result.Updates[0].Ref)
	assert.Equal(t, "v27.1.0-beta.2", result.Updates[0].NetworkOperatorVersion)
}

func stable264CatalogYAML() string {
	return `# Test stable release catalog
releases:
  "26.4":
    networkOperator:
      version: v26.4.1
      componentVersion: network-operator-v26.4.1
      repository: nvcr.io/nvidia/mellanox
      operatorRepository: nvcr.io/nvidia/cloud-native
      helmRepoURL: https://helm.ngc.nvidia.com/nvidia
    docaDriver:
      version: doca3.4.1-26.04-1.1.0.0-1
    validation:
      image: registry.example/validation:26.4
`
}

func upstreamReleaseYAML(
	version string,
	operatorRepository string,
	componentRepository string,
	docaVersion string,
) string {
	return fmt.Sprintf(`
NetworkOperator:
  repository: %s
  version: %s
NetworkOperatorInitContainer:
  repository: %s
  version: network-operator-%s
Mofed:
  repository: %s
  version: %s
`,
		operatorRepository,
		version,
		componentRepository,
		version,
		componentRepository,
		docaVersion,
	)
}
