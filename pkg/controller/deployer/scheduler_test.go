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
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/haproxy-haptic/HAPTIC/pkg/apis/haproxytemplate/v1alpha1"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/events"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane"
	busevents "github.com/haproxy-haptic/HAPTIC/pkg/events"
)

// initLoopChannels creates the deploy-loop coordination channels WITHOUT starting
// the loop. Use it for tests that call handleDeploymentCompleted /
// checkDeploymentTimeout directly: those call signalCompleted(), which would be a
// silent no-op on a nil channel (a send case on a nil channel is never selected,
// so it always falls through to default). Creating the channels makes the signal
// observable and matches the production invariant that Start() created them.
func initLoopChannels(s *DeploymentScheduler) {
	s.pendingSignal = make(chan struct{}, 1)
	s.completed = make(chan struct{}, 1)
	s.loopDone = make(chan struct{})
}

func completionForActiveDeployment(s *DeploymentScheduler, result *events.DeploymentResult) *events.DeploymentCompletedEvent {
	s.schedulerMutex.Lock()
	if !s.state.deployInFlight {
		s.state.deployInFlight = true
	}
	if s.state.activeDeploymentID == "" {
		s.state.activeDeploymentID = "test-deployment"
	}
	if s.state.activeOccurrence == nil {
		s.mu.RLock()
		s.state.activeOccurrence = s.lastValidatedOccurrence
		s.mu.RUnlock()
	}
	if s.state.activeOccurrence == nil {
		plan := result.Plan
		config := "validated-config"
		if plan == nil {
			plan = exactTestPlan("test-plan", config)
		} else {
			for i := range plan.Files {
				if plan.Files[i].Path == "haproxy.cfg" && plan.Files[i].ContentKnown {
					config = plan.Files[i].Content
					break
				}
			}
		}
		s.state.activeOccurrence = mustOccurrenceFor(plan, config, nil, nil)
	}
	deploymentID := s.state.activeDeploymentID
	occurrence := s.state.activeOccurrence
	s.schedulerMutex.Unlock()
	completed, err := events.NewDeploymentResultWithOccurrence(occurrence)
	if err != nil {
		panic(err)
	}
	completed.DeploymentID = deploymentID
	completed.Total = result.Total
	completed.Succeeded = result.Succeeded
	completed.Failed = result.Failed
	completed.DurationMs = result.DurationMs
	completed.ReloadsTriggered = result.ReloadsTriggered
	completed.TotalAPIOperations = result.TotalAPIOperations
	completed.PendingReloads = result.PendingReloads
	completed.PendingReloadUntil = result.PendingReloadUntil
	completed.Superseded = result.Superseded
	completed.OperationBreakdown = result.OperationBreakdown
	completed.BackendDiffFields = result.BackendDiffFields
	completed.PodSetHash = result.PodSetHash
	event, err := events.NewDeploymentCompletedEventWithCycle(completed)
	if err != nil {
		panic(err)
	}
	return event
}

// startLoopForTest wires the deploy-loop channels and starts runDeployLoop in a
// goroutine bound to ctx (mirroring what Start() does). The caller owns ctx and
// must cancel it (via defer cancel()) so the loop exits and doesn't leak. The
// loop closes loopDone on exit; tests that need to join it can select on
// s.loopDone.
func startLoopForTest(t *testing.T, s *DeploymentScheduler, ctx context.Context) {
	t.Helper()
	s.ctx = ctx
	initLoopChannels(s)
	go s.runDeployLoop(ctx)
}

func TestNewDeploymentScheduler(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	minInterval := 100 * time.Millisecond
	timeout := 30 * time.Second

	scheduler := newDeploymentScheduler(bus, logger, minInterval, timeout)

	require.NotNil(t, scheduler)
	assert.Equal(t, minInterval, scheduler.minDeploymentInterval)
	assert.Equal(t, timeout, scheduler.deploymentTimeout)
	// eventChan is nil after construction - subscribed in Start() for leader-only components
	assert.Nil(t, scheduler.eventChan)
}

func TestDeploymentScheduler_Start(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 100*time.Millisecond, 30*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := scheduler.Start(ctx)

	// Start returns nil on graceful shutdown
	require.NoError(t, err)
}

