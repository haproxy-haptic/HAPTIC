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
	"bytes"
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func validConfig() *Config {
	return &Config{
		Enabled:         true,
		Identity:        "test-pod-1",
		LeaseName:       "test-lease",
		LeaseNamespace:  "default",
		LeaseDuration:   15 * time.Second,
		RenewDeadline:   10 * time.Second,
		RetryPeriod:     2 * time.Second,
		ReleaseOnCancel: true,
	}
}

func TestNew_Success(t *testing.T) {
	clientset := fake.NewClientset()
	callbacks := Callbacks{}

	elector, err := New(validConfig(), clientset, callbacks, nil)

	require.NoError(t, err)
	require.NotNil(t, elector)
}

func TestNew_NilConfig(t *testing.T) {
	clientset := fake.NewClientset()
	callbacks := Callbacks{}

	elector, err := New(nil, clientset, callbacks, nil)

	require.Error(t, err)
	assert.Nil(t, elector)
	assert.Contains(t, err.Error(), "config cannot be nil")
}

func TestNew_DisabledConfig(t *testing.T) {
	clientset := fake.NewClientset()
	callbacks := Callbacks{}
	config := validConfig()
	config.Enabled = false

	elector, err := New(config, clientset, callbacks, nil)

	require.Error(t, err)
	assert.Nil(t, elector)
	assert.Contains(t, err.Error(), "leader election is not enabled")
}

func TestNew_EmptyIdentity(t *testing.T) {
	clientset := fake.NewClientset()
	callbacks := Callbacks{}
	config := validConfig()
	config.Identity = ""

	elector, err := New(config, clientset, callbacks, nil)

	require.Error(t, err)
	assert.Nil(t, elector)
	assert.Contains(t, err.Error(), "identity cannot be empty")
}

func TestNew_EmptyLeaseName(t *testing.T) {
	clientset := fake.NewClientset()
	callbacks := Callbacks{}
	config := validConfig()
	config.LeaseName = ""

	elector, err := New(config, clientset, callbacks, nil)

	require.Error(t, err)
	assert.Nil(t, elector)
	assert.Contains(t, err.Error(), "lease name cannot be empty")
}

func TestNew_EmptyLeaseNamespace(t *testing.T) {
	clientset := fake.NewClientset()
	callbacks := Callbacks{}
	config := validConfig()
	config.LeaseNamespace = ""

	elector, err := New(config, clientset, callbacks, nil)

	require.Error(t, err)
	assert.Nil(t, elector)
	assert.Contains(t, err.Error(), "lease namespace cannot be empty")
}

func TestNew_NilClientset(t *testing.T) {
	callbacks := Callbacks{}

	elector, err := New(validConfig(), nil, callbacks, nil)

	require.Error(t, err)
	assert.Nil(t, elector)
	assert.Contains(t, err.Error(), "clientset cannot be nil")
}

func TestNew_InvalidDurations(t *testing.T) {
	tests := []struct {
		name      string
		configure func(*Config)
		want      string
	}{
		{
			name: "lease duration",
			configure: func(cfg *Config) {
				cfg.LeaseDuration = 0
			},
			want: "lease duration must be greater than zero",
		},
		{
			name: "renew deadline",
			configure: func(cfg *Config) {
				cfg.RenewDeadline = 0
			},
			want: "renew deadline must be greater than zero",
		},
		{
			name: "retry period",
			configure: func(cfg *Config) {
				cfg.RetryPeriod = 0
			},
			want: "retry period must be greater than zero",
		},
		{
			name: "lease and renew order",
			configure: func(cfg *Config) {
				cfg.LeaseDuration = cfg.RenewDeadline
			},
			want: "lease duration must be greater than renew deadline",
		},
		{
			name: "retry jitter",
			configure: func(cfg *Config) {
				cfg.RenewDeadline = 2 * time.Second
				cfg.RetryPeriod = 2 * time.Second
			},
			want: "renew deadline must be greater than retry period with jitter",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := validConfig()
			test.configure(cfg)
			elector, err := New(cfg, fake.NewClientset(), Callbacks{}, nil)
			require.ErrorContains(t, err, test.want)
			assert.Nil(t, elector)
		})
	}
}

func TestNew_NilLogger(t *testing.T) {
	clientset := fake.NewClientset()
	callbacks := Callbacks{}

	// Nil logger should be accepted (uses default)
	elector, err := New(validConfig(), clientset, callbacks, nil)

	require.NoError(t, err)
	require.NotNil(t, elector)
}

