# NVIDIA Kubernetes Launch Kit

## How to Contribute

NVIDIA Kubernetes Launch Kit is [Apache 2.0 licensed](LICENSE) and accepts contributions via GitHub pull requests.
This document outlines some of the conventions on development workflow, commit message formatting,
contact points and other resources to make it easier to get your contribution accepted.

## Development Guide

Read [AGENTS.md](AGENTS.md) for repository navigation, behavior contracts,
build and test guidance, and the development workflow. These shared rules also
apply to agent-assisted contributions; `CLAUDE.md` points to the same guide.

### Continuous integration

Build, test, and lint jobs use `Mellanox/cloud-orchestration-reusable-workflows`.
Build, lint and the test matrix start independently. One build job checks the
native CLI and documentation before cross-compiling both Linux binaries.
The other builds Windows and both macOS binaries. Each uses its own Go cache
key. Lint caches its versioned binary and analysis data and still runs
`make lint` on every change.
Go and golangci-lint versions are selected centrally. CI retains documentation
contract checks and cross-platform builds, and combines race detection and
coverage in each test run. `make lint` installs a versioned local binary;
`GOLANGCILINT_VERSION` can select the same version used by CI.
The full race-and-coverage run uses a 45-minute per-package timeout because the
DPF lifecycle suite renders and verifies the retained operator schemas across
many failure paths. To reproduce that gate, use
`go test -v -race -timeout=45m -count=1 -coverprofile=coverage.out ./...`.
CI and release testing use the same twelve jobs. To reproduce a job, run
`bash scripts/test-ci.sh <index> 12` from the repository root.

| Index | Tests |
| --- | --- |
| 0 | All other packages, including subpackages of the dedicated packages |
| 1 | `pkg/dpf/app` |
| 2 | `pkg/dpf/generation` |
| 3 | `pkg/target/dpf` |
| 4–11 | Eight shards of `pkg/dpf/deployment` |

Each deployment shard takes every eighth name from the sorted list of top-level
tests, runnable examples and fuzz seed tests. Subtests run together and new
tests are picked up automatically. Each job writes its own coverage
profile and allows 60 minutes, including setup and compilation. Use the full
command above to measure combined repository coverage.

DPF deployment and generation fixtures use the pinned operator chart with optional Grafana
dashboards disabled, avoiding repeated parsing of dashboard JSON in lifecycle
cases. They retain the real operator resources and complete CRD schemas. The
bootstrap chart tests separately verify that default rendering includes both
dashboard ConfigMaps; production defaults are unchanged.
Dependency-drift tests use terminal observations and reject context-expiry errors
instead of treating a retryable condition's eventual timeout as successful rejection.

`Complete test suite` requires all CI test jobs, the build and lint checks to
succeed. Release jobs use the Go version from `go.mod` and GoReleaser waits for
every test job to pass. All test jobs run to completion if a peer fails.

Nightly Network Operator catalog synchronization creates or updates its PR, then
dispatches the same CI workflow for that commit and waits for all checks before
merging. The sync job allows 75 minutes to include CI's 60-minute budget and
synchronization setup.
Catalog-dependent tests must derive expected component versions from the catalog
so valid upstream patch updates do not break synchronization.

### Recreate the latest release

Maintainers can run **Actions → Recreate latest release → Run workflow**,
selecting the branch whose current commit should replace the release tag
(normally `main`). The workflow reads GitHub's latest published release, saves
its tag and display name, deletes that release and repository tag, then creates
a new release with the same tag and name at the selected commit. It explicitly
marks the release as latest and generates release notes automatically.

The workflow uses `GITHUB_TOKEN` with `contents: write` and `actions: write`;
no additional token is required. It explicitly dispatches `release.yml` and
`image-push-release.yml` at the recreated tag to rebuild the release assets and
container image. These builds run separately; check both runs before treating
the release as ready or recreating it again.

Deleting a release removes its existing assets and manual release-note edits.
The workflow stops before deletion if the latest release is unavailable,
immutable, or missing its tag. Later failures can leave the release or tag
absent; use the saved tag, name and target commit in the run summary to recover
before starting another recreation. Avoid concurrent publication or tag changes.