func TestDeploymentScheduler_HandleTemplateRendered(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 100*time.Millisecond, 30*time.Second)

	config := "global\n  daemon\n"
	occurrence := mustTestOccurrence(config, "plan-1", nil)
	event, err := events.NewTemplateRenderedEventWithOccurrence(occurrence, 50, "", true)
	require.NoError(t, err)

	scheduler.handleTemplateRendered(t.Context(), event)

	scheduler.mu.RLock()
	defer scheduler.mu.RUnlock()

	assert.True(t, sameOccurrence(occurrence, scheduler.lastRenderedOccurrence))
}

func TestDeploymentScheduler_HandleValidationCompleted(t *testing.T) {
	bus := testutil.NewTestBus()
	eventChan := bus.Subscribe("test-sub", 50)
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)

	// Run the deploy loop so scheduleOrQueue's pending → published event flows
	// (minInterval=0 → the loop emits immediately on signal).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startLoopForTest(t, scheduler, ctx)

	t.Run("caches validated config", func(t *testing.T) {
		occurrence := primeRendered(scheduler, "global\n  daemon\n", "checksum-cache", "plan-cache")

		scheduler.dispatchRender(ctx, "corr-cache", true, "config_validation")

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.True(t, sameOccurrence(occurrence, scheduler.lastValidatedOccurrence))
	})

	t.Run("no rendered config available", func(t *testing.T) {
		// Reset state
		scheduler.mu.Lock()
		scheduler.lastRenderedOccurrence = nil
		scheduler.mu.Unlock()

		// Should not panic when no config available
		scheduler.dispatchRender(ctx, "corr-empty", true, "config_validation")
	})

	t.Run("schedules deployment when endpoints available", func(t *testing.T) {
		primeRendered(scheduler, "global\n  daemon\n", "checksum-endpoints", "plan-endpoints")
		scheduler.mu.Lock()
		scheduler.currentEndpoints = []dataplane.Endpoint{
			{URL: "http://localhost:5555"},
		}
		scheduler.mu.Unlock()

		scheduler.dispatchRender(ctx, "corr-endpoints", true, "config_validation")

		// The loop picks up the pending deploy and publishes it.
		testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, eventChan, testutil.LongTimeout)
	})
}

func TestDeploymentScheduler_HandlePodsDiscovered(t *testing.T) {
	bus := testutil.NewTestBus()
	eventChan := bus.Subscribe("test-sub", 50)
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)

	// Run the deploy loop so the valid-config subtest's pending deploy is emitted.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startLoopForTest(t, scheduler, ctx)

	t.Run("updates endpoints", func(t *testing.T) {
		endpoints := []dataplane.Endpoint{
			{URL: "http://localhost:5555"},
			{URL: "http://localhost:5556"},
		}

		event := events.NewHAProxyPodsDiscoveredEvent(endpoints, len(endpoints))

		scheduler.handlePodsDiscovered(ctx, event)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.Len(t, scheduler.currentEndpoints, 2)
	})

	t.Run("skips deployment without valid config", func(t *testing.T) {
		scheduler.mu.Lock()
		scheduler.lastValidatedOccurrence = nil
		scheduler.mu.Unlock()

		event := events.NewHAProxyPodsDiscoveredEvent([]dataplane.Endpoint{
			{URL: "http://localhost:5555"},
		}, 1)

		scheduler.handlePodsDiscovered(ctx, event)

		// Should not schedule deployment (no valid config)
		select {
		case e := <-eventChan:
			if _, ok := e.(*events.DeploymentScheduledEvent); ok {
				t.Fatal("should not schedule deployment without valid config")
			}
		case <-time.After(50 * time.Millisecond):
			// Expected - no deployment scheduled
		}
	})

	t.Run("schedules deployment with valid config", func(t *testing.T) {
		primeValidated(scheduler, "global\n  daemon\n", "checksum-pods", "plan-pods")

		event := events.NewHAProxyPodsDiscoveredEvent([]dataplane.Endpoint{
			{URL: "http://localhost:5555"},
		}, 1)

		scheduler.handlePodsDiscovered(ctx, event)

		// The loop picks up the pending deploy and publishes it.
		testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, eventChan, testutil.LongTimeout)
	})
}