func TestNew_WithCustomLogger(t *testing.T) {
	clientset := fake.NewClientset()
	callbacks := Callbacks{}
	logger := slog.Default()

	elector, err := New(validConfig(), clientset, callbacks, logger)

	require.NoError(t, err)
	require.NotNil(t, elector)
}

func TestElector_Start_BecomesLeader(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}

	clientset := fake.NewClientset()

	var startedLeading atomic.Bool
	var newLeaderIdentity atomic.Value
	newLeaderIdentity.Store("")

	callbacks := Callbacks{
		OnStartedLeading: func(_ context.Context) {
			startedLeading.Store(true)
		},
		OnNewLeader: func(identity string) {
			newLeaderIdentity.Store(identity)
		},
	}

	config := &Config{
		Enabled:         true,
		Identity:        "test-pod-1",
		LeaseName:       "test-lease",
		LeaseNamespace:  "default",
		LeaseDuration:   5 * time.Second,
		RenewDeadline:   3 * time.Second,
		RetryPeriod:     1 * time.Second,
		ReleaseOnCancel: true,
	}

	elector, err := New(config, clientset, callbacks, nil)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Start elector in goroutine
	errChan := make(chan error, 1)
	go func() {
		errChan <- elector.Start(ctx)
	}()

	// Wait for leader election to complete
	deadline := time.After(8 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-deadline:
			t.Fatal("timeout waiting for leader election")
		case <-ticker.C:
			if startedLeading.Load() {
				// Verify state
				assert.Equal(t, "test-pod-1", newLeaderIdentity.Load())
				cancel()
				return
			}
		}
	}
}

func TestElector_Start_ContextCancellation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}

	clientset := fake.NewClientset()
	callbacks := Callbacks{}

	config := &Config{
		Enabled:         true,
		Identity:        "test-pod-1",
		LeaseName:       "cancel-test-lease",
		LeaseNamespace:  "default",
		LeaseDuration:   5 * time.Second,
		RenewDeadline:   3 * time.Second,
		RetryPeriod:     1 * time.Second,
		ReleaseOnCancel: true,
	}

	elector, err := New(config, clientset, callbacks, nil)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())

	errChan := make(chan error, 1)
	go func() {
		errChan <- elector.Start(ctx)
	}()

	// Wait until the elector has actually started leading (it writes the
	// Lease) before cancelling, so we exercise the cancel-while-leading path.
	// With a fake client, election completes in milliseconds.
	require.Eventually(t, func() bool {
		l, err := clientset.CoordinationV1().Leases("default").Get(
			context.Background(), "cancel-test-lease", metav1.GetOptions{})
		return err == nil && l.Spec.HolderIdentity != nil
	}, 3*time.Second, 20*time.Millisecond)

	// Cancel context
	cancel()

	// Should exit cleanly
	select {
	case err := <-errChan:
		assert.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting for elector to stop")
	}
}

func TestElector_Start_OnStoppedLeadingCalled(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}

	clientset := fake.NewClientset()

	var startedLeading atomic.Bool
	var stoppedLeading atomic.Bool

	callbacks := Callbacks{
		OnStartedLeading: func(_ context.Context) {
			startedLeading.Store(true)
		},
		OnStoppedLeading: func() {
			stoppedLeading.Store(true)
		},
	}

	config := &Config{
		Enabled:         true,
		Identity:        "test-pod-stop",
		LeaseName:       "stopped-test-lease",
		LeaseNamespace:  "default",
		LeaseDuration:   5 * time.Second,
		RenewDeadline:   3 * time.Second,
		RetryPeriod:     1 * time.Second,
		ReleaseOnCancel: true,
	}

	elector, err := New(config, clientset, callbacks, nil)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())

	errChan := make(chan error, 1)
	go func() {
		errChan <- elector.Start(ctx)
	}()

	// Wait to become leader
	deadline := time.After(8 * time.Second)
	ticker := time.NewTicker(100 * time.Millisecond)

	for {
		select {
		case <-deadline:
			ticker.Stop()
			cancel()
			t.Fatal("timeout waiting for leader election")
		case <-ticker.C:
			if startedLeading.Load() {
				ticker.Stop()
				// Cancel to trigger stopped leading
				cancel()

				// Wait for stopped leading callback
				select {
				case <-errChan:
					// Check if callback was called
					assert.True(t, stoppedLeading.Load(), "OnStoppedLeading should be called")
					return
				case <-time.After(5 * time.Second):
					t.Fatal("timeout waiting for elector to stop")
				}
			}
		}
	}
}

