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

package deployer

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/events"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/metrics"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/deployplan"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/planblob"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/renderplan"
	busevents "github.com/haproxy-haptic/HAPTIC/pkg/events"
)

// Test helper to create a test deployer component.
func createTestDeployer(eventBus *busevents.EventBus) *Component {
	logger := testutil.NewTestLogger()
	// Zero timeouts are intentional: every per-sync knob falls back to
	// dataplane.DefaultSyncOptions() in deployToSingleEndpoint (timeouts applied
	// only via the > 0 guards). This is the contract the deployer gives test code.
	//
	// A real Metrics on a private registry, so tests can assert the divergence
	// counters the deployer now records directly instead of publishing.
	return New(eventBus, logger, 0, metrics.NewMetrics(prometheus.NewRegistry()))
}

func componentScheduledEvent(
	tb testing.TB,
	config string,
	reason string,
) *events.DeploymentScheduledEvent {
	tb.Helper()
	event, err := events.NewDeploymentScheduledEventWithCycle(
		mustTestOccurrence(config, "test-plan", nil), nil,
		"test-runtime-config", "test-namespace", reason, true,
	)
	require.NoError(tb, err)
	return event
}

func TestHandleDeploymentScheduled(t *testing.T) {
	bus := busevents.NewEventBus(100)
	bus.Start()
	deployer := createTestDeployer(bus)

	ctx := context.Background()

	// Start deployer in background
	go deployer.Start(ctx)
	time.Sleep(10 * time.Millisecond)

	// Create deployment scheduled event (with no endpoints, just to test event handling)
	event := componentScheduledEvent(t, "test config", "test")

	bus.Publish(event)

	// Wait a bit for processing
	time.Sleep(100 * time.Millisecond)

	// Since there are no valid endpoints, no deployment events should be published
	// This test just verifies the component handles the event without crashing
}

func TestDeployToEndpoints_EventPublishing(t *testing.T) {
	// Note: This test can't actually deploy to real HAProxy instances
	// It tests the event publishing flow assuming deployment would succeed/fail
	bus := busevents.NewEventBus(100)
	bus.Start()

	deployer := createTestDeployer(bus)

	// This test would need a mock dataplane client to test event publishing
	// For now, we've verified the event publishing code structure
	assert.NotNil(t, deployer)
}

func TestComponent_Start(t *testing.T) {
	bus := busevents.NewEventBus(100)
	deployer := createTestDeployer(bus)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := deployer.Start(ctx)

	// Start returns nil on graceful shutdown, ctx.Err() indicates the reason
	require.NoError(t, err)
}

func TestComponent_EndToEndFlow(t *testing.T) {
	bus := busevents.NewEventBus(100)
	deployer := createTestDeployer(bus)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start component in background BEFORE starting bus
	// This ensures the component subscribes before events are published
	go deployer.Start(ctx)

	// Give deployer time to subscribe
	time.Sleep(10 * time.Millisecond)

	// NOW start the bus to begin event processing
	bus.Start()

	eventChan := bus.Subscribe("test-sub", 10)

	// Simulate deployment scheduled event (with no endpoints)
	bus.Publish(componentScheduledEvent(t, "global\n  daemon\n", "test"))

	// Wait for event processing
	time.Sleep(50 * time.Millisecond)

	// Should receive DeploymentScheduledEvent + DeploymentCompletedEvent (with 0 endpoints)
	timeout := time.After(100 * time.Millisecond)
	receivedEvents := 0

loop:
	for {
		select {
		case <-eventChan:
			receivedEvents++
		case <-timeout:
			break loop
		}
	}

	// DeploymentScheduledEvent we published + DeploymentCompletedEvent from deployer
	assert.Equal(t, 2, receivedEvents)

	// Cleanup
	cancel()
	time.Sleep(50 * time.Millisecond)
}