// When validation fails for any reason, the scheduler should deploy the last known good config.
func TestDeploymentScheduler_HandleValidationFailed(t *testing.T) {
	bus := testutil.NewTestBus()
	eventChan := bus.Subscribe("test-sub", 50)
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)

	// Run the deploy loop so the fallback subtest's pending deploy is emitted.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startLoopForTest(t, scheduler, ctx)

	t.Run("deploys cached config on any validation failure", func(t *testing.T) {
		primeValidated(scheduler, "global\n  daemon\n", "checksum-fallback", "plan-fallback")
		scheduler.mu.Lock()
		scheduler.currentEndpoints = []dataplane.Endpoint{
			{URL: "http://localhost:5555"},
		}
		scheduler.mu.Unlock()

		// Any trigger reason should trigger fallback deployment
		event := events.NewValidationFailedEvent([]string{"error"}, 100, "config_change")

		scheduler.handleValidationFailed(ctx, event)

		// The loop picks up the pending fallback deploy and publishes it.
		scheduled := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, eventChan, testutil.LongTimeout)
		assert.Equal(t, "validation_fallback", scheduled.Reason)
	})

	t.Run("skips fallback without valid config", func(t *testing.T) {
		scheduler.mu.Lock()
		scheduler.lastValidatedOccurrence = nil
		scheduler.mu.Unlock()

		event := events.NewValidationFailedEvent([]string{"error"}, 100, "config_change")

		scheduler.handleValidationFailed(ctx, event)

		// Should not schedule deployment
		select {
		case e := <-eventChan:
			if _, ok := e.(*events.DeploymentScheduledEvent); ok {
				t.Fatal("should not schedule deployment without valid config")
			}
		case <-time.After(50 * time.Millisecond):
			// Expected
		}
	})

	t.Run("skips fallback without endpoints", func(t *testing.T) {
		primeValidated(scheduler, "global\n  daemon\n", "checksum-no-pods", "plan-no-pods")
		scheduler.mu.Lock()
		scheduler.currentEndpoints = []dataplane.Endpoint{} // No endpoints
		scheduler.mu.Unlock()

		event := events.NewValidationFailedEvent([]string{"error"}, 100, "config_change")

		scheduler.handleValidationFailed(ctx, event)

		// Should not schedule deployment
		select {
		case e := <-eventChan:
			if _, ok := e.(*events.DeploymentScheduledEvent); ok {
				t.Fatal("should not schedule deployment without endpoints")
			}
		case <-time.After(50 * time.Millisecond):
			// Expected
		}
	})
}

func TestDeploymentScheduler_HandleDeploymentCompleted(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)
	// handleDeploymentCompleted calls signalCompleted(), which is a no-op send on
	// a nil channel unless the loop channels exist. Create them (no loop running).
	initLoopChannels(scheduler)

	scheduler.schedulerMutex.Lock()
	scheduler.state.deployInFlight = true
	scheduler.schedulerMutex.Unlock()

	event := completionForActiveDeployment(scheduler, &events.DeploymentResult{
		Total:      2,
		Succeeded:  2,
		DurationMs: 100,
	})

	scheduler.handleDeploymentCompleted(event)

	scheduler.schedulerMutex.Lock()
	defer scheduler.schedulerMutex.Unlock()

	assert.False(t, scheduler.state.deployInFlight)
}

func TestDeploymentScheduler_HandleConfigPublished(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)

	event := events.NewConfigPublishedEvent(
		"test-config",
		"test-namespace",
		5, // mapFileCount
		3, // secretCount
	)

	scheduler.handleConfigPublished(event)

	scheduler.mu.RLock()
	defer scheduler.mu.RUnlock()

	assert.Equal(t, "test-config", scheduler.runtimeConfigName)
	assert.Equal(t, "test-namespace", scheduler.runtimeConfigNamespace)
}

func TestDeploymentScheduler_HandleLostLeadership(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)

	// Set up state that should be cleared
	scheduler.schedulerMutex.Lock()
	scheduler.state.deployInFlight = true
	scheduler.workRevision = 7
	scheduler.state.pending = &scheduledDeployment{
		occurrence: mustTestOccurrence("test", "test-plan", nil),
		reason:     "test",
	}
	scheduler.schedulerMutex.Unlock()

	event := events.NewLostLeadershipEvent("test-pod", "leadership_lost")

	scheduler.handleLostLeadership(event)

	scheduler.schedulerMutex.Lock()
	defer scheduler.schedulerMutex.Unlock()

	assert.False(t, scheduler.state.deployInFlight)
	assert.Nil(t, scheduler.state.pending)
	assert.Equal(t, uint64(8), scheduler.workRevision)
}

