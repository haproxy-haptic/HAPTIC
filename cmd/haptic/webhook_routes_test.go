package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	"sigs.k8s.io/yaml"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/conversion"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/webhook"
	"github.com/haproxy-haptic/HAPTIC/pkg/core/config"
)

// The chart's ValidatingWebhookConfiguration and the controller's validator
// table must cover the same resources. A routed resource without a validator
// is denied on every create and update (failurePolicy: Fail); a validator the
// webhook never routes to validates nothing.
func TestBundledChartWebhookRoutesMatchControllerValidators(t *testing.T) {
	profiles := map[string]string{
		"default": "",
		"all libraries": allLibrariesValues + `    customCrdExample:
      enabled: true
`,
	}
	for name, values := range profiles {
		t.Run(name, func(t *testing.T) {
			valuesFile := filepath.Join(t.TempDir(), "values.yaml")
			require.NoError(t, os.WriteFile(valuesFile, []byte(values), 0o600))
			manifests, err := renderChartManifests(repoPath(t, "charts", "haptic"), []string{valuesFile}, "", offlineCaps())
			require.NoError(t, err)

			routed := webhookRoutes(t, manifests["haptic/templates/validatingwebhookconfiguration.yaml"])
			require.NotEmpty(t, routed, "the chart's ValidatingWebhookConfiguration routes no resources")
			require.Equal(t, slices.Sorted(maps.Keys(controllerValidatorRoutes(t, manifests))), slices.Sorted(maps.Keys(routed)),
				"expected: resources the controller validates; actual: resources the webhook routes")
		})
	}
}

// webhookRoutes returns the "group/resource" pairs the rendered webhook routes.
func webhookRoutes(t *testing.T, manifest string) map[string]struct{} {
	t.Helper()
	var vwc admissionregistrationv1.ValidatingWebhookConfiguration
	require.NoError(t, yaml.Unmarshal([]byte(manifest), &vwc))
	routes := map[string]struct{}{}
	for i := range vwc.Webhooks {
		for _, rule := range vwc.Webhooks[i].Rules {
			for _, group := range rule.APIGroups {
				for _, resource := range rule.Resources {
					routes[group+"/"+resource] = struct{}{}
				}
			}
		}
	}
	return routes
}

// controllerValidatorRoutes returns the "group/resource" pairs the controller
// registers validators for, given the rendered config. The controller resolves
// one of a watch's candidate versions at runtime, so each candidate counts.
func controllerValidatorRoutes(t *testing.T, manifests map[string]string) map[string]struct{} {
	t.Helper()
	docs, err := collectConfigDocuments(manifests)
	require.NoError(t, err)
	configFile := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(configFile, []byte(docs), 0o600))
	spec, err := loadConfigFromFiles([]string{configFile})
	require.NoError(t, err)
	cfg, err := conversion.ConvertSpec(spec)
	require.NoError(t, err)

	resolved := map[string]config.WatchedResource{}
	for name := range cfg.WatchedResources {
		resource := cfg.WatchedResources[name]
		candidates := resource.APIVersions
		if len(candidates) == 0 {
			candidates = []string{resource.APIVersion}
		}
		for i, version := range candidates {
			variant := resource
			variant.APIVersion, variant.APIVersions = version, nil
			resolved[fmt.Sprintf("%s#%d", name, i)] = variant
		}
	}
	cfg.WatchedResources = resolved

	routes := map[string]struct{}{}
	for _, rule := range webhook.ExtractWebhookRules(cfg) {
		routes[rule.APIGroup+"/"+rule.Resource] = struct{}{}
	}
	return routes
}
