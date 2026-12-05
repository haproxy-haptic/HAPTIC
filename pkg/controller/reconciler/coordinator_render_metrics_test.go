// Copyright 2026 Philipp Hossner
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/events"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/metrics"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/pipeline"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	"github.com/haproxy-haptic/HAPTIC/pkg/httpstore"
	"github.com/haproxy-haptic/HAPTIC/pkg/incremental"
	"github.com/haproxy-haptic/HAPTIC/pkg/stores"
)

type idleAcceptance struct{}

func (idleAcceptance) AcceptanceSequence() uint64                      { return 0 }
func (idleAcceptance) ConfirmAcceptances([]httpstore.ObservationToken) {}
func (idleAcceptance) RevokeAcceptances(uint64) int                    { return 0 }

func newRenderMetricsCoordinator(t *testing.T, err error) (*Coordinator, *metrics.Metrics, *testutil.LogRecorder) {
	t.Helper()
	bus := testutil.NewTestBus()
	bus.Start()
	logger, logs := testutil.NewRecordingLogger()
	recorded := metrics.NewMetrics(prometheus.NewRegistry())
	c := NewCoordinator(&CoordinatorConfig{
		EventBus:       bus,
		Pipeline:       &mockPipeline{err: err},
		StoreProvider:  stores.NewRealStoreProvider(nil),
		HTTPAcceptance: idleAcceptance{},
		Metrics:        recorded,
		Logger:         logger,
	})
	return c, recorded, logs
}

func renderCounts(recorded *metrics.Metrics) (total, failed, discarded, refused float64) {
	return promtestutil.ToFloat64(recorded.RenderTotal.WithLabelValues("warm")),
		promtestutil.ToFloat64(recorded.RenderErrors.WithLabelValues("warm")),
		promtestutil.ToFloat64(recorded.RenderDiscarded.WithLabelValues("warm", "inputs_changed")),
		promtestutil.ToFloat64(recorded.RenderDiscarded.WithLabelValues("warm", "output_refused"))
}

// A reconcile whose snapshot changed under it is re-triggered by that change
// and logs nothing above Debug, so it must not count as a failed render.
func TestReconcileWithAChangedSnapshotCountsAsDiscarded(t *testing.T) {
	c, recorded, _ := newRenderMetricsCoordinator(t, &pipeline.PipelineError{
		Phase: pipeline.PhaseRender,
		Cause: fmt.Errorf("preparing base changes: %w", stores.ErrSnapshotChanged),
	})

	require.Nil(t, c.handleReconciliationTriggered(t.Context(),
		events.NewReconciliationTriggeredEvent("resource_change", true), 0))

	total, failed, discarded, _ := renderCounts(recorded)
	assert.Equal(t, 1.0, total)
	assert.Zero(t, failed)
	assert.Equal(t, 1.0, discarded)
}

func TestFailedReconcileCountsAsFailedAndLogs(t *testing.T) {
	c, recorded, logs := newRenderMetricsCoordinator(t, &pipeline.PipelineError{
		Phase: pipeline.PhaseRender, Cause: errors.New("template exploded"),
	})

	require.Nil(t, c.handleReconciliationTriggered(t.Context(),
		events.NewReconciliationTriggeredEvent("resource_change", true), 0))

	total, failed, discarded, _ := renderCounts(recorded)
	assert.Equal(t, 1.0, total)
	assert.Equal(t, 1.0, failed)
	assert.Zero(t, discarded)
	assert.Equal(t, []slog.Level{slog.LevelError}, logs.Levels("Pipeline execution failed"))
}

func TestAcceptanceAttemptCountsRenderOutcomes(t *testing.T) {
	refused := &pipeline.PipelineError{
		Phase: pipeline.PhaseValidation, ValidationPhase: "render-gate", Cause: pipeline.ErrOutputRefusedByGate,
	}
	tests := []struct {
		name                                string
		err                                 error
		failed, discarded, refusedDiscarded float64
		warnings                            int
	}{
		{name: "snapshot changed", err: fmt.Errorf("preparing base changes: %w", stores.ErrSnapshotChanged), discarded: 1},
		{name: "revision conflict", err: fmt.Errorf("commit: %w", incremental.ErrRevisionConflict), discarded: 1},
		{name: "http content moved", err: fmt.Errorf("leased HTTP content %w", httpstore.ErrInputsMoved), discarded: 1},
		{name: "output refused before", err: refused, refusedDiscarded: 1},
		{name: "template failure", err: errors.New("template exploded"), failed: 1, warnings: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, recorded, logs := newRenderMetricsCoordinator(t, tt.err)

			c.attemptAcceptance(t.Context(), 0)

			total, failed, discarded, refusedDiscarded := renderCounts(recorded)
			assert.Equal(t, 1.0, total)
			assert.Equal(t, tt.failed, failed)
			assert.Equal(t, tt.discarded, discarded)
			assert.Equal(t, tt.refusedDiscarded, refusedDiscarded)
			assert.Len(t, logs.Levels("New http.Fetch content stays pending"), tt.warnings)
		})
	}
}