func TestElector_Callbacks_NilCallbacksHandledGracefully(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}

	clientset := fake.NewClientset()

	// All nil callbacks
	callbacks := Callbacks{
		OnStartedLeading: nil,
		OnStoppedLeading: nil,
		OnNewLeader:      nil,
	}

	config := &Config{
		Enabled:         true,
		Identity:        "test-pod-nil",
		LeaseName:       "nil-callback-lease",
		LeaseNamespace:  "default",
		LeaseDuration:   5 * time.Second,
		RenewDeadline:   3 * time.Second,
		RetryPeriod:     1 * time.Second,
		ReleaseOnCancel: true,
	}

	elector, err := New(config, clientset, callbacks, nil)
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()

	// Start should not panic with nil callbacks
	errChan := make(chan error, 1)
	go func() {
		errChan <- elector.Start(ctx)
	}()

	// Should become leader without panicking — observe via the Lease resource
	// the elector writes (no callbacks were provided to signal on). With a fake
	// client, election completes in milliseconds, so poll rather than sleep.
	var holder string
	require.Eventually(t, func() bool {
		l, err := clientset.CoordinationV1().Leases("default").Get(
			context.Background(), "nil-callback-lease", metav1.GetOptions{})
		if err != nil || l.Spec.HolderIdentity == nil {
			return false
		}
		holder = *l.Spec.HolderIdentity
		return true
	}, 3*time.Second, 20*time.Millisecond)
	assert.Equal(t, "test-pod-nil", holder)
}

func TestNew_AllConfigFieldsUsed(t *testing.T) {
	clientset := fake.NewClientset()

	config := &Config{
		Enabled:         true,
		Identity:        "pod-123",
		LeaseName:       "my-lease",
		LeaseNamespace:  "kube-system",
		LeaseDuration:   30 * time.Second,
		RenewDeadline:   20 * time.Second,
		RetryPeriod:     5 * time.Second,
		ReleaseOnCancel: false,
	}

	callbacks := Callbacks{
		OnStartedLeading: func(_ context.Context) {},
		OnStoppedLeading: func() {},
		OnNewLeader:      func(_ string) {},
	}

	elector, err := New(config, clientset, callbacks, nil)

	require.NoError(t, err)
	require.NotNil(t, elector)
}

// leaseHolder returns the Lease's holder, or "" while it is vacant or absent.
func leaseHolder(t *testing.T, clientset kubernetes.Interface) string {
	t.Helper()
	l, err := clientset.CoordinationV1().Leases("default").Get(context.Background(), "keep-lease", metav1.GetOptions{})
	if err != nil || l.Spec.HolderIdentity == nil {
		return ""
	}
	return *l.Spec.HolderIdentity
}

func keepLeaseTestConfig() *Config {
	return &Config{
		Enabled: true, Identity: "test-pod-keep", LeaseName: "keep-lease", LeaseNamespace: "default",
		LeaseDuration: 5 * time.Second, RenewDeadline: 3 * time.Second, RetryPeriod: 1 * time.Second,
		ReleaseOnCancel: true,
	}
}

// startLeadingElector runs an elector until it holds the test Lease and
// returns a stop that waits for the loop to end.
func startLeadingElector(t *testing.T, clientset *fake.Clientset, callbacks Callbacks) (elector *Elector, stop func()) {
	t.Helper()
	elector, err := New(keepLeaseTestConfig(), clientset, callbacks, nil)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	errChan := make(chan error, 1)
	go func() { errChan <- elector.Start(ctx) }()
	stop = func() {
		cancel()
		select {
		case err := <-errChan:
			require.NoError(t, err)
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for elector to stop")
		}
	}
	require.Eventually(t, func() bool {
		return leaseHolder(t, clientset) == "test-pod-keep"
	}, 3*time.Second, 20*time.Millisecond)
	return elector, stop
}

// A stop releases the Lease, so another replica can take over at once.
func TestElector_StopReleasesTheLease(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}
	clientset := fake.NewClientset()
	_, stop := startLeadingElector(t, clientset, Callbacks{})
	stop()
	assert.Empty(t, leaseHolder(t, clientset))
}

