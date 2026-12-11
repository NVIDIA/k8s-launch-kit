// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: Apache-2.0

package configflags

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/pflag"

	"github.com/nvidia/k8s-launch-kit/pkg/config"
	"github.com/nvidia/k8s-launch-kit/pkg/configinput"
)

// SetPaths lists user-owned fields supported by this command. Observations,
// release coordinates and coordinated flags have their own resolution rules.
func SetPaths(scope Scope) []string {
	switch scope {
	case ScopeRoot, ScopeGenerate, ScopeDiscover:
	default:
		return nil
	}
	paths := []string{"sriov.numVfs", "sriov.resourceName", "profile.multirail", "maintenance.maxUnavailable", "networkOperator.imagePullSecrets"}
	if scope != ScopeDiscover {
		paths = append(paths, "networkNamespaces")
	}
	return paths
}

const setPathsAnnotation = "launchkit.nvidia.com/set-paths"

func bindSet(flags *pflag.FlagSet, scope Scope) error {
	paths := SetPaths(scope)
	if len(paths) == 0 {
		return nil
	}
	if flags.Lookup("set") != nil {
		return fmt.Errorf("flag --set is already registered")
	}
	flags.StringArray("set", nil, "Override one Host config path=value (repeatable, JSON for lists). Supported paths: "+strings.Join(paths, ", "))
	return flags.SetAnnotation("set", setPathsAnnotation, paths)
}

func collectSet(flags *pflag.FlagSet, inputs *configinput.Values) error {
	flag := flags.Lookup("set")
	if flag == nil || !flag.Changed {
		return nil
	}
	assignments, err := flags.GetStringArray("set")
	if err != nil {
		return err
	}
	paths := flag.Annotations[setPathsAnnotation]
	var overrides []configinput.Override
	positions := make(map[string]int)
	for _, assignment := range assignments {
		path, raw, found := strings.Cut(assignment, "=")
		if !found || path == "" {
			return fmt.Errorf("--set expects path=value")
		}
		if !slices.Contains(paths, path) {
			for _, def := range Definitions() {
				if flags.Lookup(def.FlagName) != nil && slices.Contains(def.ConfigPaths, path) {
					return fmt.Errorf("--set does not support %q here; use --%s", path, def.FlagName)
				}
			}
			return fmt.Errorf("unsupported --set path %q here; supported paths: %s", path, strings.Join(paths, ", "))
		}
		for _, named := range inputs.Overrides {
			if named.Path == path {
				return fmt.Errorf("--set %s conflicts with --%s", path, named.Flag)
			}
		}
		value, err := parseSetValue(path, raw)
		if err != nil {
			return fmt.Errorf("--set %s: %w", path, err)
		}
		override := configinput.Override{Flag: "set", Path: path, Value: value}
		if i, ok := positions[path]; ok {
			overrides[i] = override
		} else {
			positions[path] = len(overrides)
			overrides = append(overrides, override)
		}
	}
	inputs.Overrides = append(inputs.Overrides, overrides...)
	return nil
}

func parseSetValue(path, raw string) (any, error) {
	typ, err := configPathType(path)
	if err != nil {
		return nil, err
	}
	switch typ {
	case reflect.TypeFor[string]():
		return raw, nil
	case reflect.TypeFor[int]():
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("expected a base-10 integer")
		}
		return n, nil
	case reflect.TypeFor[bool]():
		switch raw {
		case "true", "false":
			return raw == "true", nil
		}
		return nil, fmt.Errorf("expected true or false")
	case reflect.TypeFor[*config.IntOrPercent]():
		if pct, ok := strings.CutSuffix(raw, "%"); ok {
			if _, err := strconv.Atoi(pct); err == nil {
				return *config.IntOrPercentFromString(raw), nil
			}
		}
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil {
			return nil, fmt.Errorf("expected a base-10 int32 or percentage")
		}
		return *config.IntOrPercentFromInt32(int32(n)), nil
	case reflect.TypeFor[[]string]():
		var items []*string
		if err := json.Unmarshal([]byte(raw), &items); err != nil || items == nil {
			return nil, fmt.Errorf("expected a JSON array of strings")
		}
		values := make([]string, len(items))
		for i, item := range items {
			if item == nil {
				return nil, fmt.Errorf("expected a string at index %d, got null", i)
			}
			values[i] = *item
		}
		return values, nil
	default:
		return nil, fmt.Errorf("unsupported field type %s", typ)
	}
}
