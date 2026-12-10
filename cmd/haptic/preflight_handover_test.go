package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/haproxy-haptic/HAPTIC/pkg/buildinfo"
	"github.com/haproxy-haptic/HAPTIC/pkg/k8s/rollout"
)

func bundledController(t *testing.T, values string) *appsv1.Deployment {
	t.Helper()
	file := filepath.Join(t.TempDir(), "values.yaml")
	require.NoError(t, os.WriteFile(file, []byte(values), 0o600))
	manifests, err := renderChartManifests(repoPath(t, "charts", "haptic"), []string{file}, "", offlineCaps())
	require.NoError(t, err)
	deployment, err := renderedController(manifests)
	require.NoError(t, err)
	return deployment
}

// The validators sidecar reads a ConfigMap rendered for its own release and checks
// output of the live templates; a target sidecar can reject both (#848).
func TestPreparationKeepsTheValidatorsSidecarOfTheLiveRelease(t *testing.T) {
	current := bundledController(t, "{}\n")
	target := bundledController(t, "controller:\n  image:\n    tag: candidate\nspoaHub:\n  image:\n    tag: candidate\n")
	require.NotNil(t, rollout.Container(current.Spec.Template.Spec.InitContainers, "validators"))
	require.NotEqual(t, current.Spec.Template.Spec.InitContainers, target.Spec.Template.Spec.InitContainers)
	current.Namespace, current.UID, current.ResourceVersion, current.Generation = "test", "deployment", "1", 1
	identity := buildinfo.Identity{Version: "0.14.0", SourceHash: "source", HAProxyVersion: "3.4"}
	plan, _, err := preparationPlan(current, target, identity)
	require.NoError(t, err)
	client := fake.NewSimpleClientset(current)
	plan.Client = client

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, plan.Run(ctx), context.DeadlineExceeded, "no Pod runs in the fake cluster")

	prepared, err := client.AppsV1().Deployments("test").Get(t.Context(), current.Name, metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, rollout.Container(target.Spec.Template.Spec.Containers, controllerContainer).Image,
		rollout.Container(prepared.Spec.Template.Spec.Containers, controllerContainer).Image)
	assert.Equal(t, current.Spec.Template.Spec.InitContainers, prepared.Spec.Template.Spec.InitContainers)
	assert.Equal(t, current.Spec.Template.Spec.Volumes, prepared.Spec.Template.Spec.Volumes)
}
