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

package controller

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/warmer"
)

const coldTakeoverMessage = "Taking leadership with a cold graph"

type fakeWarmUp struct {
	warmed   chan struct{}
	mu       sync.Mutex
	inFlight chan struct{}
	last     warmer.RenderOutcome
	// startsLate makes a render start right after the hand-over's deadline
	// check found none running.
	startsLate bool
}

func newFakeWarmUp() *fakeWarmUp {
	return &fakeWarmUp{warmed: make(chan struct{})}
}

func (w *fakeWarmUp) Warmed() <-chan struct{} { return w.warmed }

func (w *fakeWarmUp) RenderInFlight() <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	running := w.inFlight
	if w.startsLate {
		w.startsLate = false
		w.inFlight = make(chan struct{})
	}
	return running
}

func (w *fakeWarmUp) LastRender() warmer.RenderOutcome {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

func (w *fakeWarmUp) startRender() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.inFlight = make(chan struct{})
}

func (w *fakeWarmUp) finishRender(outcome warmer.RenderOutcome) {
	w.mu.Lock()
	done := w.inFlight
	w.inFlight = nil
	w.last = outcome
	w.mu.Unlock()
	if outcome == warmer.RenderWarm {
		close(w.warmed)
	}
	close(done)
}

type handoverRun struct {
	done chan struct{}
	logs *testutil.LogRecorder
}

func startHandover(ctx context.Context, source warmUp, deadline <-chan time.Time, shuttingDown bool) *handoverRun {
	logger, logs := testutil.NewRecordingLogger()
	run := &handoverRun{done: make(chan struct{}), logs: logs}
	go func() {
		defer close(run.done)
		awaitHandover(ctx, source, deadline, func() bool { return shuttingDown }, logger)
	}()
	return run
}

func (r *handoverRun) requireDone(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(testutil.EventTimeout):
		t.Fatal("the hand-over did not proceed")
	}
}

func (r *handoverRun) requireWaiting(t *testing.T) {
	t.Helper()
	select {
	case <-r.done:
		t.Fatal("the hand-over proceeded while the warm-up render was still running")
	case <-time.After(testutil.NoEventTimeout):
	}
}

func expiredDeadline() <-chan time.Time {
	deadline := make(chan time.Time, 1)
	deadline <- time.Now()
	return deadline
}

// Issue #450: a cold render still running at the deadline is the warm-up
// progressing. Taking over then cancelled it and the new leader repeated it.
func TestHandoverAwaitsTheWarmUpRenderInFlightAtTheDeadline(t *testing.T) {
	warmUp := newFakeWarmUp()
	warmUp.startRender()
	run := startHandover(t.Context(), warmUp, expiredDeadline(), false)

	run.requireWaiting(t)
	warmUp.finishRender(warmer.RenderWarm)
	run.requireDone(t)
	assert.Empty(t, run.logs.Levels(coldTakeoverMessage))
}

const warmerErrorHint = "Fix the render-warmer error logged before this."

// The cold take-over names why the graph is cold, and points at a
// render-warmer error only when the warm-up render failed.
func TestHandoverReportsAColdTakeover(t *testing.T) {
	tests := []struct {
		name         string
		outcome      warmer.RenderOutcome // how the render running at the deadline ends; zero: none ran
		startsLate   bool
		shuttingDown bool
		want         slog.Level
		cause        string
	}{
		{name: "warm-up render failed", outcome: warmer.RenderFailed, want: slog.LevelWarn,
			cause: "the warm-up render failed. " + warmerErrorHint},
		{name: "warm-up render left no graph", outcome: warmer.RenderNoGraph, want: slog.LevelWarn,
			cause: "the warm-up render finished without leaving a graph"},
		{name: "warm-up render cancelled", outcome: warmer.RenderCancelled, want: slog.LevelWarn,
			cause: "the warm-up render was cancelled before it finished"},
		{name: "warm-up render discarded", outcome: warmer.RenderDiscarded, want: slog.LevelWarn,
			cause: "an input changed while the warm-up render ran, so it was discarded"},
		{name: "warm-up render skipped", outcome: warmer.RenderSkipped, want: slog.LevelWarn,
			cause: "the warm-up render was skipped"},
		{name: "no warm-up render ran", want: slog.LevelWarn,
			cause: "no warm-up render has run yet"},
		{name: "warm-up render still running", startsLate: true, want: slog.LevelWarn,
			cause: "the warm-up render is still running"},
		{name: "controller shutting down", outcome: warmer.RenderFailed, shuttingDown: true, want: slog.LevelInfo},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			warmUp := newFakeWarmUp()
			warmUp.startsLate = tt.startsLate
			if tt.outcome != warmer.RenderNotRun {
				warmUp.startRender()
			}
			run := startHandover(t.Context(), warmUp, expiredDeadline(), tt.shuttingDown)
			if tt.outcome != warmer.RenderNotRun {
				run.requireWaiting(t)
				warmUp.finishRender(tt.outcome)
			}
			run.requireDone(t)
			assert.Equal(t, []slog.Level{tt.want}, run.logs.Levels(coldTakeoverMessage))
			records := run.logs.Records(coldTakeoverMessage)
			require.Len(t, records, 1)
			var record struct {
				Msg string `json:"msg"`
			}
			require.NoError(t, json.Unmarshal(records[0], &record))
			if tt.cause != "" {
				assert.Contains(t, record.Msg, coldTakeoverMessage+": "+tt.cause)
			}
			if tt.outcome != warmer.RenderFailed {
				assert.NotContains(t, record.Msg, warmerErrorHint)
			}
		})
	}
}

func TestHandoverEndsQuietlyWithTheIteration(t *testing.T) {
	warmUp := newFakeWarmUp()
	warmUp.startRender()
	ctx, cancel := context.WithCancel(t.Context())
	run := startHandover(ctx, warmUp, expiredDeadline(), false)

	run.requireWaiting(t)
	cancel()
	run.requireDone(t)
	assert.Empty(t, run.logs.Levels(coldTakeoverMessage))
}

func TestHandoverProceedsOnceWarmBeforeTheDeadline(t *testing.T) {
	warmUp := newFakeWarmUp()
	close(warmUp.warmed)
	run := startHandover(t.Context(), warmUp, make(chan time.Time), false)

	run.requireDone(t)
	require.Empty(t, run.logs.Levels(coldTakeoverMessage))
}
