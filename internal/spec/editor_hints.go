// Copyright The Dagu Authors
// SPDX-License-Identifier: GPL-3.0-or-later

package spec

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/dagucloud/dagu/v3/internal/ir"
)

// LegacyDefinitionEditorHint is editor-only metadata for a deprecated step_types entry.
// It is derived from the same validated spec pipeline as runtime expansion.
type LegacyDefinitionEditorHint struct {
	Name         string
	TargetType   string
	Description  string
	InputSchema  map[string]any
	OutputSchema map[string]any
}

// CustomActionEditorHint is editor-only metadata for a custom action.
// It is derived from the same validated spec pipeline as runtime expansion.
type CustomActionEditorHint struct {
	Name         string
	Description  string
	InputSchema  map[string]any
	OutputSchema map[string]any
}

// HarnessEditorHint is editor-only metadata for the agents of a base config.
type HarnessEditorHint struct {
	// Provider, Connection, and Model are those of the block harness, which
	// names the default agent, or "".
	Provider   string
	Connection string
	Model      string
	// Agents are the registered agents, sorted by name.
	Agents []AgentEditorHint
}

// AgentEditorHint is editor-only metadata for a registered agent, an entry of
// harnesses with cli.
type AgentEditorHint struct {
	Name       string
	CLI        string
	Connection string
	Model      string
}

// InheritedLegacyDefinitionEditorHints returns editor hints for deprecated step_types
// declared in base config. The returned schemas are fully resolved JSON Schema
// objects safe to embed into editor-generated DAG schemas.
func InheritedLegacyDefinitionEditorHints(baseConfig []byte) ([]LegacyDefinitionEditorHint, error) {
	if len(baseConfig) == 0 {
		return nil, nil
	}

	baseDef, err := decodeBaseConfig(baseConfig)
	if err != nil {
		return nil, err
	}

	registry, err := buildCustomStepTypeRegistry(stepTypesOf(baseDef), nil)
	if err != nil {
		return nil, fmt.Errorf("build legacy step_types registry: %w", err)
	}
	if registry == nil || len(registry.entries) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(registry.entries))
	for name := range registry.entries {
		names = append(names, name)
	}
	sort.Strings(names)

	hints := make([]LegacyDefinitionEditorHint, 0, len(names))
	for _, name := range names {
		entry := registry.entries[name]
		hint, ok, err := editorHintForLegacyDefinition(entry)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		hints = append(hints, hint)
	}

	return hints, nil
}

// InheritedCustomActionEditorHints returns editor hints for custom actions
// declared in base config. The returned schemas are fully resolved JSON Schema
// objects safe to embed into editor-generated DAG schemas.
func InheritedCustomActionEditorHints(baseConfig []byte) ([]CustomActionEditorHint, error) {
	if len(baseConfig) == 0 {
		return nil, nil
	}

	baseDef, err := decodeBaseConfig(baseConfig)
	if err != nil {
		return nil, err
	}

	registry, err := buildCustomStepActionRegistry(stepTypesOf(baseDef), nil, actionsOf(baseDef), nil)
	if err != nil {
		return nil, fmt.Errorf("build custom action registry: %w", err)
	}
	if registry == nil || len(registry.entries) == 0 {
		return nil, nil
	}

	names := make([]string, 0, len(registry.entries))
	for name := range registry.entries {
		names = append(names, name)
	}
	sort.Strings(names)

	hints := make([]CustomActionEditorHint, 0, len(names))
	for _, name := range names {
		entry := registry.entries[name]
		hint, ok, err := editorHintForCustomAction(entry)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		hints = append(hints, hint)
	}

	return hints, nil
}

