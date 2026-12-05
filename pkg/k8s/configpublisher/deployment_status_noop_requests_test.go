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

package configpublisher

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"

	"github.com/haproxy-haptic/HAPTIC/pkg/generated/clientset/versioned/fake"
	informers "github.com/haproxy-haptic/HAPTIC/pkg/generated/informers/externalversions"
)

// newInformerBackedPublisher wires the publisher with listers fed by informers
// over the fake clientset, as createConfigPublisher does in production.
func newInformerBackedPublisher(t *testing.T) (ctx context.Context, kube *k8sfake.Clientset, crd *fake.Clientset, publisher *Publisher) {
	t.Helper()
	ctx, kube, crd, publisher = newTestPublisher(t)
	informerCtx, cancel := context.WithCancel(ctx)
	factory := informers.NewSharedInformerFactoryWithOptions(crd, 0, informers.WithNamespace("default"))
	t.Cleanup(func() {
		cancel()
		factory.Shutdown()
	})
	resources := factory.HaproxyTemplateIC().V1alpha1()
	publisher.listers = &Listers{
		MapFiles:     resources.HAProxyMapFiles().Lister(),
		GeneralFiles: resources.HAProxyGeneralFiles().Lister(),
		CRTListFiles: resources.HAProxyCRTListFiles().Lister(),
		HAProxyCfgs:  resources.HAProxyCfgs().Lister(),
	}
	factory.Start(informerCtx.Done())
	for informer, synced := range factory.WaitForCacheSync(informerCtx.Done()) {
		require.True(t, synced, "informer %v did not sync", informer)
	}
	return ctx, kube, crd, publisher
}

// waitCachedRuntimeConfig waits until the informer shows the HAProxyCfg as the
// API server stores it.
func waitCachedRuntimeConfig(t *testing.T, ctx context.Context, crd *fake.Clientset, publisher *Publisher) {
	t.Helper()
	require.Eventually(t, func() bool {
		stored, err := crd.HaproxyTemplateICV1alpha1().HAProxyCfgs("default").Get(ctx, "test-config-haproxycfg", metav1.GetOptions{})
		if err != nil {
			return false
		}
		cached, err := publisher.listers.HAProxyCfgs.HAProxyCfgs("default").Get("test-config-haproxycfg")
		if err != nil {
			return false
		}
		for _, pod := range noopTestPods {
			if podStatusFootprint(cached, pod.name) != podStatusFootprint(stored, pod.name) {
				return false
			}
		}
		return true
	}, 5*time.Second, 5*time.Millisecond)
}

var noopTestPods = []struct{ name, uid, runtimeID string }{
	{"haproxy-0", "uid-0", "rt-0"},
	{"haproxy-1", "uid-1", "rt-1"},
	{"haproxy-2", "uid-2", "rt-2"},
}

func noopUpdate(podName, podUID, podRuntimeID string, drift bool) *DeploymentStatusUpdate {
	update := statusUpdate(podName, podUID, podRuntimeID, "abc123")
	update.AppliedPlanID = "plan-1"
	update.RunningPlanID = "plan-1"
	update.Mode = "noop"
	update.IsDriftCheck = drift
	return update
}

// apiRequests returns every request both clients received since the last
// clearRequests, as "verb resource[/subresource]" counts.
func apiRequests(kube *k8sfake.Clientset, crd *fake.Clientset) map[string]int {
	requests := map[string]int{}
	for _, action := range append(crd.Actions(), kube.Actions()...) {
		if action.GetVerb() == "watch" {
			continue
		}
		key := action.GetVerb() + " " + action.GetResource().Resource
		if sub := action.GetSubresource(); sub != "" {
			key += "/" + sub
		}
		requests[key]++
	}
	return requests
}

func clearRequests(kube *k8sfake.Clientset, crd *fake.Clientset) {
	crd.ClearActions()
	kube.ClearActions()
}

