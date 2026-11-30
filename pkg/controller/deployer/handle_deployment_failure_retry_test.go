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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/events"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	busevents "github.com/haproxy-haptic/HAPTIC/pkg/events"
)

// fullFailure builds a DeploymentCompletedEvent for a fully-failed deploy of the
// given content checksum: both HAProxy pods failed (Total=2, Succeeded=0), the
// case that arms the fast retry.
func fullFailure(checksum string) *events.DeploymentCompletedEvent {
	result, err := events.NewDeploymentResultWithOccurrence(
		mustTestOccurrence("validated-config", "test-plan:"+checksum, nil),
	)
	if err != nil {
		panic(err)
	}
	result.Total = 2
	result.Failed = 2
	event, err := events.NewDeploymentCompletedEventWithCycle(result)
	if err != nil {
		panic(err)
	}
	return event
}

func activeFullFailure(s *DeploymentScheduler, checksum string) *events.DeploymentCompletedEvent {
	return completionForActiveDeployment(s, &events.DeploymentResult{
		Total:           2,
		Failed:          2,
		ContentChecksum: checksum,
	})
}

// newFailureRetryScheduler builds a running scheduler (deploy loop started) with
// a DeploymentScheduledEvent subscription and the last-validated cache primed so
// the fast-retry timer's rescheduleLastValidated has a render + endpoints to
// re-dispatch. parsedConfig is left nil, so every (re)dispatch classifies
// structural and publishes a DeploymentScheduledEvent (the runtime-raw lane
// never publishes one — that would make the events unobservable).
func newFailureRetryScheduler(t *testing.T, minInterval time.Duration, checksum string) (
	s *DeploymentScheduler,
	scheduledCh <-chan busevents.Event,
	cancel context.CancelFunc,
) {
	t.Helper()
	bus := testutil.NewTestBus()
	scheduledCh = bus.SubscribeTypes("retry-watcher", 50, events.EventTypeDeploymentScheduled)
	bus.Start()

	s = newDeploymentScheduler(bus, testutil.NewTestLogger(), minInterval, 30*time.Second)

	// Prime the last-validated cache directly (no ValidationCompleted dispatch),
	// so the FIRST published DeploymentScheduledEvent is a fast retry.
	primeValidated(s, "validated-config", checksum, "test-plan:"+checksum)
	s.mu.Lock()
	s.currentEndpoints = oneEndpoint()
	s.mu.Unlock()

	ctx, c := context.WithCancel(context.Background())
	startLoopForTest(t, s, ctx)

	return s, scheduledCh, c
}

