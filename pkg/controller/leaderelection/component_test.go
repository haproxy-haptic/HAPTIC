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

package leaderelection

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/events"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	busevents "github.com/haproxy-haptic/HAPTIC/pkg/events"
	k8sleaderelection "github.com/haproxy-haptic/HAPTIC/pkg/k8s/leaderelection"
)

type cancelDuringLeaderReplayContext struct {
	context.Context
	checks atomic.Int32
}

func (c *cancelDuringLeaderReplayContext) Err() error {
	if c.checks.Add(1) > 1 {
		return context.Canceled
	}
	return nil
}

func TestNew_NilConfig(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	clientset := fake.NewClientset()

	callbacks := k8sleaderelection.Callbacks{}

	component, err := New(nil, clientset, bus, callbacks, nil, logger)

	require.Error(t, err)
	assert.Nil(t, component)
	assert.Contains(t, err.Error(), "config cannot be nil")
}

func TestNew_NilClientset(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}
	callbacks := k8sleaderelection.Callbacks{}

	component, err := New(config, nil, bus, callbacks, nil, logger)

	require.Error(t, err)
	assert.Nil(t, component)
	assert.Contains(t, err.Error(), "creating elector")
}

func TestNew_NilEventBus(t *testing.T) {
	clientset := fake.NewClientset()
	logger := testutil.NewTestLogger()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}
	callbacks := k8sleaderelection.Callbacks{}

	component, err := New(config, clientset, nil, callbacks, nil, logger)

	require.Error(t, err)
	assert.Nil(t, component)
	assert.Contains(t, err.Error(), "event bus cannot be nil")
}

func TestNew_NilLogger(t *testing.T) {
	bus := testutil.NewTestBus()
	clientset := fake.NewClientset()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}
	callbacks := k8sleaderelection.Callbacks{}

	component, err := New(config, clientset, bus, callbacks, nil, nil)

	require.NoError(t, err)
	require.NotNil(t, component)
	// Should use default logger
	assert.NotNil(t, component.logger)
}

func TestNew_ValidConfig(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	clientset := fake.NewClientset()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}
	callbacks := k8sleaderelection.Callbacks{}

	component, err := New(config, clientset, bus, callbacks, nil, logger)

	require.NoError(t, err)
	require.NotNil(t, component)
	assert.Equal(t, bus, component.eventBus)
	assert.Equal(t, logger, component.logger)
	assert.Equal(t, "test-pod", component.identity)
	assert.Equal(t, "test-lease", component.leaseName)
	assert.Equal(t, "test-ns", component.leaseNamespace)
	assert.NotNil(t, component.elector)
}

func TestNew_CallbackWrapping_OnStartedLeading(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	clientset := fake.NewClientset()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}

	callbackCalled := false
	callbacks := k8sleaderelection.Callbacks{
		OnStartedLeading: func(ctx context.Context) {
			callbackCalled = true
		},
	}

	// Subscribe before bus.Start()
	eventChan := bus.Subscribe("test-sub", 50)
	bus.Start()

	component, err := New(config, clientset, bus, callbacks, nil, logger)
	require.NoError(t, err)

	// Simulate OnStartedLeading callback by accessing the elector's internal callback
	// This is a workaround since we can't easily trigger leader election in unit tests
	// Instead, we verify that the component is correctly configured

	// The component stores the identity correctly for event publishing
	assert.Equal(t, "test-pod", component.identity)

	// Drain events if any
	select {
	case <-eventChan:
	default:
	}

	assert.False(t, callbackCalled) // Not called yet - would be called when elected
}

func TestOnStartedLeadingDoesNotReplayAfterAuthorityExpires(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	eventChan := bus.Subscribe("test-sub", 10)
	bus.Start()

	component := &Component{
		eventBus: bus,
		logger:   logger,
		identity: "test-pod",
	}
	callbacks := component.wrapCallbacks("test-pod", k8sleaderelection.Callbacks{})
	ctx := &cancelDuringLeaderReplayContext{Context: context.Background()}

	callbacks.OnStartedLeading(ctx)

	require.False(t, bus.StartContext(ctx))
	select {
	case event := <-eventChan:
		t.Fatalf("event from expired leader term was replayed: %#v", event)
	default:
	}
}

func TestNew_CallbackWrapping_OnStoppedLeading(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	clientset := fake.NewClientset()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}

	callbackCalled := false
	callbacks := k8sleaderelection.Callbacks{
		OnStoppedLeading: func() {
			callbackCalled = true
		},
	}

	_, err := New(config, clientset, bus, callbacks, nil, logger)
	require.NoError(t, err)

	assert.False(t, callbackCalled) // Not called yet - would be called when losing leadership
}

func TestNew_CallbackWrapping_OnNewLeader(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	clientset := fake.NewClientset()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}

	var observedLeader string
	callbacks := k8sleaderelection.Callbacks{
		OnNewLeader: func(identity string) {
			observedLeader = identity
		},
	}

	_, err := New(config, clientset, bus, callbacks, nil, logger)
	require.NoError(t, err)

	assert.Empty(t, observedLeader) // Not called yet - would be called when new leader observed
}