// TestDeploymentScheduler_ScheduleOrQueue verifies the latest-wins pending slot.
// No deploy loop is running here, so the pending slot stays populated for
// inspection; deployInFlight=true also keeps it from being eligible for dispatch
// even if a loop were running. scheduleOrQueue calls signalLoop(), which needs
// the loop channels to exist, so create them.
func TestDeploymentScheduler_ScheduleOrQueue(t *testing.T) {
	bus := testutil.NewTestBus()
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)
	ctx := context.Background()
	scheduler.ctx = ctx
	initLoopChannels(scheduler)

	t.Run("sets pending slot", func(t *testing.T) {
		scheduler.schedulerMutex.Lock()
		scheduler.state.deployInFlight = true
		scheduler.state.pending = nil
		scheduler.schedulerMutex.Unlock()

		scheduleExact(scheduler, ctx, "config", nil, "test", "test-correlation-id")

		scheduler.schedulerMutex.Lock()
		defer scheduler.schedulerMutex.Unlock()

		require.NotNil(t, scheduler.state.pending)
		assert.Equal(t, "test", scheduler.state.pending.reason)
	})

	t.Run("latest wins in pending slot", func(t *testing.T) {
		scheduler.schedulerMutex.Lock()
		scheduler.state.deployInFlight = true
		scheduler.state.pending = nil
		scheduler.schedulerMutex.Unlock()

		scheduleExact(scheduler, ctx, "config1", nil, "first", "correlation-1")
		scheduleExact(scheduler, ctx, "config2", nil, "second", "correlation-2")

		scheduler.schedulerMutex.Lock()
		defer scheduler.schedulerMutex.Unlock()

		require.NotNil(t, scheduler.state.pending)
		assert.Equal(t, "second", scheduler.state.pending.reason)
		identity, err := inspectOccurrence(scheduler.state.pending.occurrence)
		require.NoError(t, err)
		assert.Equal(t, "config2", identity.config)
	})
}

