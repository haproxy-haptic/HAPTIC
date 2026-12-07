// Copyright 2025 Philipp Hossner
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

// Package helpers provides shared utility functions for the controller layer.
package helpers

import (
	"encoding/base64"
	"fmt"
	"strconv"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/names"
	"github.com/haproxy-haptic/HAPTIC/pkg/core/config"
	"github.com/haproxy-haptic/HAPTIC/pkg/templating"
)

// EngineOptions configures template engine creation.
type EngineOptions struct {
	// EnableProfiling enables include timing profiling for the engine.
	// When true, RenderWithProfiling() returns actual timing statistics.
	EnableProfiling bool
}

// TemplateExtraction contains templates and entry points extracted from configuration.
//
// For Scriggo engines with inherit_context support, only entry points are compiled explicitly.
// Snippet templates are discovered and compiled automatically by Scriggo when referenced
// via render/render_glob statements.
type TemplateExtraction struct {
	// AllTemplates contains all template content (entry points + snippets).
	// This is provided to the template engine's filesystem so all templates are accessible.
	AllTemplates map[string]string

	// EntryPoints lists template names that should be compiled explicitly.
	// Only these are compiled; snippets are compiled on-demand.
	EntryPoints []string

	// IncrementalEntryPoints lists private component entry points.
	IncrementalEntryPoints []string

	// IncrementalBindingEntryPoints lists private dynamic binding planners.
	IncrementalBindingEntryPoints []string
}

// NewEngineFromConfigWithOptions creates a template engine from configuration.
//
// This is a convenience function that handles the common pattern of:
//  1. Extracting templates from configuration
//  2. Parsing the engine type from configuration
//  3. Creating the template engine
//
// All standard filters (sort_by, glob_match, b64decode, strip, trim, debug) and the
// fail() function are registered internally by each engine. Callers only need to
// pass custom filters/functions if they have additional ones beyond the standard set
// (globalFunctions can be nil).
//
// If postProcessorConfigs is nil, post-processors are automatically extracted from
// the configuration. Pass an explicit empty map to disable post-processing.
//
// For Scriggo engines: Only entry points are compiled explicitly. Template snippets
// are discovered and compiled automatically when referenced via render/render_glob
// with inherit_context.
//
// The additionalDeclarations parameter allows callers to inject domain-specific type
// declarations for Scriggo templates without the templating package needing to know
// about those types. This maintains clean architecture boundaries.
func NewEngineFromConfigWithOptions(
	cfg *config.Config,
	globalFunctions map[string]templating.GlobalFunc,
	postProcessorConfigs map[string][]templating.PostProcessorConfig,
	additionalDeclarations map[string]any,
	options EngineOptions,
) (templating.Engine, error) {
	engine, err := newScriggoEngineFromConfig(cfg, globalFunctions, postProcessorConfigs, additionalDeclarations, options)
	if err != nil {
		return nil, err
	}
	return engine, nil
}

// NewScriggoEngineFromConfig builds the engine the controller renders and
// validates with: the configuration's own post-processors, no extra global
// functions and no profiling. pkg/controller/enginecache shares one such
// engine among the components that need it for the same configuration.
func NewScriggoEngineFromConfig(cfg *config.Config, additionalDeclarations map[string]any) (*templating.ScriggoEngine, error) {
	return newScriggoEngineFromConfig(cfg, nil, nil, additionalDeclarations, EngineOptions{})
}

func newScriggoEngineFromConfig(
	cfg *config.Config,
	globalFunctions map[string]templating.GlobalFunc,
	postProcessorConfigs map[string][]templating.PostProcessorConfig,
	additionalDeclarations map[string]any,
	options EngineOptions,
) (*templating.ScriggoEngine, error) {
	// Extract templates and entry points from config
	extraction := ExtractTemplatesFromConfig(cfg)

	// Extract post-processor configs if not explicitly provided
	if postProcessorConfigs == nil {
		postProcessorConfigs = ExtractPostProcessorConfigs(cfg)
	}

	// Validate engine type. Empty defaults to scriggo, the only supported engine
	// (the CRD also enforces this via +kubebuilder:validation:Enum=scriggo).
	if engineName := cfg.TemplatingSettings.Engine; engineName != "" && engineName != templating.EngineNameScriggo {
		return nil, fmt.Errorf("invalid template engine type: %q (valid: %s)", engineName, templating.EngineNameScriggo)
	}

	// Create engine with all components.
	// Note: All standard filters and the fail() function are registered internally.
	// No custom Filters are passed since none are needed beyond the engine's
	// built-in set. templating.New handles nil Functions/PostProcessors/Declarations
	// gracefully.
	return templating.New(extraction.AllTemplates, &templating.Options{
		EntryPoints:                   extraction.EntryPoints,
		IncrementalEntryPoints:        extraction.IncrementalEntryPoints,
		IncrementalBindingEntryPoints: extraction.IncrementalBindingEntryPoints,
		Functions:                     globalFunctions,
		PostProcessors:                postProcessorConfigs,
		Declarations:                  additionalDeclarations,
		Profiling:                     options.EnableProfiling,
	})
}