// A stop after KeepLeaseOnStop leaves the Lease held, so a successor elector
// with the same identity resumes leadership on its first acquire: the
// controller hands leadership from one iteration to the next on the same pod
// without any replica ever seeing a vacancy.
func TestElector_KeepLeaseOnStopLetsASuccessorResume(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}
	clientset := fake.NewClientset()
	elector, stop := startLeadingElector(t, clientset, Callbacks{})
	elector.KeepLeaseOnStop()
	stop()
	assert.Equal(t, "test-pod-keep", leaseHolder(t, clientset))

	resumed := make(chan struct{})
	_, stopSuccessor := startLeadingElector(t, clientset, Callbacks{
		OnStartedLeading: func(context.Context) { close(resumed) },
	})
	defer stopSuccessor()
	select {
	case <-resumed:
	case <-time.After(3 * time.Second):
		t.Fatal("the successor did not resume the kept Lease")
	}
	assert.Equal(t, "test-pod-keep", leaseHolder(t, clientset))
}

type electorStopCase struct {
	name      string
	loseLease bool
	keepLease bool
	cause     error
	want      string
}

func TestElectorLogsExpectedShutdownAtInfo(t *testing.T) {
	for _, tc := range []electorStopCase{
		{name: "shutdown", cause: context.Canceled, want: "level=INFO msg=\"Stopped leading\""},
		{name: "handover", keepLease: true, cause: context.Canceled, want: "level=INFO msg=\"Stopped leading\""},
		{name: "lease loss", loseLease: true, want: "level=WARN msg=\"Stopped leading\""},
		{name: "failure", cause: errors.New("failed election attempt"), want: "level=WARN msg=\"Stopped leading\""},
		{name: "deadline", cause: context.DeadlineExceeded, want: "level=WARN msg=\"Stopped leading\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkElectorStopLog(t, tc)
		})
	}
}

func checkElectorStopLog(t *testing.T, tc electorStopCase) {
	t.Helper()
	clientset := fake.NewClientset()
	var rejectRenewal atomic.Bool
	clientset.PrependReactor("update", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if rejectRenewal.Load() {
			return true, nil, errors.New("lease renewal failed")
		}
		return false, nil, nil
	})
	cfg := validConfig()
	cfg.LeaseDuration = time.Second
	cfg.RenewDeadline = 200 * time.Millisecond
	cfg.RetryPeriod = 50 * time.Millisecond
	var output bytes.Buffer
	started := make(chan struct{})
	elector, err := New(cfg, clientset, Callbacks{
		OnStartedLeading: func(context.Context) { close(started) },
	}, slog.New(slog.NewTextHandler(&output, nil)))
	require.NoError(t, err)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	done := make(chan error, 1)
	go func() { done <- elector.Start(ctx) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("elector did not become leader")
	}
	if tc.keepLease {
		elector.KeepLeaseOnStop()
	}
	if tc.loseLease {
		rejectRenewal.Store(true)
	} else {
		cancel(tc.cause)
	}
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("elector did not stop")
	}
	assert.Contains(t, output.String(), tc.want)
	if tc.loseLease {
		require.NoError(t, ctx.Err())
	}
}

// A successor stopped before its first acquire still releases the Lease it was
// handed, so a shutdown during a hand-over leaves no vacancy until expiry (#249).
func TestElector_SuccessorStoppedBeforeAcquireReleasesTheKeptLease(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}
	clientset := fake.NewClientset()
	elector, stop := startLeadingElector(t, clientset, Callbacks{})
	elector.KeepLeaseOnStop()
	stop()
	require.Equal(t, "test-pod-keep", leaseHolder(t, clientset))

	successor, err := New(keepLeaseTestConfig(), clientset, Callbacks{}, nil)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, successor.Start(ctx))
	assert.Empty(t, leaseHolder(t, clientset))
}

// A stop that never acquired leaves another replica's Lease alone.
func TestElector_StopBeforeAcquireLeavesAnotherHolder(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}
	clientset := fake.NewClientset()
	_, stop := startLeadingElector(t, clientset, Callbacks{})
	defer stop()

	other := keepLeaseTestConfig()
	other.Identity = "other-pod"
	elector, err := New(other, clientset, Callbacks{}, nil)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, elector.Start(ctx))
	assert.Equal(t, "test-pod-keep", leaseHolder(t, clientset))
}

// A conflicting write, such as a cancelled renew landing first, re-reads and
// still releases.
func TestElector_ReleaseRetriesAConflict(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}
	clientset := fake.NewClientset()
	elector, stop := startLeadingElector(t, clientset, Callbacks{})
	elector.KeepLeaseOnStop()
	stop()

	var conflicts atomic.Int32
	clientset.PrependReactor("update", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if conflicts.Add(1) > 2 {
			return false, nil, nil
		}
		return true, nil, apierrors.NewConflict(schema.GroupResource{Group: "coordination.k8s.io", Resource: "leases"}, "keep-lease", nil)
	})
	elector.ReleaseLease()
	assert.Empty(t, leaseHolder(t, clientset))
	assert.Equal(t, int32(3), conflicts.Load())
}