func TestDeploymentScheduler_HandleEvent(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)

	ctx := context.Background()
	scheduler.ctx = ctx
	// DeploymentCompletedEvent routing calls signalCompleted(); give it channels.
	initLoopChannels(scheduler)

	t.Run("routes TemplateRenderedEvent", func(t *testing.T) {
		config := "global\n  daemon\n"
		occurrence := mustTestOccurrence(config, "plan-route-1", nil)
		event, err := events.NewTemplateRenderedEventWithOccurrence(occurrence, 50, "", true)
		require.NoError(t, err)

		scheduler.handleEvent(ctx, event)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.True(t, sameOccurrence(occurrence, scheduler.lastRenderedOccurrence))
	})

	t.Run("routes TemplateRenderedEvent", func(t *testing.T) {
		// The render is the deploy trigger now: routing it must promote the
		// cache without waiting for a separate verdict.
		config := "global\n"
		occurrence := mustTestOccurrence(config, "plan-route-2", nil)
		rendered, err := events.NewTemplateRenderedEventWithOccurrence(occurrence, 50, "", true)
		require.NoError(t, err)
		scheduler.handleEvent(ctx, rendered)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.True(t, sameOccurrence(occurrence, scheduler.lastValidatedOccurrence))
	})

	t.Run("routes RenderGateCompletedEvent", func(t *testing.T) {
		scheduler.mu.RLock()
		occurrence := scheduler.lastRenderedOccurrence
		scheduler.mu.RUnlock()
		verdict, err := events.NewRenderGateCompletedEventWithCycle(
			occurrence, false, true, true, "boom", false, 5,
		)
		require.NoError(t, err)
		scheduler.handleEvent(ctx, verdict)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.True(t, scheduler.gatePinned, "a refusal must hold the next render")
	})

	t.Run("routes HAProxyPodsDiscoveredEvent", func(t *testing.T) {
		event := events.NewHAProxyPodsDiscoveredEvent([]dataplane.Endpoint{
			{URL: "http://localhost:5555"},
		}, 1)

		scheduler.handleEvent(ctx, event)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.Len(t, scheduler.currentEndpoints, 1)
	})

	t.Run("routes ConfigPublishedEvent", func(t *testing.T) {
		event := events.NewConfigPublishedEvent(
			"test-config",
			"test-namespace",
			5, // mapFileCount
			3, // secretCount
		)

		scheduler.handleEvent(ctx, event)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.Equal(t, "test-config", scheduler.runtimeConfigName)
	})

	t.Run("routes LostLeadershipEvent", func(t *testing.T) {
		scheduler.schedulerMutex.Lock()
		scheduler.state.deployInFlight = true
		scheduler.schedulerMutex.Unlock()

		event := events.NewLostLeadershipEvent("test-pod", "test")

		scheduler.handleEvent(ctx, event)

		scheduler.schedulerMutex.Lock()
		defer scheduler.schedulerMutex.Unlock()

		assert.False(t, scheduler.state.deployInFlight)
	})

	t.Run("routes DeploymentCompletedEvent", func(t *testing.T) {
		scheduler.schedulerMutex.Lock()
		scheduler.state.deployInFlight = true
		scheduler.schedulerMutex.Unlock()

		event := completionForActiveDeployment(scheduler, &events.DeploymentResult{
			Total:      1,
			Succeeded:  1,
			DurationMs: 50,
		})

		scheduler.handleEvent(ctx, event)

		scheduler.schedulerMutex.Lock()
		defer scheduler.schedulerMutex.Unlock()

		assert.False(t, scheduler.state.deployInFlight)
	})

	t.Run("routes DriftPreventionTriggeredEvent", func(t *testing.T) {
		scheduler.mu.Lock()
		scheduler.lastValidatedOccurrence = nil
		scheduler.mu.Unlock()

		event := events.NewDriftPreventionTriggeredEvent(5 * time.Minute)

		// Should not panic
		scheduler.handleEvent(ctx, event)
	})

	t.Run("ignores unknown events", func(t *testing.T) {
		// Should not panic
		otherEvent := events.NewReconciliationCompletedEvent(0, "", nil, nil)
		scheduler.handleEvent(ctx, otherEvent)
	})

	t.Run("routes ConfigValidatedEvent", func(t *testing.T) {
		templateConfig := &v1alpha1.HAProxyTemplateConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "my-template",
				Namespace: "my-namespace",
			},
		}
		event := events.NewConfigValidatedEvent(nil, templateConfig, "v1", "sv1")

		scheduler.handleEvent(ctx, event)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.Equal(t, "my-template", scheduler.templateConfigName)
		assert.Equal(t, "my-namespace", scheduler.templateConfigNamespace)
	})
}

func TestDeploymentScheduler_Name(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 100*time.Millisecond, 30*time.Second)

	assert.Equal(t, SchedulerComponentName, scheduler.Name())
}

func TestDeploymentScheduler_HandleConfigValidated(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)

	t.Run("caches template config metadata", func(t *testing.T) {
		templateConfig := &v1alpha1.HAProxyTemplateConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-template",
				Namespace: "test-ns",
			},
		}
		event := events.NewConfigValidatedEvent(nil, templateConfig, "v1", "sv1")

		scheduler.handleConfigValidated(event)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.Equal(t, "test-template", scheduler.templateConfigName)
		assert.Equal(t, "test-ns", scheduler.templateConfigNamespace)
	})

	t.Run("ignores non-HAProxyTemplateConfig", func(t *testing.T) {
		// Reset state
		scheduler.mu.Lock()
		scheduler.templateConfigName = ""
		scheduler.templateConfigNamespace = ""
		scheduler.mu.Unlock()

		// Create event with a non-HAProxyTemplateConfig
		event := events.NewConfigValidatedEvent(nil, "not-a-template-config", "v1", "sv1")

		// Should not panic and should not change state
		scheduler.handleConfigValidated(event)

		scheduler.mu.RLock()
		defer scheduler.mu.RUnlock()

		assert.Equal(t, "", scheduler.templateConfigName)
		assert.Equal(t, "", scheduler.templateConfigNamespace)
	})
}