// TestUpdateDeploymentStatus_NoopAppliesSendNoRequests counts the API requests
// of repeated no-op deploy applies for a three-pod fleet once every pod's
// status is in place. An ordinary no-op apply reads the informer caches and
// sends nothing. A drift check keeps its live reads (one HAProxyCfg GET and one
// LIST per referenced auxiliary kind, issue #376) and writes nothing.
func TestUpdateDeploymentStatus_NoopAppliesSendNoRequests(t *testing.T) {
	ctx, kube, crd, publisher := newInformerBackedPublisher(t)
	req := auxPublishRequest()
	_, err := publisher.PublishConfig(ctx, &req)
	require.NoError(t, err)
	for _, pod := range noopTestPods {
		require.NoError(t, publisher.UpdateDeploymentStatus(ctx, noopUpdate(pod.name, pod.uid, pod.runtimeID, false)))
	}
	waitCachedRuntimeConfig(t, ctx, crd, publisher)

	const rounds = 5
	for range rounds {
		clearRequests(kube, crd)
		for _, pod := range noopTestPods {
			require.NoError(t, publisher.UpdateDeploymentStatus(ctx, noopUpdate(pod.name, pod.uid, pod.runtimeID, false)))
		}
		assert.Empty(t, apiRequests(kube, crd), "a no-op apply whose status is in place sends no request (before: one HAProxyCfg status apply per pod)")

		clearRequests(kube, crd)
		for _, pod := range noopTestPods {
			require.NoError(t, publisher.UpdateDeploymentStatus(ctx, noopUpdate(pod.name, pod.uid, pod.runtimeID, true)))
		}
		pods := len(noopTestPods)
		assert.Equal(t, map[string]int{
			"get " + resHAProxyCfgs:          pods,
			"list " + resHAProxyMapFiles:     pods,
			"list " + resHAProxyGeneralFiles: pods,
			"list " + resHAProxyCRTListFiles: pods,
		}, apiRequests(kube, crd), "a drift check reads live and writes nothing")
	}
}

// TestUpdateDeploymentStatus_NoopApplyRestoresEntryTheCacheShowsChanged: the
// cache only lets a no-op apply skip while it shows the pod's last apply. An
// entry the cache shows removed or recreated is applied again at once.
func TestUpdateDeploymentStatus_NoopApplyRestoresEntryTheCacheShowsChanged(t *testing.T) {
	tamper := map[string]func(t *testing.T, ctx context.Context, crd *fake.Clientset){
		"entry removed": func(t *testing.T, ctx context.Context, crd *fake.Clientset) {
			t.Helper()
			client := crd.HaproxyTemplateICV1alpha1().HAProxyCfgs("default")
			obj, err := client.Get(ctx, "test-config-haproxycfg", metav1.GetOptions{})
			require.NoError(t, err)
			obj.Status.DeployedToPods = withoutPod(obj.Status.DeployedToPods, "haproxy-0")
			_, err = client.UpdateStatus(ctx, obj, metav1.UpdateOptions{})
			require.NoError(t, err)
		},
		"object recreated": func(t *testing.T, ctx context.Context, crd *fake.Clientset) {
			t.Helper()
			client := crd.HaproxyTemplateICV1alpha1().HAProxyCfgs("default")
			obj, err := client.Get(ctx, "test-config-haproxycfg", metav1.GetOptions{})
			require.NoError(t, err)
			require.NoError(t, client.Delete(ctx, obj.Name, metav1.DeleteOptions{}))
			obj.ResourceVersion = ""
			obj.UID = "recreated"
			obj.ManagedFields = nil
			obj.Status.DeployedToPods = nil
			_, err = client.Create(ctx, obj, metav1.CreateOptions{})
			require.NoError(t, err)
		},
	}
	for name, change := range tamper {
		t.Run(name, func(t *testing.T) {
			ctx, kube, crd, publisher := newInformerBackedPublisher(t)
			req := auxPublishRequest()
			_, err := publisher.PublishConfig(ctx, &req)
			require.NoError(t, err)
			for _, pod := range noopTestPods {
				require.NoError(t, publisher.UpdateDeploymentStatus(ctx, noopUpdate(pod.name, pod.uid, pod.runtimeID, false)))
			}
			waitCachedRuntimeConfig(t, ctx, crd, publisher)

			change(t, ctx, crd)
			waitCachedRuntimeConfig(t, ctx, crd, publisher)
			clearRequests(kube, crd)
			pod := noopTestPods[0]
			require.NoError(t, publisher.UpdateDeploymentStatus(ctx, noopUpdate(pod.name, pod.uid, pod.runtimeID, false)))

			assert.Equal(t, 1, apiRequests(kube, crd)["patch "+resHAProxyCfgs+"/status"], "the changed entry is applied again")
			assertEntryRestored(t, ctx, crd, resHAProxyCfgs, auxObjectNames{})
		})
	}
}
