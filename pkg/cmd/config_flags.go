// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"github.com/spf13/cobra"

	"github.com/nvidia/k8s-launch-kit/pkg/configflags"
	apperrors "github.com/nvidia/k8s-launch-kit/pkg/errors"
	"github.com/nvidia/k8s-launch-kit/pkg/options"
	"github.com/nvidia/k8s-launch-kit/pkg/target"
)

func mustBindConfigFlags(cmd *cobra.Command, opts *options.Options, scope configflags.Scope) {
	if err := configflags.Bind(cmd.Flags(), opts, scope); err != nil {
		panic(err)
	}
	if cmd.Flags().Lookup("set") != nil {
		setFlagGroup(cmd, "set", GroupCommon)
		setFlagTargetScope(cmd, []target.Name{target.Host}, "set")
	}
}

func collectConfigFlags(cmd *cobra.Command, template options.Options, args []string) options.Options {
	if cmd.Flags().Changed("set") && len(args) > 0 {
		exitWithError(apperrors.NewValidationError("unexpected positional argument with --set", nil, "Quote each path=value assignment as one argument"), outputFormat)
	}
	opts := template
	if err := configflags.Collect(cmd.Flags(), &opts); err != nil {
		exitWithError(apperrors.NewValidationError(err.Error(), nil, "See --help for supported --set paths"), outputFormat)
	}
	return opts
}