// TestDeploymentScheduler_HandleDeploymentCompleted_WithPending verifies the
// convergence contract that a deployment queued while another is in flight is
// dispatched by the loop AFTER the in-flight one completes, then the loop goes
// quiet. handleDeploymentCompleted no longer re-schedules itself (that second
// scheduling path was the source of the reload storm); it only clears
// deployInFlight and signals the loop, which picks up pending on its next cycle.
//
// Scheduling-independent by construction: rather than poking schedulerState
// directly (the old version set deployInFlight + pending under the mutex WITHOUT
// signalling the loop, so whether the loop's first iteration observed pending
// before or after the poke — and thus whether it parked on pendingSignal, which
// handleDeploymentCompleted never signals — was a pure goroutine race that timed
// out ~intermittently, issue #69), this drives the loop into a GENUINE in-flight
// deploy via the production scheduleOrQueue path. Every wakeup edge the loop
// relies on is therefore exercised the way production drives it, and pacing is on
// the loop's own observable output (the published DeploymentScheduledEvent), never
// on sleeps or exact interleavings.
func TestDeploymentScheduler_HandleDeploymentCompleted_WithPending(t *testing.T) {
	bus := testutil.NewTestBus()
	eventChan := bus.Subscribe("test-sub", 50)
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startLoopForTest(t, scheduler, ctx)

	// Drive the loop into a real in-flight deploy through the production path: the
	// loop grabs this pending, dispatches it (publishing its scheduled event), and
	// parks in awaitCompletion holding deployInFlight — the genuine state this test
	// needs, reached without touching schedulerState. Observing the published event
	// is the deterministic signal that the loop is now awaiting completion.
	scheduleExact(scheduler, ctx, "in-flight-config",
		[]dataplane.Endpoint{{URL: "http://localhost:5555"}},
		"in-flight-deployment", "in-flight-corr")
	inFlight := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, eventChan, testutil.LongTimeout)
	require.Equal(t, "in-flight-config", inFlight.Config)

	// Queue a second deploy behind the in-flight one. latest-wins fills the single
	// pending slot; the loop cannot dispatch it until the in-flight deploy completes.
	scheduleExact(scheduler, ctx, "pending-config",
		[]dataplane.Endpoint{{URL: "http://localhost:5555"}},
		"pending-deployment", "correlation-123")

	// Completing the in-flight deploy releases awaitCompletion; the loop then grabs
	// the pending deployment and emits its scheduled event. Order of these two
	// signals is irrelevant — scheduleOrQueue's signalLoop guarantees the loop
	// re-checks pending regardless of when completion lands.
	scheduler.handleDeploymentCompleted(completionForActiveDeployment(scheduler, &events.DeploymentResult{
		Total:      1,
		Succeeded:  1,
		DurationMs: 100,
	}))

	scheduled := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, eventChan, testutil.LongTimeout)
	assert.Equal(t, "pending-config", scheduled.Config)
	assert.Equal(t, "pending-deployment", scheduled.Reason)

	// Quiescence: with no completion signalled for the pending deploy, the loop is
	// parked in awaitCompletion. Nothing further may be dispatched.
	testutil.AssertNoEvent[*events.DeploymentScheduledEvent](t, eventChan, testutil.NoEventTimeout)
}

// TestDeploymentScheduler_ScheduleWithRateLimit verifies the loop waits out
// minDeploymentInterval (measured from the last deploy's end time) before
// emitting the scheduled event. The old design slept inside a per-schedule
// goroutine; the rate-limit wait now lives in the single runDeployLoop.
// A deploy loop parked in awaitCompletion — the state it spends most of its
// life in — must still exit promptly when its context is cancelled, closing
// loopDone for Start's join.
func TestDeploymentScheduler_AwaitCompletionExitsOnContextCancellation(t *testing.T) {
	bus := testutil.NewTestBus()
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	startLoopForTest(t, scheduler, ctx)

	// Enqueue work so the loop dispatches it and parks awaiting a completion
	// that never arrives.
	scheduleExact(scheduler, ctx, "config", nil, "test-cancel", "correlation-789")

	time.Sleep(50 * time.Millisecond)
	cancel()

	// The loop must return quickly (close loopDone) on cancellation.
	select {
	case <-scheduler.loopDone:
		// Expected
	case <-time.After(testutil.LongTimeout):
		t.Fatal("deploy loop should have exited on context cancellation")
	}
}

