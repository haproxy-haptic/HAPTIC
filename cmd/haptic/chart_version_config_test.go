package main

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/loader"
	chartv2 "helm.sh/helm/v4/pkg/chart/v2"
	"sigs.k8s.io/yaml"
)

// An upgrade that changes only the release version must not give the controller
// a new config generation: each one runs the complete validationTests suite again.
func TestChartVersionLeavesConfigSpecsUnchanged(t *testing.T) {
	overrides := map[string]any{"controller": map[string]any{"config": map[string]any{
		"templatingSettings": map[string]any{"extraContext": map[string]any{
			"tracing": map[string]any{"enabled": true, "otlp": map[string]any{"endpoint": "http://tempo:4318/v1/traces"}},
		}},
	}}}

	before := renderConfigSpecs(t, "1.0.0-a", overrides)
	after := renderConfigSpecs(t, "1.0.0-b", overrides)

	require.NotEmpty(t, before)
	require.Equal(t, slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
	for name, spec := range before {
		beforeLines, afterLines := strings.Split(spec, "\n"), strings.Split(after[name], "\n")
		require.Len(t, afterLines, len(beforeLines), name)
		for i := range beforeLines {
			require.Equal(t, beforeLines[i], afterLines[i], "%s spec line %d", name, i+1)
		}
	}
}

func renderConfigSpecs(t *testing.T, version string, overrides map[string]any) map[string]string {
	t.Helper()
	loaded, err := loader.Load(repoPath(t, "charts", "haptic"))
	require.NoError(t, err)
	chart, ok := loaded.(*chartv2.Chart)
	require.True(t, ok)
	chart.Metadata.Version = version
	chart.Metadata.AppVersion = version

	manifests, err := renderChart(chart, overrides, common.ReleaseOptions{
		Name: preflightRelease, Namespace: preflightNamespace, Revision: 1, IsInstall: true,
	}, offlineCaps())
	require.NoError(t, err)
	documents, err := collectConfigDocuments(manifests)
	require.NoError(t, err)

	specs := map[string]string{}
	for _, document := range strings.Split(documents, "\n---\n") {
		var object struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec map[string]any `json:"spec"`
		}
		require.NoError(t, yaml.Unmarshal([]byte(document), &object))
		spec, err := yaml.Marshal(object.Spec)
		require.NoError(t, err)
		specs[object.Kind+"/"+object.Metadata.Name] = string(spec)
	}
	return specs
}
