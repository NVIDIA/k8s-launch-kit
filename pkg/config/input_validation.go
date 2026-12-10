// Copyright 2026 NVIDIA CORPORATION & AFFILIATES.
//
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// A null field is absent from the user layer. A null item in a typed list or
// map would instead bind to the Go element's zero value in yaml.v2.
func validateInputField(node *yaml.Node, typ reflect.Type, path string) error {
	node = aliasTarget(node)
	if isNullNode(node) {
		return decodeInputScalar(node, new(any), path)
	}
	return validateInputNode(node, typ, path)
}

// validateInputNode follows aliases at their use site so an extension may
// supply an anchor to any typed field. DecodeInput checks for cycles first.
func validateInputNode(node *yaml.Node, typ reflect.Type, path string) error {
	node = aliasTarget(node)
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}

	if typ == reflect.TypeFor[IntOrPercent]() {
		switch inputScalarTag(node) {
		case "!!int":
			return validateInputNode(node, reflect.TypeFor[int32](), path)
		case "!!str":
			return nil
		case "!!timestamp":
			// yaml.v2 decodes timestamps into interface{} as strings.
			return decodeInputScalar(node, new(string), path)
		}
		return inputTypeError(node, path, "an integer or percentage string")
	}
	switch typ.Kind() {
	case reflect.Struct, reflect.Map:
		if node.Kind != yaml.MappingNode || node.Tag != "!!map" {
			return inputTypeError(node, path, "a mapping")
		}
		return validateInputMapping(node, typ, path)
	case reflect.Slice:
		if node.Kind != yaml.SequenceNode || node.Tag != "!!seq" {
			return inputTypeError(node, path, "a sequence")
		}
		for i, child := range node.Content {
			if err := validateInputNode(child, typ.Elem(), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case reflect.String:
		if inputScalarTag(node) != "!!str" {
			return inputTypeError(node, path, "a string")
		}
	case reflect.Bool:
		if inputScalarTag(node) != "!!bool" || !yamlBoolLiteral(node.Value) {
			return inputTypeError(node, path, "a boolean")
		}
	case reflect.Int, reflect.Int32:
		if inputScalarTag(node) != "!!int" {
			return inputTypeError(node, path, "an integer")
		}
		return decodeInputScalar(node, reflect.New(typ).Interface(), path)
	case reflect.Float64:
		if tag := inputScalarTag(node); tag != "!!float" && tag != "!!int" {
			return inputTypeError(node, path, "a number")
		}
		return decodeInputScalar(node, new(float64), path)
	default:
		return fmt.Errorf("%s: unsupported config field type %s", path, typ)
	}
	return nil
}

func decodeInputScalar(node *yaml.Node, target any, path string) error {
	if err := node.Decode(target); err != nil {
		return fmt.Errorf("%s at line %d: %w", path, node.Line, err)
	}
	return nil
}

func validateInputMapping(node *yaml.Node, typ reflect.Type, path string) error {
	var rails map[int]int
	if typ.Kind() == reflect.Map && typ.Key().Kind() == reflect.Int {
		rails = make(map[int]int)
	}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if key.Tag == "!!merge" && key.Value == "<<" {
			if err := validateInputMerge(value, typ, path); err != nil {
				return err
			}
			continue
		}

		key = aliasTarget(key)
		if rails != nil {
			if inputScalarTag(key) != "!!int" {
				return inputTypeError(key, path, "an integer rail key")
			}
			var rail int
			if err := key.Decode(&rail); err != nil {
				return fmt.Errorf("%s: invalid swPlaneByRail rail key at line %d: %w", path, key.Line, err)
			}
			if line, exists := rails[rail]; exists {
				return fmt.Errorf("%s: duplicate swPlaneByRail rail key %d at line %d (previously at line %d)", path, rail, key.Line, line)
			}
			rails[rail] = key.Line
			if err := validateInputNode(value, typ.Elem(), fmt.Sprintf("%s[%d]", path, rail)); err != nil {
				return err
			}
			continue
		}

		// yaml.v2 retains the spelling of plain scalar keys in string maps.
		// This also permits arbitrary top-level names for extension sections.
		openKeys := typ.Kind() == reflect.Map || typ == reflect.TypeFor[LaunchKitConfig]()
		if inputScalarTag(key) != "!!str" && (!openKeys || !plainMapScalar(key)) {
			return inputTypeError(key, path, "a string key")
		}
		childPath := key.Value
		if path != "" {
			childPath = path + "." + childPath
		}
		if typ.Kind() == reflect.Map {
			// OVS parameters and Kubernetes label values commonly use
			// plain scalars. yaml.v2 keeps their exact text.
			scalar := aliasTarget(value)
			if typ.Elem().Kind() == reflect.String && plainMapScalar(scalar) {
				continue
			}
			if err := validateInputNode(value, typ.Elem(), childPath); err != nil {
				return err
			}
			continue
		}
		if err := validateStructEntry(typ, key, value, childPath); err != nil {
			return err
		}
	}
	return nil
}