// TestDeploymentScheduler_ScheduleWithRateLimit_ComputeRuntimeConfig verifies the
// loop's publishScheduled computes the runtime config name from the cached
// template config name when no ConfigPublishedEvent has set it yet.
func TestDeploymentScheduler_ScheduleWithRateLimit_ComputeRuntimeConfig(t *testing.T) {
	bus := testutil.NewTestBus()
	eventChan := bus.Subscribe("test-sub", 50)
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Set template config name but not runtime config name
	scheduler.mu.Lock()
	scheduler.templateConfigName = "my-template"
	scheduler.templateConfigNamespace = "my-namespace"
	scheduler.runtimeConfigName = "" // Not set
	scheduler.mu.Unlock()

	startLoopForTest(t, scheduler, ctx)

	// nil parsedConfig → cold-start structural lane (no runtime-raw apply), and
	// empty endpoints → nothing to apply anyway.
	scheduleExact(scheduler, ctx, "config", nil, "test-compute-runtime", "correlation-compute")

	scheduled := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, eventChan, testutil.LongTimeout)
	// Runtime config name should be computed from template config name
	assert.NotEmpty(t, scheduled.RuntimeConfigName)
	assert.Equal(t, "my-namespace", scheduled.RuntimeConfigNamespace)
}

// TestDeploymentScheduler_DeployInFlightState replaces the old
// TestDeploymentScheduler_StatePhases. The phase state machine
// (deploymentPhase + its String() method) is gone; deployInFlight is the
// single boolean replacement. The "timeout only fires in deploying phase"
// subtest is rewritten as "timeout only fires when deployInFlight".
func TestDeploymentScheduler_DeployInFlightState(t *testing.T) {
	t.Run("initial deployInFlight is false", func(t *testing.T) {
		bus := testutil.NewTestBus()
		scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)

		scheduler.schedulerMutex.Lock()
		defer scheduler.schedulerMutex.Unlock()

		assert.False(t, scheduler.state.deployInFlight)
	})

	t.Run("timeout only fires when deployInFlight", func(t *testing.T) {
		bus := testutil.NewTestBus()
		bus.Start()
		scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 1*time.Millisecond)
		initLoopChannels(scheduler)
		ctx := context.Background()

		// Not in flight but with an expired start time - timeout MUST NOT fire.
		scheduler.schedulerMutex.Lock()
		scheduler.state.deployInFlight = false
		scheduler.state.deploymentStartTime = time.Now().Add(-10 * time.Second)
		scheduler.schedulerMutex.Unlock()

		scheduler.checkDeploymentTimeout(ctx)

		scheduler.schedulerMutex.Lock()
		// Unchanged - the timeout checker guards on deployInFlight.
		assert.False(t, scheduler.state.deployInFlight)
		scheduler.schedulerMutex.Unlock()

		// In flight with an expired timeout stays owned until termination is acknowledged.
		scheduler.schedulerMutex.Lock()
		scheduler.state.deployInFlight = true
		scheduler.state.deploymentStartTime = time.Now().Add(-10 * time.Second)
		scheduler.state.activeDeploymentID = "test-deployment"
		scheduler.state.activeCorrelationID = "test-correlation"
		scheduler.schedulerMutex.Unlock()

		scheduler.checkDeploymentTimeout(ctx)

		scheduler.schedulerMutex.Lock()
		assert.True(t, scheduler.state.deployInFlight)
		assert.True(t, scheduler.state.deploymentTimedOut)
		scheduler.schedulerMutex.Unlock()
	})
}

// countScheduledEvents drains eventChan for the given window and returns every
// DeploymentScheduledEvent seen. Used by the coalescing/no-burst tests to assert
// on the exact count published over a fixed observation window.
func countScheduledEvents(eventChan <-chan busevents.Event, window time.Duration) []*events.DeploymentScheduledEvent {
	var got []*events.DeploymentScheduledEvent
	deadline := time.After(window)
	for {
		select {
		case e := <-eventChan:
			if scheduled, ok := e.(*events.DeploymentScheduledEvent); ok {
				got = append(got, scheduled)
			}
		case <-deadline:
			return got
		}
	}
}

