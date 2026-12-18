#!/usr/bin/env bash
# Copyright 2026 NVIDIA CORPORATION & AFFILIATES
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

# Keep these in matrix order after the general packages job. Exclude only the
# exact packages below, so their subpackages still run in the general job.
module=github.com/nvidia/k8s-launch-kit
dedicated=("$module/pkg/dpf/app" "$module/pkg/dpf/generation" "$module/pkg/target/dpf")
deployment="$module/pkg/dpf/deployment"
first_shard=$((1 + ${#dedicated[@]}))
if [[ $# != 2 || ! $1 =~ ^(0|[1-9][0-9]*)$ || ! $2 =~ ^[1-9][0-9]*$ ]] || (( $2 <= first_shard || $1 >= $2 )); then
    echo 'Usage: scripts/test-ci.sh <zero-based job index> <total jobs including all package jobs>' >&2
    exit 2
fi
job=$1
jobs=$2
flags=(-v -race -timeout=45m -count=1)
if (( job == 0 )); then
    packages=$(go list ./... | grep -Fvx -f <(printf '%s\n' "$deployment" "${dedicated[@]}"))
    if [[ -z $packages ]]; then
        echo 'No packages found outside the dedicated jobs' >&2
        exit 1
    fi
    targets=()
    while IFS= read -r pkg; do targets+=("$pkg"); done <<< "$packages"
    coverage="coverage-packages.out"
elif (( job < first_shard )); then
    targets=("${dedicated[job - 1]}")
    coverage="coverage-package-$job.out"
else
    # Keep a top-level test and all its subtests together. Use the same
    # instrumentation for listing and running to reuse the compiled packages.
    shard=$((job - first_shard))
    selection=$(go test -race -cover -list '^(Test|Example|Fuzz)' "$deployment" |
        LC_ALL=C sort |
        awk -v shard="$shard" -v shards="$((jobs - first_shard))" '
            /^(Test|Example|Fuzz)[^[:space:]]*$/ {
                if (count++ % shards == shard) print
            }
        ' | paste -sd '|' -)
    if [[ -z $selection ]]; then
        echo "No deployment tests found for job $job of $jobs" >&2
        exit 1
    fi
    targets=(-run "^($selection)$" "$deployment")
    coverage="coverage-deployment-$((shard + 1)).out"
fi

go test "${flags[@]}" -coverprofile="$coverage" "${targets[@]}"
go tool cover -func="$coverage"
