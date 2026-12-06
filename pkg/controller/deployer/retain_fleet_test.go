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
	"testing"

	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/agenttest"
)

// A pod that left the fleet takes everything the deployer kept for it along:
// the file contents it last accepted, the plan keeper's bookkeeping and its
// metric series. Pods are replaced for good, so whatever stays keyed by a gone
// pod accumulates for the controller's lifetime.
func TestRetainFleet_ForgetsPodsThatLeft(t *testing.T) {
	bus := newTestBus(t)
	component := createTestDeployer(bus.EventBus)
	gone := agentEndpoint(agenttest.New(t), "haproxy-0")
	gone.PodUID = "uid-gone"
	live := agentEndpoint(agenttest.New(t), "haproxy-1")
	live.PodUID = "uid-live"

	plan, config, aux := renderFor("plan-1", "192.0.2.1", mapEntry)
	require.Equal(t, 1, deployTo(t, component, bus, plan, config, aux, "config_validation", gone).Succeeded)
	component.metrics.RecordApplyRejected(gone.PodName)
	component.keeper.mu.Lock()
	component.keeper.noEndpoint[podKey(&gone)] = true
	component.keeper.mu.Unlock()

	require.Equal(t, 1, deployTo(t, component, bus, plan, config, aux, "pod_discovery", live).Succeeded)
	component.keeper.Wait()

	component.contentProofMu.Lock()
	_, goneProofs := component.contentProofs[podKey(&gone)]
	_, liveProofs := component.contentProofs[podKey(&live)]
	component.contentProofMu.Unlock()
	assert.False(t, goneProofs, "the gone pod's file contents are released")
	assert.True(t, liveProofs, "the live pod keeps the proofs its next patch needs")

	component.keeper.mu.Lock()
	assert.NotContains(t, component.keeper.noEndpoint, podKey(&gone))
	component.keeper.mu.Unlock()

	assert.Equal(t, 1, promtestutil.CollectAndCount(component.metrics.AgentApplyTotal),
		"only the live pod's apply series remains")
	assert.Equal(t, 1.0, promtestutil.ToFloat64(component.metrics.AgentApplyTotal.WithLabelValues(live.PodName, "reload")))
	assert.Zero(t, promtestutil.CollectAndCount(component.metrics.ApplyRejectedTotal))
}