func validateInputMerge(node *yaml.Node, typ reflect.Type, path string) error {
	operands := []*yaml.Node{node}
	if node.Kind == yaml.SequenceNode {
		operands = node.Content
	}
	for _, operand := range operands {
		if aliasTarget(operand).Kind != yaml.MappingNode {
			return inputTypeError(operand, path, "a mapping in YAML merge")
		}
		if err := validateInputNode(operand, typ, path); err != nil {
			return err
		}
	}
	return nil
}

func validateStructEntry(typ reflect.Type, key, value *yaml.Node, path string) error {
	fieldType := inputFieldType(typ, key.Value)
	if fieldType == nil {
		if typ == reflect.TypeFor[LaunchKitConfig]() {
			return nil // Top-level extensions are preserved in SourceYAML.
		}
		return fmt.Errorf("unknown field %s at line %d", path, key.Line)
	}
	if fieldType.Kind() == reflect.String && plainNumber(aliasTarget(value)) && legacyNumericString(typ, key.Value, aliasTarget(value).Value) {
		return nil
	}
	return validateInputField(value, fieldType, path)
}

func inputFieldType(typ reflect.Type, name string) reflect.Type {
	if field, ok := yamlField(reflect.Zero(typ), name); ok {
		return field.Type()
	}

	// Deprecated fields in earlier Host configs still have to be readable.
	// yaml.v2 ignores them when binding to the current model.
	switch typ {
	case reflect.TypeFor[SpectrumXConfig]():
		if name == "rdmaPrefix" || name == "netdevPrefix" || name == "nicType" {
			return reflect.TypeFor[string]()
		}
	case reflect.TypeFor[Profile]():
		if name == "ai" {
			return reflect.TypeFor[bool]()
		}
	case reflect.TypeFor[SriovConfig]():
		if name == "mtu" {
			return reflect.TypeFor[int]()
		}
	case reflect.TypeFor[ClusterConfig]():
		if name == "productType" {
			return reflect.TypeFor[string]()
		}
		if name == "labelSelector" {
			return reflect.TypeFor[map[string]string]()
		}
	}
	return nil
}

func aliasTarget(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

// YAML v3 tags plain yes/no/on/off as strings. The yaml.v2 binder resolves
// these YAML 1.1 spellings as booleans. Quotes and explicit tags take precedence.
func inputScalarTag(node *yaml.Node) string {
	if node.Kind != yaml.ScalarNode {
		return ""
	}
	if node.Style == 0 && node.Tag == "!!str" && yamlBoolLiteral(node.Value) {
		return "!!bool"
	}
	return node.Tag
}

func yamlBoolLiteral(value string) bool {
	switch value {
	case "y", "Y", "yes", "Yes", "YES", "true", "True", "TRUE", "on", "On", "ON",
		"n", "N", "no", "No", "NO", "false", "False", "FALSE", "off", "Off", "OFF":
		return true
	}
	return false
}

func plainMapScalar(node *yaml.Node) bool {
	return node.Kind == yaml.ScalarNode && node.Style == 0 && !isNullNode(node)
}

func plainNumber(node *yaml.Node) bool {
	return node.Kind == yaml.ScalarNode && node.Style == 0 && (node.Tag == "!!int" || node.Tag == "!!float")
}

// Released configurations use plain numeric device IDs and version strings.
// yaml.v2 preserves the original spelling (including leading zeros and 0x).
func legacyNumericString(parent reflect.Type, key, value string) bool {
	switch parent {
	case reflect.TypeFor[PFConfig]():
		if key != "deviceID" {
			return false
		}
		_, err := strconv.ParseUint(strings.TrimPrefix(strings.TrimPrefix(value, "0x"), "0X"), 16, 16)
		return err == nil
	case reflect.TypeFor[SpectrumXConfig]():
		return key == "nicType"
	case reflect.TypeFor[LaunchKitConfig]():
		return key == "nvaieRelease"
	case reflect.TypeFor[NetworkOperatorConfig]():
		return key == "version" || key == "componentVersion" || key == "selectedRelease"
	case reflect.TypeFor[DOCADriverConfig]():
		return key == "version"
	}
	return false
}

func inputTypeError(node *yaml.Node, path, expected string) error {
	if path == "" {
		path = "document root"
	}
	tag := node.ShortTag()
	if node.Kind == yaml.ScalarNode {
		tag = inputScalarTag(node)
	}
	return fmt.Errorf("%s at line %d: expected %s, got %s", path, node.Line, expected, tag)
}