// TestDeployFailureRetry_ReschedulesAfterFullFailure is the repro. A retryable
// per-pod deploy failure (e.g. a transient DPA transaction-version conflict) is
// otherwise only re-driven by the 60s DriftPreventionMonitor backstop, so the
// first retry of a transiently-failed deploy can wait up to a full minute — and a
// Gateway can sit Programmed!=True for that long.
//
// The test feeds one ValidationCompleted (exactly one DeploymentScheduledEvent),
// then a FULLY-failed DeploymentCompleted, and keeps the cluster quiescent (no
// further events). PRE-FIX no second dispatch arrives (the stall). POST-FIX the
// fast-retry timer re-dispatches the SAME last-validated render within the first
// backoff window.
func TestDeployFailureRetry_ReschedulesAfterFullFailure(t *testing.T) {
	const checksum = "checksum-of-the-failing-render"

	bus := testutil.NewTestBus()
	scheduledCh := bus.SubscribeTypes("retry-watcher", 50, events.EventTypeDeploymentScheduled)
	bus.Start()

	// Small interval → short first backoff (base<<0 == interval) so the fast
	// retry lands in tens of ms; still far under the 60s drift backstop the
	// pre-fix code relies on.
	const interval = 20 * time.Millisecond
	s := newDeploymentScheduler(bus, testutil.NewTestLogger(), interval, 30*time.Second)

	// Prime the render cache + endpoints so the dispatch schedules a deploy.
	primeRendered(s, "validated-config", checksum, "test-plan:"+checksum)
	s.mu.Lock()
	s.currentEndpoints = oneEndpoint()
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startLoopForTest(t, s, ctx)

	// One dispatch → exactly one DeploymentScheduledEvent.
	s.dispatchRender(ctx, "corr-retry", true, "config_validation")
	sd1 := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, scheduledCh, testutil.LongTimeout)
	require.Equal(t, "config_validation", sd1.Reason)
	firstOccurrence, err := sd1.RenderOccurrence()
	require.NoError(t, err)
	testutil.AssertNoEvent[*events.DeploymentScheduledEvent](t, scheduledCh, 100*time.Millisecond)

	// The deploy comes back FULLY failed; the cluster stays quiescent (we publish
	// nothing else). Pre-fix only the 60s drift backstop re-drives this, so no
	// second dispatch arrives.
	start := time.Now()
	s.handleDeploymentCompleted(completionForActiveDeployment(s, &events.DeploymentResult{
		Total: 2, Succeeded: 0, Failed: 2, ContentChecksum: checksum,
	}))

	sd2 := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, scheduledCh, testutil.LongTimeout)
	assert.Equal(t, "deploy_failure_retry", sd2.Reason,
		"a fully-failed deploy must self-reschedule via the fast-retry path")
	secondOccurrence, err := sd2.RenderOccurrence()
	require.NoError(t, err)
	assert.True(t, sameOccurrence(firstOccurrence, secondOccurrence))
	assert.Less(t, time.Since(start), 500*time.Millisecond,
		"the retry must fire on the fast backoff (tens of ms), not the 60s drift backstop")
}

// A superseded deploy's replacement is already queued by pod discovery, so its
// abandoned pods must not arm a second, redundant dispatch.
func TestDeployFailureRetry_SupersededDeployArmsNoRetry(t *testing.T) {
	const checksum = "superseded-render"
	s, scheduledCh, cancel := newFailureRetryScheduler(t, 5*time.Millisecond, checksum)
	defer cancel()

	s.handleDeploymentCompleted(completionForActiveDeployment(s, &events.DeploymentResult{
		Total: 3, Succeeded: 2, Failed: 1, Superseded: true, ContentChecksum: checksum,
	}))
	testutil.AssertNoEvent[*events.DeploymentScheduledEvent](t, scheduledCh, 200*time.Millisecond)
}

// TestDeployFailureRetry_StopsAfterMaxRetries pins the cap: repeated identical
// failing completions reschedule at most maxDeployFailureRetries times, then hand
// off to the 60s drift backstop — a permanently-wedged deploy must not spin.
func TestDeployFailureRetry_StopsAfterMaxRetries(t *testing.T) {
	const checksum = "wedged-render"
	const interval = 5 * time.Millisecond
	s, scheduledCh, cancel := newFailureRetryScheduler(t, interval, checksum)
	defer cancel()

	// Each identical failing completion triggers exactly one reschedule, up to the
	// cap. Pace on the observable reschedule event so the test is
	// scheduling-independent.
	for i := 1; i <= maxDeployFailureRetries; i++ {
		s.handleDeploymentCompleted(activeFullFailure(s, checksum))
		sd := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, scheduledCh, testutil.LongTimeout)
		require.Equalf(t, "deploy_failure_retry", sd.Reason, "reschedule %d", i)
	}

	// The budget for this checksum is now spent: a further identical failure must
	// NOT reschedule (no hot loop) — the drift backstop takes over.
	s.handleDeploymentCompleted(activeFullFailure(s, checksum))
	testutil.AssertNoEvent[*events.DeploymentScheduledEvent](t, scheduledCh, 200*time.Millisecond)
}