func TestNew_CallbackWrapping_NilCallbacks(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	clientset := fake.NewClientset()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}

	// All nil callbacks
	callbacks := k8sleaderelection.Callbacks{}

	component, err := New(config, clientset, bus, callbacks, nil, logger)

	// Should succeed even with nil callbacks
	require.NoError(t, err)
	require.NotNil(t, component)
}

func TestComponent_Run_PublishesLeaderElectionStartedEvent(t *testing.T) {
	bus, logger := testutil.NewTestBusAndLogger()
	clientset := fake.NewClientset()

	config := &k8sleaderelection.Config{
		Enabled:        true,
		Identity:       "test-pod",
		LeaseName:      "test-lease",
		LeaseNamespace: "test-ns",
		LeaseDuration:  15 * time.Second,
		RenewDeadline:  10 * time.Second,
		RetryPeriod:    2 * time.Second,
	}
	callbacks := k8sleaderelection.Callbacks{}

	// Subscribe before bus.Start()
	eventChan := bus.Subscribe("test-sub", 50)
	bus.Start()

	component, err := New(config, clientset, bus, callbacks, nil, logger)
	require.NoError(t, err)

	// Cancel context immediately to prevent Start() from blocking forever
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Start should publish LeaderElectionStartedEvent before trying to acquire lease
	go component.Start(ctx)

	// Wait for event
	timeout := time.After(1 * time.Second)
	for {
		select {
		case event := <-eventChan:
			if startedEvent, ok := event.(*events.LeaderElectionStartedEvent); ok {
				assert.Equal(t, "test-pod", startedEvent.Identity)
				assert.Equal(t, "test-lease", startedEvent.LeaseName)
				assert.Equal(t, "test-ns", startedEvent.LeaseNamespace)
				return
			}
		case <-timeout:
			t.Fatal("timeout waiting for LeaderElectionStartedEvent")
		}
	}
}

// electionEvents records what the component publishes.
type electionEvents struct {
	mu        sync.Mutex
	published []busevents.Event
}

func (r *electionEvents) all() []busevents.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]busevents.Event(nil), r.published...)
}

func eventsOf[T busevents.Event](published []busevents.Event) []T {
	var matching []T
	for _, event := range published {
		if typed, ok := event.(T); ok {
			matching = append(matching, typed)
		}
	}
	return matching
}

// runElection runs the component until stop ends its loop and returns every
// event it published; stop gets the loop's cancel and the recorded events.
func runElection(t *testing.T, clientset *fake.Clientset, stop func(context.CancelFunc, *electionEvents)) []busevents.Event {
	t.Helper()
	bus, logger := testutil.NewTestBusAndLogger()
	eventChan := bus.Subscribe("test-sub", 50)
	bus.Start()
	recorded := &electionEvents{}
	go func() {
		for event := range eventChan {
			recorded.mu.Lock()
			recorded.published = append(recorded.published, event)
			recorded.mu.Unlock()
		}
	}()
	component, err := New(&k8sleaderelection.Config{
		Enabled: true, Identity: "test-pod", LeaseName: "test-lease", LeaseNamespace: "test-ns",
		LeaseDuration: time.Second, RenewDeadline: 200 * time.Millisecond, RetryPeriod: 50 * time.Millisecond,
	}, clientset, bus, k8sleaderelection.Callbacks{}, nil, logger)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- component.Start(ctx) }()
	stop(cancel, recorded)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("the election loop did not stop")
	}
	time.Sleep(testutil.NoEventTimeout)
	return recorded.all()
}

// A replica that never led leaves the election without a leader.lost event:
// it would warn, and count as a leadership transition that never happened.
func TestComponent_FollowerLeavingTheElectionPublishesNoLostLeadership(t *testing.T) {
	clientset := fake.NewClientset()
	holder := "other-pod"
	now := metav1.NewMicroTime(time.Now())
	duration := int32(60)
	_, err := clientset.CoordinationV1().Leases("test-ns").Create(context.Background(), &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: "test-lease", Namespace: "test-ns"},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity: &holder, LeaseDurationSeconds: &duration, AcquireTime: &now, RenewTime: &now,
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	published := runElection(t, clientset, func(cancel context.CancelFunc, recorded *electionEvents) {
		require.Eventually(t, func() bool {
			observed := eventsOf[*events.NewLeaderObservedEvent](recorded.all())
			return len(observed) > 0 && observed[0].NewLeaderIdentity == "other-pod"
		}, 3*time.Second, 10*time.Millisecond)
		cancel()
	})
	assert.Empty(t, eventsOf[*events.LostLeadershipEvent](published))
}

func TestComponent_LeaderLosingTheLeasePublishesLostLeadership(t *testing.T) {
	clientset := fake.NewClientset()
	var rejectRenewal atomic.Bool
	clientset.PrependReactor("update", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if rejectRenewal.Load() {
			return true, nil, errors.New("lease renewal failed")
		}
		return false, nil, nil
	})

	published := runElection(t, clientset, func(_ context.CancelFunc, recorded *electionEvents) {
		require.Eventually(t, func() bool {
			return len(eventsOf[*events.BecameLeaderEvent](recorded.all())) > 0
		}, 3*time.Second, 10*time.Millisecond)
		rejectRenewal.Store(true)
	})
	lost := eventsOf[*events.LostLeadershipEvent](published)
	require.Len(t, lost, 1)
	assert.Equal(t, events.LeadershipLostReasonLeaseLost, lost[0].Reason)
}