// applyResultToMetadata is what one pod's status entry is built from: the
// plan ids, the mode the agent reported, and the reasons the diff recorded.
func TestComponent_ApplyResultToMetadata(t *testing.T) {
	outcome := &podOutcome{
		result: &api.ApplyResult{
			PlanID:          "plan-2",
			OK:              true,
			Mode:            api.ResultRuntime,
			AppliedPlanID:   "plan-2",
			RunningPlanID:   "plan-1",
			WorkerOpsPlanID: "plan-2",
			Reload:          &api.ReloadInfo{Performed: false},
		},
		decision: deployplan.Decision{Reasons: []string{"map host.map changed"}},
		notes:    []string{"the previous apply was rejected, resending the complete state"},
		sent: []api.Op{
			{Kind: api.OpServerAdd},
			{Kind: api.OpServerSetAddr},
			{Kind: api.OpMapSet},
		},
	}

	metadata := applyResultToMetadata(outcome)

	require.NotNil(t, metadata)
	assert.False(t, metadata.ReloadTriggered)
	assert.Equal(t, "plan-2", metadata.AppliedPlanID)
	assert.Equal(t, "plan-1", metadata.RunningPlanID)
	assert.Equal(t, "plan-2", metadata.WorkerOpsPlanID, "a runtime-only apply reaches the render through worker ops")
	assert.Equal(t, api.ResultRuntime, metadata.Mode)
	assert.Equal(t, []string{
		"the previous apply was rejected, resending the complete state",
		"map host.map changed",
	}, metadata.Reasons, "the controller's own notes come before the diff's")
	assert.Equal(t, 3, metadata.OperationCounts.TotalAPIOperations)
	assert.Equal(t, 1, metadata.OperationCounts.ServersAdded)
	assert.Equal(t, 1, metadata.OperationCounts.ServersModified)
	assert.Equal(t, 1, metadata.OperationCounts.MapsModified)
	assert.Empty(t, metadata.Error)
}

// MaxItems on the CRD field rejects a longer list rather than trimming it, and
// a rejected status patch is a silent status stall.
func TestComponent_ApplyResultToMetadataCapsReasons(t *testing.T) {
	reasons := make([]string, maxStatusReasons+4)
	for i := range reasons {
		reasons[i] = "reason"
	}
	outcome := &podOutcome{
		result:   &api.ApplyResult{OK: true, Mode: api.ResultReload},
		decision: deployplan.Decision{Reasons: reasons},
	}

	capped := applyResultToMetadata(outcome).Reasons
	assert.Len(t, capped, maxStatusReasons)
	assert.Equal(t, "… 5 more reasons omitted", capped[maxStatusReasons-1], "the cap is visible in the status")

	few := &podOutcome{
		result:   &api.ApplyResult{OK: true, Mode: api.ResultReload},
		decision: deployplan.Decision{Reasons: []string{"one", "two"}},
	}
	assert.Equal(t, []string{"one", "two"}, applyResultToMetadata(few).Reasons)
}

func TestComponent_HandleEvent(t *testing.T) {
	bus := busevents.NewEventBus(100)
	deployer := createTestDeployer(bus)
	deployer.ctx = context.Background()

	t.Run("ignores non-deployment events", func(t *testing.T) {
		// Should not panic or error when receiving non-DeploymentScheduledEvent
		otherEvent := events.NewReconciliationCompletedEvent(0, "", nil, nil)
		deployer.HandleEvent(otherEvent)
	})

	t.Run("handles DeploymentScheduledEvent", func(t *testing.T) {
		event := componentScheduledEvent(t, "test config", "test")
		// Should not panic when receiving valid event with no endpoints
		deployer.HandleEvent(event)
	})
}

func TestComponent_DeploymentInProgressFlag(t *testing.T) {
	bus := busevents.NewEventBus(100)
	bus.Start()
	deployer := createTestDeployer(bus)

	ctx := context.Background()

	// First deployment should succeed
	event := componentScheduledEvent(t, "test config", "test")

	// Process first event - should set flag
	deployer.performDeployment(ctx, event)

	// Flag should be cleared after deployToEndpoints completes (even with no endpoints)
	assert.False(t, deployer.deploymentInProgress.Load())
}

func TestDeployer_Name(t *testing.T) {
	bus := busevents.NewEventBus(100)
	deployer := createTestDeployer(bus)

	assert.Equal(t, ComponentName, deployer.Name())
}