// TestDeployFailureRetry_NewPlanResetsBudget pins that a NEW exact render earns
// a fresh fast-retry budget after an earlier
// render's budget was exhausted — self-heal resumes for the new content.
func TestDeployFailureRetry_NewPlanResetsBudget(t *testing.T) {
	const checksumA = "wedged-render-A"
	const interval = 5 * time.Millisecond
	s, scheduledCh, cancel := newFailureRetryScheduler(t, interval, checksumA)
	defer cancel()

	// Exhaust the budget for checksum A.
	for i := 1; i <= maxDeployFailureRetries; i++ {
		s.handleDeploymentCompleted(activeFullFailure(s, checksumA))
		testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, scheduledCh, testutil.LongTimeout)
	}
	// Confirm exhaustion: a further A failure does not reschedule.
	s.handleDeploymentCompleted(activeFullFailure(s, checksumA))
	testutil.AssertNoEvent[*events.DeploymentScheduledEvent](t, scheduledCh, 200*time.Millisecond)

	// A NEW exact render resets the budget → reschedules resume. The checksum
	// is only diagnostic and cannot decide retry identity.
	freshOccurrence := primeValidated(s, "fresh-config-B", "fresh-render-B", "fresh-plan-B")
	s.mu.Lock()
	s.currentEndpoints = oneEndpoint()
	s.mu.Unlock()
	s.schedulerMutex.Lock()
	s.state.activeOccurrence = freshOccurrence
	s.state.activeDeploymentID = "fresh-deployment-B"
	s.state.deployInFlight = true
	s.schedulerMutex.Unlock()
	s.handleDeploymentCompleted(activeFullFailure(s, "fresh-render-B"))
	sd := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, scheduledCh, testutil.LongTimeout)
	assert.Equal(t, "deploy_failure_retry", sd.Reason,
		"a new render's checksum must reset the fast-retry budget and resume rescheduling")
}

// TestDeployFailureRetry_SuccessCancelsPendingRetry pins that a fully-successful
// completion cancels an armed fast-retry timer — a stale retry from an earlier
// failure must not fire once the config has converged.
func TestDeployFailureRetry_SuccessCancelsPendingRetry(t *testing.T) {
	const checksum = "transiently-failing-render"
	// Larger interval → larger first backoff (100ms), giving a window to cancel
	// before the timer fires.
	const interval = 100 * time.Millisecond
	s, scheduledCh, cancel := newFailureRetryScheduler(t, interval, checksum)
	defer cancel()

	// A failing completion arms the retry timer (backoff == interval == 100ms).
	s.handleDeploymentCompleted(activeFullFailure(s, checksum))

	// Before it fires, a fully-successful completion must cancel it.
	s.handleDeploymentCompleted(completionForActiveDeployment(s, &events.DeploymentResult{
		Total: 2, Succeeded: 2, Failed: 0, ContentChecksum: checksum,
	}))

	// The cancelled timer must never re-dispatch (wait comfortably past the 100ms
	// backoff it would otherwise have fired at).
	testutil.AssertNoEvent[*events.DeploymentScheduledEvent](t, scheduledCh, 400*time.Millisecond)
}

// TestDeployFailureRetry_PartialFailureAlsoReschedules pins that a PARTIAL failure
// (one pod took the config, one didn't — Succeeded>0 && Failed>0) also arms the
// fast retry, so the un-converged pod is re-driven. The retry gates on Failed>0,
// independent of Succeeded; statusapplier separately keeps the "deployed" status
// for the succeeded instance (see statusapplier's partial-success test).
func TestDeployFailureRetry_PartialFailureAlsoReschedules(t *testing.T) {
	const checksum = "partially-failing-render"
	const interval = 5 * time.Millisecond
	s, scheduledCh, cancel := newFailureRetryScheduler(t, interval, checksum)
	defer cancel()

	s.handleDeploymentCompleted(completionForActiveDeployment(s, &events.DeploymentResult{
		Total: 2, Succeeded: 1, Failed: 1, ContentChecksum: checksum,
	}))

	sd := testutil.WaitForEvent[*events.DeploymentScheduledEvent](t, scheduledCh, testutil.LongTimeout)
	assert.Equal(t, "deploy_failure_retry", sd.Reason,
		"a partial failure (Failed>0) must arm the fast retry to re-drive the un-converged pods")
}