func TestScheduler_NoBurstUnderConcurrentReconciles(t *testing.T) {
	bus := testutil.NewTestBus()
	eventChan := bus.SubscribeTypes("burst-watcher", 200, events.EventTypeDeploymentScheduled)
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startLoopForTest(t, scheduler, ctx)

	scheduleExact(scheduler, ctx, "initial", nil, "first", "corr-initial")
	first := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, eventChan, 250*time.Millisecond)

	const n = 50
	var wg sync.WaitGroup
	wg.Add(n)
	for i := range n {
		go func(i int) {
			defer wg.Done()
			reason := "reconcile-" + strconv.Itoa(i)
			corr := "corr-" + strconv.Itoa(i)
			scheduleExact(scheduler, ctx, "config", nil, reason, corr)
		}(i)
	}
	wg.Wait()

	require.Empty(t, countScheduledEvents(eventChan, 250*time.Millisecond),
		"concurrent reconciles must not dispatch while the first deployment is in flight")
	scheduler.schedulerMutex.Lock()
	activeID := scheduler.state.activeDeploymentID
	pending := scheduler.state.pending
	scheduler.schedulerMutex.Unlock()
	require.Equal(t, first.EventID(), activeID)
	require.NotNil(t, pending)

	scheduler.handleDeploymentCompleted(completionForActiveDeployment(scheduler, &events.DeploymentResult{
		Total: 1, Succeeded: 1, DurationMs: 10,
	}))

	got := countScheduledEvents(eventChan, 250*time.Millisecond)
	require.Len(t, got, 1, "all concurrent reconciles must coalesce into exactly one follow-up deployment")
	assert.NotEqual(t, first.EventID(), got[0].EventID())
	assert.Equal(t, pending.correlationID, got[0].CorrelationID())
	assert.Equal(t, "config", got[0].Config)

	scheduler.schedulerMutex.Lock()
	activeID = scheduler.state.activeDeploymentID
	pending = scheduler.state.pending
	scheduler.schedulerMutex.Unlock()
	require.Equal(t, got[0].EventID(), activeID)
	require.Nil(t, pending)

	scheduler.handleDeploymentCompleted(completionForActiveDeployment(scheduler, &events.DeploymentResult{
		Total: 1, Succeeded: 1, DurationMs: 10,
	}))
	scheduler.schedulerMutex.Lock()
	defer scheduler.schedulerMutex.Unlock()
	assert.False(t, scheduler.state.deployInFlight, "the final completion must leave the scheduler idle")
	assert.Empty(t, scheduler.state.activeDeploymentID)
}

// TestScheduler_LatestWinsCoalescing verifies that renders arriving while a
// deploy is in flight collapse to ONE follow-up deploy carrying the LAST config.
func TestScheduler_LatestWinsCoalescing(t *testing.T) {
	bus := testutil.NewTestBus()
	eventChan := bus.SubscribeTypes("coalesce-watcher", 50, events.EventTypeDeploymentScheduled)
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 0, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startLoopForTest(t, scheduler, ctx)

	scheduleExact(scheduler, ctx, "A", nil, "first", "corr-a")
	first := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, eventChan, testutil.LongTimeout)
	require.Equal(t, "A", first.Config)

	// The loop is parked in awaitCompletion; B and C overwrite the pending slot.
	scheduleExact(scheduler, ctx, "B", nil, "second", "corr-b")
	scheduleExact(scheduler, ctx, "C", nil, "third", "corr-c")
	scheduler.handleDeploymentCompleted(completionForActiveDeployment(scheduler, &events.DeploymentResult{
		Total: 1, Succeeded: 1, DurationMs: 10,
	}))

	got := countScheduledEvents(eventChan, 250*time.Millisecond)
	require.Len(t, got, 1, "two renders parked during one deploy must produce one follow-up deploy")
	assert.Equal(t, "C", got[0].Config,
		"latest-wins: the follow-up deploy must carry the newest config (C), never B")
}

// TestScheduler_LoopStopsOnContextCancel verifies runDeployLoop exits and closes
// loopDone when its context is cancelled — the join point Start() relies on for
// clean shutdown.
func TestScheduler_LoopStopsOnContextCancel(t *testing.T) {
	bus := testutil.NewTestBus()
	bus.Start()

	scheduler := newDeploymentScheduler(bus, testutil.NewTestLogger(), 100*time.Millisecond, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	startLoopForTest(t, scheduler, ctx)

	// Loop is parked waiting for pending work; cancelling must release it.
	cancel()

	select {
	case <-scheduler.loopDone:
		// Expected - loop exited and closed loopDone.
	case <-time.After(testutil.LongTimeout):
		t.Fatal("runDeployLoop did not exit (loopDone not closed) within timeout after context cancel")
	}
}