// ReleaseLease vacates a kept Lease that no successor elector will resume.
func TestElector_ReleaseLeaseVacatesAKeptLease(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}
	clientset := fake.NewClientset()
	elector, stop := startLeadingElector(t, clientset, Callbacks{})
	elector.KeepLeaseOnStop()
	stop()
	require.Equal(t, "test-pod-keep", leaseHolder(t, clientset))

	elector.ReleaseLease()
	assert.Empty(t, leaseHolder(t, clientset))
}

func TestElector_ReleaseLeaseLeavesAnotherHolder(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}
	clientset := fake.NewClientset()
	_, stop := startLeadingElector(t, clientset, Callbacks{})
	defer stop()

	other := keepLeaseTestConfig()
	other.Identity = "other-pod"
	elector, err := New(other, clientset, Callbacks{}, nil)
	require.NoError(t, err)
	elector.ReleaseLease()
	assert.Equal(t, "test-pod-keep", leaseHolder(t, clientset))
}

// holdLeaseFor writes the test Lease as held by another replica, renewed now.
func holdLeaseFor(t *testing.T, clientset kubernetes.Interface, holder string) {
	t.Helper()
	now := metav1.NewMicroTime(time.Now())
	duration := int32(60)
	_, err := clientset.CoordinationV1().Leases("default").Create(context.Background(), &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: "keep-lease", Namespace: "default"},
		Spec: coordinationv1.LeaseSpec{
			HolderIdentity: &holder, LeaseDurationSeconds: &duration, AcquireTime: &now, RenewTime: &now,
		},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
}

// client-go runs OnStoppedLeading whenever its loop ends, also on a replica
// that never acquired the Lease. A follower leaving the election (shutdown,
// or a config reinitialization handing over to the successor iteration) has
// no term to end, so it must neither run the callback nor warn.
func TestElector_FollowerLeavingTheElectionDoesNotStopLeading(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping leader election test in short mode")
	}
	for _, cause := range []error{context.Canceled, errors.New("successor iteration")} {
		t.Run(cause.Error(), func(t *testing.T) {
			clientset := fake.NewClientset()
			holdLeaseFor(t, clientset, "other-pod")
			var output bytes.Buffer
			var stopped atomic.Bool
			observed := make(chan string, 4)
			elector, err := New(keepLeaseTestConfig(), clientset, Callbacks{
				OnStoppedLeading: func() { stopped.Store(true) },
				OnNewLeader:      func(identity string) { observed <- identity },
			}, slog.New(slog.NewTextHandler(&output, nil)))
			require.NoError(t, err)
			ctx, cancel := context.WithCancelCause(t.Context())
			done := make(chan error, 1)
			go func() { done <- elector.Start(ctx) }()
			select {
			case identity := <-observed:
				require.Equal(t, "other-pod", identity)
			case <-time.After(3 * time.Second):
				t.Fatal("the follower never observed the leader")
			}
			cancel(cause)
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("elector did not stop")
			}
			assert.False(t, stopped.Load(), "OnStoppedLeading ran on a replica that never led")
			assert.NotContains(t, output.String(), "level=WARN")
			assert.NotContains(t, output.String(), "Stopped leading")
			assert.Equal(t, "other-pod", leaseHolder(t, clientset))
		})
	}
}

// A leader whose renewal fails still ends its term through OnStoppedLeading.
func TestElector_LeaderLosingTheLeaseStopsLeading(t *testing.T) {
	clientset := fake.NewClientset()
	var rejectRenewal atomic.Bool
	clientset.PrependReactor("update", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if rejectRenewal.Load() {
			return true, nil, errors.New("lease renewal failed")
		}
		return false, nil, nil
	})
	cfg := validConfig()
	cfg.LeaseDuration = time.Second
	cfg.RenewDeadline = 200 * time.Millisecond
	cfg.RetryPeriod = 50 * time.Millisecond
	started := make(chan struct{})
	var stopped atomic.Bool
	elector, err := New(cfg, clientset, Callbacks{
		OnStartedLeading: func(context.Context) { close(started) },
		OnStoppedLeading: func() { stopped.Store(true) },
	}, nil)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- elector.Start(t.Context()) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("elector did not become leader")
	}
	rejectRenewal.Store(true)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("elector did not stop")
	}
	assert.True(t, stopped.Load(), "a lost lease must end the term")
}