func TestStopFailureRetriesJoinsRunningCallback(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	s := newDeploymentScheduler(bus, logger, time.Millisecond, time.Second)
	s.ctx = context.Background()

	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()

	s.scheduleFailureRetry(fullFailure("checksum"))
	require.Eventually(t, func() bool {
		s.schedulerMutex.Lock()
		defer s.schedulerMutex.Unlock()
		return s.retryTimer == nil
	}, testutil.LongTimeout, time.Millisecond)

	stopped := make(chan struct{})
	go func() {
		s.stopFailureRetries()
		close(stopped)
	}()
	require.Eventually(t, func() bool {
		s.schedulerMutex.Lock()
		defer s.schedulerMutex.Unlock()
		return s.retryStopped
	}, testutil.LongTimeout, time.Millisecond)
	select {
	case <-stopped:
		t.Fatal("stop returned while retry callback was running")
	default:
	}

	s.mu.Unlock()
	locked = false
	select {
	case <-stopped:
	case <-time.After(testutil.LongTimeout):
		t.Fatal("stop did not join retry callback")
	}
}

func TestDeployFailureRetry_NewerWorkRejectsRunningCallback(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	s := newDeploymentScheduler(bus, logger, time.Millisecond, time.Second)
	s.ctx = context.Background()
	primeValidated(s, "retry-A", "checksum-A", "plan-A")

	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()

	s.scheduleFailureRetry(fullFailure("checksum-A"))
	require.Eventually(t, func() bool {
		s.schedulerMutex.Lock()
		defer s.schedulerMutex.Unlock()
		return s.retryTimer == nil
	}, testutil.LongTimeout, time.Millisecond)

	scheduleExact(s, context.Background(), "newer-B", oneEndpoint(), "config_validation", "correlation-B")
	s.mu.Unlock()
	locked = false
	waitForRetryCallbacks(t, s)

	s.schedulerMutex.Lock()
	defer s.schedulerMutex.Unlock()
	require.NotNil(t, s.state.pending)
	identity, err := inspectOccurrence(s.state.pending.occurrence)
	require.NoError(t, err)
	assert.Equal(t, "newer-B", identity.config)
}

func TestDeployFailureRetry_CancelAfterCallbackStartsDoesNotPublish(t *testing.T) {
	bus := testutil.NewTestBus()
	scheduledCh := bus.SubscribeTypes("cancelled-retry-watcher", 1, events.EventTypeDeploymentScheduled)
	bus.Start()

	s := newDeploymentScheduler(bus, testutil.NewTestLogger(), time.Millisecond, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	startLoopForTest(t, s, ctx)
	primeValidated(s, "retry-A", "checksum-A", "plan-A")

	s.mu.Lock()
	locked := true
	defer func() {
		if locked {
			s.mu.Unlock()
		}
	}()

	s.scheduleFailureRetry(fullFailure("checksum-A"))
	require.Eventually(t, func() bool {
		s.schedulerMutex.Lock()
		defer s.schedulerMutex.Unlock()
		return s.retryTimer == nil
	}, testutil.LongTimeout, time.Millisecond)

	s.cancelFailureRetry()
	s.mu.Unlock()
	locked = false
	waitForRetryCallbacks(t, s)
	testutil.AssertNoEvent[*events.DeploymentScheduledEvent](t, scheduledCh, 50*time.Millisecond)
}

func waitForRetryCallbacks(t *testing.T, s *DeploymentScheduler) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		s.retryCallbacks.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(testutil.LongTimeout):
		t.Fatal("retry callback did not finish")
	}
}