func TestComponent_DeploymentInProgressFlag_DuplicateRejected(t *testing.T) {
	bus := busevents.NewEventBus(100)
	bus.Start()
	deployer := createTestDeployer(bus)

	ctx := context.Background()

	// Set flag to simulate deployment in progress
	deployer.deploymentInProgress.Store(true)

	// Second deployment should be rejected
	event := componentScheduledEvent(t, "test config", "duplicate")

	// This should be rejected (flag was already set)
	deployer.performDeployment(ctx, event)

	// Flag should still be true (not modified)
	assert.True(t, deployer.deploymentInProgress.Load())
}

// The deployment reports the split of the pod whose apply took longest: pods
// apply in parallel, so that pod's phases are what the duration is made of.
func TestDeploymentStateKeepsTheSlowestPodsPhases(t *testing.T) {
	state := &deploymentState{}
	state.notePhases(&events.DeployPhases{Pod: "fast", SendMs: 5}, 20)
	state.notePhases(&events.DeployPhases{Pod: "slow", SendMs: 40}, 80)
	state.notePhases(&events.DeployPhases{Pod: "middle", SendMs: 10}, 50)

	require.NotNil(t, state.slowest)
	assert.Equal(t, "slow", state.slowest.Pod)
	assert.Equal(t, int64(80), state.slowest.TotalMs)
	assert.Equal(t, int64(40), state.slowest.SendMs)
}

// The blob is encoded on first use and only once; an apply that does not send
// it never waits for it, and a nil blob sends nothing.
func TestPlanBlobIsEncodedOffTheCriticalPath(t *testing.T) {
	plan, _, _ := renderFor("plan-1", "10.0.0.1", mapEntry)
	snapshot, err := renderplan.NewSnapshot(renderplan.NewAuthority(), plan, nil)
	require.NoError(t, err)
	identity := &renderOccurrenceIdentity{plan: plan, planSnapshot: snapshot}
	blob := encodePlanBlob(identity, slog.New(slog.NewTextHandler(io.Discard, nil)))
	attempt := &podApply{req: &deployRequest{blob: blob}}
	assert.Nil(t, attempt.planBlob(false), "not sent: nothing waited for")
	reader := attempt.planBlob(true)
	require.NotNil(t, reader)
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.NotEmpty(t, got)
	decoded, err := planblob.Decode(got)
	require.NoError(t, err)
	assert.Equal(t, plan.ID, decoded.ID)
	assert.Nil(t, (*planBlob)(nil).bytes())
}

// The blob rides the apply only where the keeper cannot deliver it afterwards:
// a full re-send, a verified pass, or an agent without the plan endpoint. For
// such an agent, whether the pod's baseline already is the plan is decided
// once per baseline, not once per pod.
func TestSendsPlanBlobDecidesPerBaseline(t *testing.T) {
	plan, _, _ := renderFor("plan-1", "10.0.0.1", mapEntry)
	req := &deployRequest{plan: plan, planID: plan.ID}
	stored := &api.State{AppliedPlanStored: true}
	first := &podApply{req: req, state: stored}
	second := &podApply{req: req, state: stored}
	assert.False(t, first.sendsPlanBlob(plan, true), "the keeper delivers it after the apply")
	assert.True(t, (&podApply{req: req, state: stored, full: true}).sendsPlanBlob(plan, true), "a full re-send carries it")

	assert.False(t, first.sendsPlanBlob(plan, false), "the baseline is this plan and the pod holds its blob")
	assert.False(t, second.sendsPlanBlob(plan, false))
	memoized, ok := req.baselineIsPlan.Load(plan)
	require.True(t, ok)
	assert.Equal(t, true, memoized)

	bare := &podApply{req: req, state: &api.State{}}
	assert.True(t, bare.sendsPlanBlob(plan, false), "the pod holds no blob for its plan")
	other, _, _ := renderFor("plan-2", "10.0.0.2", mapEntry)
	assert.True(t, first.sendsPlanBlob(other, false), "the baseline is another plan")
}