// InheritedHarnessEditorHint returns the editor hint of the agents declared in
// base config, or nil when it declares neither a default nor a registered one.
func InheritedHarnessEditorHint(baseConfig []byte) (*HarnessEditorHint, error) {
	if len(baseConfig) == 0 {
		return nil, nil
	}

	baseDef, defs, err := decodeBaseHarnesses(baseConfig)
	if err != nil {
		return nil, err
	}
	hint := &HarnessEditorHint{Provider: harnessProviderName(baseDef.Harness)}
	hint.Connection, _ = baseDef.Harness[ir.HarnessConnectionKey].(string)
	hint.Model, _ = baseDef.Harness["model"].(string)
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		if def := defs[name]; def != nil && def.Agent != nil {
			hint.Agents = append(hint.Agents, AgentEditorHint{
				Name: name, CLI: def.Agent.CLI, Connection: def.Agent.Connection, Model: def.Agent.Model,
			})
		}
	}
	if hint.Provider == "" && len(hint.Agents) == 0 {
		return nil, nil
	}
	return hint, nil
}

// BaseHarnesses returns the entries of harnesses in the YAML of a base config.
func BaseHarnesses(baseConfig []byte) (ir.HarnessDefinitions, error) {
	_, defs, err := decodeBaseHarnesses(baseConfig)
	return defs, err
}

func decodeBaseHarnesses(baseConfig []byte) (*dag, ir.HarnessDefinitions, error) {
	baseDef, err := decodeBaseConfig(baseConfig)
	if err != nil {
		return nil, nil, err
	}
	defs, err := parseHarnessDefinitions(baseDef.Harnesses)
	if err != nil {
		return nil, nil, fmt.Errorf("parse harnesses: %w", err)
	}
	return baseDef, defs, nil
}

// decodeBaseConfig decodes the YAML of a base config.
func decodeBaseConfig(baseConfig []byte) (*dag, error) {
	raw, err := unmarshalData(baseConfig)
	if err != nil {
		return nil, fmt.Errorf("unmarshal base config: %w", err)
	}
	baseDef, err := decode(raw)
	if err != nil {
		return nil, fmt.Errorf("decode base config: %w", err)
	}
	return baseDef, nil
}

func editorHintForLegacyDefinition(entry *customStepType) (LegacyDefinitionEditorHint, bool, error) {
	if entry == nil {
		return LegacyDefinitionEditorHint{}, false, nil
	}

	schemaMap := map[string]any{}
	if entry.InputSchema != nil && entry.InputSchema.Schema() != nil {
		schemaData, err := json.Marshal(entry.InputSchema.Schema())
		if err != nil {
			return LegacyDefinitionEditorHint{}, false, fmt.Errorf("marshal input schema for %q: %w", entry.Name, err)
		}
		if err := json.Unmarshal(schemaData, &schemaMap); err != nil {
			return LegacyDefinitionEditorHint{}, false, fmt.Errorf("unmarshal input schema for %q: %w", entry.Name, err)
		}
	}

	return LegacyDefinitionEditorHint{
		Name:         entry.Name,
		TargetType:   entry.Type,
		Description:  entry.Description,
		InputSchema:  schemaMap,
		OutputSchema: cloneMap(entry.OutputSchema),
	}, true, nil
}

func editorHintForCustomAction(entry *customStepType) (CustomActionEditorHint, bool, error) {
	if entry == nil || entry.Kind != customStepKindAction {
		return CustomActionEditorHint{}, false, nil
	}

	schemaMap := map[string]any{}
	if entry.InputSchema != nil && entry.InputSchema.Schema() != nil {
		schemaData, err := json.Marshal(entry.InputSchema.Schema())
		if err != nil {
			return CustomActionEditorHint{}, false, fmt.Errorf("marshal input schema for %q: %w", entry.Name, err)
		}
		if err := json.Unmarshal(schemaData, &schemaMap); err != nil {
			return CustomActionEditorHint{}, false, fmt.Errorf("unmarshal input schema for %q: %w", entry.Name, err)
		}
	}

	return CustomActionEditorHint{
		Name:         entry.Name,
		Description:  entry.Description,
		InputSchema:  schemaMap,
		OutputSchema: cloneMap(entry.OutputSchema),
	}, true, nil
}
