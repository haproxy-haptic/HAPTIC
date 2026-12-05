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

package deployer

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/events"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/metrics"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
	agentclient "github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/client"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/haproxytest"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/server"
)

// reloadsByReason sums a reload counter per reason label, keeping only the
// series whose result label (when it has one) is "ok".
func reloadsByReason(t *testing.T, registry prometheus.Gatherer, name string) map[string]float64 {
	t.Helper()
	families, err := registry.Gather()
	require.NoError(t, err)
	out := map[string]float64{}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			reason, ok := "", true
			for _, label := range metric.GetLabel() {
				switch label.GetName() {
				case "reason":
					reason = label.GetValue()
				case "result":
					ok = label.GetValue() == "ok"
				}
			}
			if value := metric.GetCounter().GetValue(); ok && value > 0 {
				out[reason] += value
			}
		}
	}
	return out
}

// The controller's reload counter must account for every worker the pod's
// HAProxy started, not just the reloads an apply performed while the
// controller waited: a paced reload fires after its apply returned, and a
// restarted HAProxy container reloads without any apply at all.
func TestControllerCountsEveryReloadTheAgentCounts(t *testing.T) {
	bus := testutil.NewTestBus()
	published := bus.Subscribe("deployer-test", 200)
	registry := prometheus.NewRegistry()
	domain := metrics.NewMetrics(registry)
	collector := metrics.New(domain, bus)
	bus.Start()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = collector.Start(ctx) }()
	deployBus := &deployerBus{EventBus: bus, Events: published}

	// Long enough that the second apply lands inside the window on a loaded CI runner.
	const pacing = 2 * time.Second
	agent := startAgent(t, "haproxy-0", &server.Config{ReloadIntervalMin: pacing})
	component := New(bus, testutil.NewTestLogger(), 0, domain)
	agentReloads := func() map[string]float64 {
		return reloadsByReason(t, agent.registry, "haptic_agent_reloads_total")
	}
	total := func(counts map[string]float64) (sum float64) {
		for _, n := range counts {
			sum += n
		}
		return sum
	}

	plan1, config1, aux1 := renderFor("plan-1", "192.0.2.1", mapEntry)
	deployTo(t, component, deployBus, plan1, config1, aux1, "config_validation", agent.endpoint)

	// The model holds no backend, so HAProxy refuses the address change and the
	// agent falls back to a reload, which the pacing window defers.
	plan2, config2, aux2 := renderFor("plan-2", "192.0.2.2", mapEntry)
	paced := deployTo(t, component, deployBus, plan2, config2, aux2, "config_validation", agent.endpoint)
	require.Equal(t, 1, paced.PendingReloads)
	// The agent counts a reload before its new worker answers, so wait for
	// the reload to settle too: a restart staged while the agent still waits
	// for its worker would be taken for the worker its own reload started.
	client, err := agentclient.New(&agentclient.Config{
		BaseURL: agent.endpoint.URL, Username: agent.endpoint.Username, Password: agent.endpoint.Password,
	})
	require.NoError(t, err)
	t.Cleanup(client.Close)
	require.Eventually(t, func() bool {
		state, err := client.State(t.Context(), api.StateRead{})
		return err == nil && state.RunningPlanID == plan2.ID && total(agentReloads()) == 2
	}, 10*time.Second, 20*time.Millisecond)

	// The HAProxy container restarts: a new worker nobody asked for, and a
	// baseline the next apply has to reload onto.
	agent.model.With(func(m *haproxytest.Model) { m.Pid += 7 })
	deployTo(t, component, deployBus, plan2, config2, aux2, events.TriggerReasonDriftPrevention, agent.endpoint)
	require.Eventually(t, func() bool { return total(agentReloads()) == 4 }, 10*time.Second, 20*time.Millisecond)

	deployTo(t, component, deployBus, plan2, config2, aux2, events.TriggerReasonDriftPrevention, agent.endpoint)
	assert.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Equal(c, agentReloads(), reloadsByReason(t, registry, "haptic_haproxy_reloads_total"))
	}, 5*time.Second, 20*time.Millisecond)
}