// ExtractTemplatesFromConfig extracts all templates from the configuration structure.
//
// Returns:
//   - AllTemplates: All template content (entry points + snippets)
//   - EntryPoints: Templates that should be compiled explicitly (main config + auxiliary files)
//
// Entry points are:
//   - Main HAProxy configuration (haproxy.cfg)
//   - Map file templates
//   - General file templates
//   - SSL certificate templates
//
// Template snippets are NOT entry points - they are discovered and compiled automatically
// by Scriggo when referenced via render/render_glob statements with inherit_context.
func ExtractTemplatesFromConfig(cfg *config.Config) TemplateExtraction {
	extraction := TemplateExtraction{
		AllTemplates:                  make(map[string]string),
		EntryPoints:                   []string{},
		IncrementalEntryPoints:        []string{},
		IncrementalBindingEntryPoints: []string{},
	}

	// Main HAProxy config (entry point)
	extraction.AllTemplates[names.MainTemplateName] = cfg.HAProxyConfig.Template
	extraction.EntryPoints = append(extraction.EntryPoints, names.MainTemplateName)

	// Template snippets (NOT entry points - discovered via render calls)
	for name, snippet := range cfg.TemplateSnippets {
		if snippet.Incremental == nil {
			extraction.AllTemplates[name] = snippet.Template
			continue
		}
		componentName := IncrementalEntryPointName(name)
		extraction.AllTemplates[componentName] = snippet.Template
		extraction.AllTemplates[name] = "{{ incremental_render(" + strconv.Quote(name) + ") }}"
		extraction.EntryPoints = append(extraction.EntryPoints, componentName)
		extraction.IncrementalEntryPoints = append(extraction.IncrementalEntryPoints, componentName)
		if snippet.Incremental.BindingsTemplate != "" {
			bindingsName := IncrementalBindingsEntryPointName(name)
			extraction.AllTemplates[bindingsName] = snippet.Incremental.BindingsTemplate
			extraction.EntryPoints = append(extraction.EntryPoints, bindingsName)
			extraction.IncrementalBindingEntryPoints = append(extraction.IncrementalBindingEntryPoints, bindingsName)
		}
	}

	// Map files (entry points)
	for name, mapDef := range cfg.Maps {
		extraction.AllTemplates[name] = mapDef.Template
		extraction.EntryPoints = append(extraction.EntryPoints, name)
	}

	// General files (entry points)
	for name, fileDef := range cfg.Files {
		extraction.AllTemplates[name] = fileDef.Template
		extraction.EntryPoints = append(extraction.EntryPoints, name)
	}

	// SSL certificates (entry points)
	for name, certDef := range cfg.SSLCertificates {
		extraction.AllTemplates[name] = certDef.Template
		extraction.EntryPoints = append(extraction.EntryPoints, name)
	}

	// K8s resource templates (entry points)
	for name, resDef := range cfg.K8sResources {
		extraction.AllTemplates[name] = resDef.Template
		extraction.EntryPoints = append(extraction.EntryPoints, name)
	}

	return extraction
}

// IncrementalEntryPointName returns the private entry point for a component snippet.
func IncrementalEntryPointName(name string) string {
	return config.IncrementalTemplatePrefix + base64.RawURLEncoding.EncodeToString([]byte(name))
}

// IncrementalBindingsEntryPointName returns the private entry point for a binding planner.
func IncrementalBindingsEntryPointName(name string) string {
	return config.IncrementalBindingsTemplatePrefix + base64.RawURLEncoding.EncodeToString([]byte(name))
}

// ExtractPostProcessorConfigs extracts post-processor configurations from all templates.
//
// This includes post-processors for:
//   - Main HAProxy configuration (haproxy.cfg)
//   - Map file templates
//   - General file templates
//   - SSL certificate templates
//
// Returns a map of template names to their post-processor configurations.
func ExtractPostProcessorConfigs(cfg *config.Config) map[string][]templating.PostProcessorConfig {
	configs := make(map[string][]templating.PostProcessorConfig)

	// Main HAProxy config
	if len(cfg.HAProxyConfig.PostProcessing) > 0 {
		configs[names.MainTemplateName] = convertPostProcessorConfigs(cfg.HAProxyConfig.PostProcessing)
	}

	// Map files
	for name, mapDef := range cfg.Maps {
		if len(mapDef.PostProcessing) > 0 {
			configs[name] = convertPostProcessorConfigs(mapDef.PostProcessing)
		}
	}

	// General files
	for name, fileDef := range cfg.Files {
		if len(fileDef.PostProcessing) > 0 {
			configs[name] = convertPostProcessorConfigs(fileDef.PostProcessing)
		}
	}

	for name, certDef := range cfg.SSLCertificates {
		if len(certDef.PostProcessing) > 0 {
			configs[name] = convertPostProcessorConfigs(certDef.PostProcessing)
		}
	}

	// K8s resource templates
	for name, resDef := range cfg.K8sResources {
		if len(resDef.PostProcessing) > 0 {
			configs[name] = convertPostProcessorConfigs(resDef.PostProcessing)
		}
	}

	return configs
}

// convertPostProcessorConfigs converts config.PostProcessorConfig to templating.PostProcessorConfig.
func convertPostProcessorConfigs(postProcessors []config.PostProcessorConfig) []templating.PostProcessorConfig {
	ppConfigs := make([]templating.PostProcessorConfig, len(postProcessors))
	for i, pp := range postProcessors {
		ppConfigs[i] = templating.PostProcessorConfig{
			Type:   templating.PostProcessorType(pp.Type),
			Params: pp.Params,
		}
	}
	return ppConfigs
}