### Extension Contracts

Use the [contract index](openspec/README.md) to identify the integration boundaries
of a change. Explain relevant extension decisions and verification in the PR;
update specs when shared behavior or a documented exception changes. Ordinary
conforming changes do not require a new spec or an OpenSpec proposal. See the
index for optional pinned structural validation and its limits.

### Documentation in Every Change

Update the relevant documentation sections in the same PR when changing
behavior, commands, configuration, interfaces or development procedures. Use
the [documentation impact map](AGENTS.md#required-documentation-updates) to
identify affected guides, README examples, architecture diagrams and skill
playbooks, including their bundled references.

Keep `docs/` focused on operator procedures and reference material: what the
command does, where operations run, required inputs, outputs and recovery actions.
Keep architecture, implementation plans and contributor tooling in
[engineering documentation](engineering/README.md). Do not publish specific lab
clusters or development test-run history in user guides.

Before opening a PR:

- Update existing sections and examples to describe the resulting behavior.
- Check examples, links and any affected generated documentation.
- Run `make build` and `python3 scripts/check-docs.py --binary build/l8k` to
  check documented flags, navigation and offline generation examples.
- For procedural workflow changes, edit the repository-owned definitions under
  `openspec/workflows/` and regenerate with `python3 scripts/generate-workflow-docs.py`.
  Run `python3 -m unittest discover -s scripts -p 'test_generate_workflow_docs.py'`
  and `python3 scripts/generate-workflow-docs.py --check`. See the
  [workflow source contract](openspec/workflows/README.md); these are documentation
  inputs, not executable OpenSpec workflows or a runtime dependency.
- For site changes, install `requirements-docs.txt` in an isolated Python
  environment and run `mkdocs build --strict`.
- List documentation updates and validation in the PR description. If no
  documentation update is needed, explain why existing guidance remains accurate.

## Coding Style

Please follows the standard formatting recommendations and language idioms set out in [Effective Go](https://golang.org/doc/effective_go.html) and in the [Go Code Review Comments wiki](https://github.com/golang/go/wiki/CodeReviewComments).

## Format of the patch

Each patch is expected to comply with the following format:

```text
Change summary

More detailed explanation of your changes: Why and how.
Wrap it to 72 characters.
See [here] (http://chris.beams.io/posts/git-commit/)
for some more good advices.

[Fixes #NUMBER (or URL to the issue)]
```

For example:

```text
Fix poorly named identifiers
  
One identifier, fnname, in func.go was poorly named.  It has been renamed
to fnName.  Another identifier retval was not needed and has been removed
entirely.

Fixes #1
```

## Certificate of Origin

In order to get a clear contribution chain of trust we use the [signed-off-by language](https://01.org/community/signed-process)
used by the Linux kernel project.

DCO can be found [here](https://developercertificate.org/)

## Contributing Code

* Make sure to create an [Issue](https://github.com/NVIDIA/k8s-launch-kit/issues) for bug fix or the feature request.
* **For bugs**: For the bug fixes, please follow the issue template format while creating a issue.  If you have already found a fix, feel free to submit a Pull Request referencing the Issue you created. Include the `Fixes #` syntax to link it to the issue you're addressing.
* **For feature requests**, For the feature requests, please follow the issue template format while creating a feature requests.
  * Please make sure each PR are compiling and CI checks are passing.
  * In order to ensure your PR can be reviewed in a timely manner, please keep PRs small.

Once you're ready to contribute code back to this repo, start with these steps:

* Fork the project.
* Clone the fork to your machine:

```shell
git clone https://github.com/NVIDIA/k8s-launch-kit.git
```

* Create a topic branch with prefix `dev/` for your change and checkout that branch:

```shell
git checkout -b dev/some-topic-branch
```

* Make your changes to the code and add tests to cover contributed code.
* Run `make build && make test` to validate it builds and will not break current functionality.
* Commit your changes and push them to your fork.
* Open a pull request for the appropriate project.
* Maintainers will review your pull request, suggest changes, run tests and eventually merge or close the request.
