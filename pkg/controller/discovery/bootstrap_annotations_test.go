// Copyright 2026 Philipp Hossner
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

package discovery

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/events"
	coreconfig "github.com/haproxy-haptic/HAPTIC/pkg/core/config"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/agenttest"
	"github.com/haproxy-haptic/HAPTIC/pkg/k8s/types"
)

const contractAnnotation = "example.org/contract"

func annotatePod(t *testing.T, podStore types.Store, annotations map[string]string) {
	t.Helper()
	pods, err := podStore.List()
	require.NoError(t, err)
	require.Len(t, pods, 1)
	pod := pods[0].(*unstructured.Unstructured).DeepCopy()
	pod.SetAnnotations(annotations)
	require.NoError(t, podStore.Update(pod, []string{pod.GetNamespace(), pod.GetName()}))
}

func requireBootstrapAnnotations(component *Component, annotations map[string]string) {
	component.mu.Lock()
	defer component.mu.Unlock()
	component.bootstrapAnnotations = annotations
	component.discovery.bootstrapAnnotations = annotations
}

func admittedCount(component *Component) int {
	component.mu.RLock()
	defer component.mu.RUnlock()
	return len(component.lastEndpoints)
}

// Issue #852: during an upgrade a controller still serving the previous
// release's render must not give a fresh pod of the new release its first
// configuration, whose sidecars may not load that render.
func TestAdmission_BootstrapPodWithoutRequiredAnnotationsIsRejected(t *testing.T) {
	agent := agenttest.New(t)
	component, rejections, podStore, port := admissionFixture(t, agent)
	addPodToStoreWithPort(t, podStore, "haproxy-0", "default", "127.0.0.1", int64(port))
	annotatePod(t, podStore, map[string]string{contractAnnotation: "new"})
	requireBootstrapAnnotations(component, map[string]string{contractAnnotation: "old"})

	component.triggerDiscovery("test")

	assert.Equal(t, 0, admittedCount(component))
	assert.Equal(t, RejectionBootstrapAnnotations, waitForRejection(t, rejections).Reason)
	assert.Empty(t, agent.Applies())
}

func TestAdmission_BootstrapPodWithRequiredAnnotationsIsAdmitted(t *testing.T) {
	agent := agenttest.New(t)
	component, _, podStore, port := admissionFixture(t, agent)
	addPodToStoreWithPort(t, podStore, "haproxy-0", "default", "127.0.0.1", int64(port))
	annotatePod(t, podStore, map[string]string{contractAnnotation: "new", "other": "x"})
	requireBootstrapAnnotations(component, map[string]string{contractAnnotation: "new"})

	component.triggerDiscovery("test")

	assert.Equal(t, 1, admittedCount(component))
}

// A pod that already runs a configuration keeps receiving updates: refusing it
// would freeze the previous release's pods for the length of their rollout.
func TestAdmission_ConfiguredPodIsAdmittedWithoutRequiredAnnotations(t *testing.T) {
	agent := agenttest.New(t)
	agent.SetAppliedEpoch(1)
	component, _, podStore, port := admissionFixture(t, agent)
	addPodToStoreWithPort(t, podStore, "haproxy-0", "default", "127.0.0.1", int64(port))
	requireBootstrapAnnotations(component, map[string]string{contractAnnotation: "new"})

	component.triggerDiscovery("test")

	assert.Equal(t, 1, admittedCount(component))
}

// The iteration validates its successor's config and publishes it on its own
// bus while it still deploys its own render, so that config must not widen
// which pods it bootstraps.
func TestAdmission_SuccessorConfigDoesNotChangeBootstrapAnnotations(t *testing.T) {
	agent := agenttest.New(t)
	component, rejections, podStore, port := admissionFixture(t, agent)
	requireBootstrapAnnotations(component, map[string]string{contractAnnotation: "old"})
	addPodToStoreWithPort(t, podStore, "haproxy-0", "default", "127.0.0.1", int64(port))
	annotatePod(t, podStore, map[string]string{contractAnnotation: "new"})

	component.handleConfigValidated(events.NewConfigValidatedEvent(&coreconfig.Config{
		Dataplane:   coreconfig.DataplaneConfig{Port: port},
		PodSelector: coreconfig.PodSelector{BootstrapAnnotations: map[string]string{contractAnnotation: "new"}},
	}, nil, "2", "1"))

	assert.Equal(t, RejectionBootstrapAnnotations, waitForRejection(t, rejections).Reason)
	assert.Equal(t, 0, admittedCount(component))
}

// A rejected pod is probed again, so it is admitted once another controller
// has configured it.
func TestAdmission_RejectedBootstrapPodIsAdmittedOnceConfigured(t *testing.T) {
	agent := agenttest.New(t)
	component, rejections, podStore, port := admissionFixture(t, agent)
	addPodToStoreWithPort(t, podStore, "haproxy-0", "default", "127.0.0.1", int64(port))
	requireBootstrapAnnotations(component, map[string]string{contractAnnotation: "old"})

	component.triggerDiscovery("bootstrap")
	assert.Equal(t, RejectionBootstrapAnnotations, waitForRejection(t, rejections).Reason)
	require.Equal(t, 0, admittedCount(component))

	agent.SetAppliedEpoch(1)
	component.triggerDiscovery("configured")

	assert.Equal(t, 1, admittedCount(component))
}
