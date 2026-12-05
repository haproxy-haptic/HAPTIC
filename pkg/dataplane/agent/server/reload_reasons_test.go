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

package server_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/haproxytest"
)

// Every new worker is counted once, under the reason that started it, both in
// the agent's metric and in the counts its state reports to the controller.
// Anything else leaves a reload an operator cannot account for.

func (h *harness) reloads(result, reason string) float64 {
	return h.metric("haptic_agent_reloads_total", result, reason)
}

func TestARequestedReloadIsCountedWithItsReason(t *testing.T) {
	h := newHarness(t)
	result := firstApply(t, h)

	require.NotNil(t, result.Reload)
	assert.Equal(t, api.ReloadRequested, result.Reload.Reason)
	assert.Equal(t, api.ReloadCounts{api.ReloadRequested: 1}, result.Reloads)
	assert.Equal(t, api.ReloadCounts{api.ReloadRequested: 1}, h.state(false).Reloads)
	assert.Equal(t, 1.0, h.reloads("ok", api.ReloadRequested))
}

func TestReloadCountsSurviveAnAgentRestart(t *testing.T) {
	h := newHarness(t)
	firstApply(t, h)

	restarted := h.restart()

	assert.Equal(t, api.ReloadCounts{api.ReloadRequested: 1}, restarted.state(false).Reloads,
		"the controller counts the difference; a reset would hide or double reloads")
}

// A refused reload started no worker, so it stays out of the reported counts.
func TestARefusedReloadIsNotReportedAsAReload(t *testing.T) {
	h := newHarness(t)
	first := firstApply(t, h)
	h.model.With(func(m *haproxytest.Model) { m.ReloadFails = true })

	files := baseFiles("global\n  maxconn 1300\n")
	m := buildManifest("plan-2", files)
	m.Mode = api.ModeReload
	m.ExpectedPrevPlanID = first.AppliedPlanID
	m.ExpectedPrevToken = first.AppliedToken
	require.False(t, h.apply(&m, files).OK)

	assert.Equal(t, 1.0, h.reloads("failed", api.ReloadRequested))
	assert.Equal(t, api.ReloadCounts{api.ReloadRequested: 1}, h.state(false).Reloads)
}

// The pacer fires the reload long after the apply that asked for it returned.
// It is the same reload, so it keeps that apply's reason.
func TestAScheduledReloadKeepsItsReasonWhenItFires(t *testing.T) {
	h := newHarness(t, withReloadInterval(300*time.Millisecond))
	first := firstApply(t, h)

	files := baseFiles("global\n  maxconn 1400\n")
	m := buildManifest("plan-2", files)
	m.Mode = api.ModeReload
	m.ExpectedPrevPlanID = first.AppliedPlanID
	m.ExpectedPrevToken = first.AppliedToken
	scheduled := h.apply(&m, files)
	require.True(t, scheduled.OK, "%+v", scheduled.Error)
	require.Equal(t, api.ResultScheduled, scheduled.Mode)
	require.NotNil(t, scheduled.Reload)
	assert.Equal(t, api.ReloadRequested, scheduled.Reload.Reason)
	assert.Equal(t, 1.0, h.reloads("ok", api.ReloadRequested), "scheduling is not a reload")

	require.Eventually(t, func() bool {
		return h.state(false).Reloads[api.ReloadRequested] == 2
	}, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, 2.0, h.reloads("ok", api.ReloadRequested))
}

// A HAProxy container restart is a new worker nobody asked for. It is counted
// where the agent notices it, here on the drift pass's verify read.
func TestAWorkerTheAgentDidNotStartIsCountedAsExternal(t *testing.T) {
	h := newHarness(t)
	firstApply(t, h)

	h.model.With(func(m *haproxytest.Model) { m.Pid += 7 })
	verified := h.state(true)

	assert.Equal(t, uint64(1), verified.Reloads[api.ReloadExternal])
	assert.Equal(t, 1.0, h.reloads("ok", api.ReloadExternal))
	assert.Equal(t, uint64(1), h.state(true).Reloads[api.ReloadExternal], "the next read finds the adopted worker")
}

// Seen during an apply, the foreign worker is counted once as external, and the
// fallback reload the apply then needs once under its own reason.
func TestAFallbackReloadIsCountedWithTheAgentsReason(t *testing.T) {
	h := newHarness(t)
	first := firstApply(t, h)
	h.model.With(func(m *haproxytest.Model) { m.Pid += 7 })

	files := baseFiles("global\n")
	files[1].Content = "example.com be-a\nb.example.com be-a\n"
	m := buildManifest("plan-2", files)
	m.ExpectedPrevPlanID = first.AppliedPlanID
	m.ExpectedPrevToken = first.AppliedToken
	m.Ops = []api.Op{{Kind: api.OpMapAdd, Path: "maps/host.map", Key: "b.example.com", Value: "be-a"}}
	result := h.apply(&m, files)

	require.True(t, result.OK, "%+v", result.Error)
	require.Equal(t, api.ResultReload, result.Mode)
	assert.Equal(t, api.ReloadWorkerChanged, result.Reload.Reason)
	assert.Equal(t, api.ReloadCounts{
		api.ReloadRequested: 1, api.ReloadExternal: 1, api.ReloadWorkerChanged: 1,
	}, result.Reloads)
}

// The read-back reloads outside any apply, so no apply result ever reports it.
func TestADivergenceReloadIsCounted(t *testing.T) {
	h := newHarness(t)
	first := firstApply(t, h)
	h.model.With(func(m *haproxytest.Model) {
		m.Reject = func(command string) (string, bool) {
			return "No such map file.", strings.HasPrefix(command, "show map maps/")
		}
	})

	files := baseFiles("global\n")
	files[1].Content = "example.com be-a\nb.example.com be-b\n"
	m := buildManifest("plan-2", files)
	m.ExpectedPrevPlanID = first.AppliedPlanID
	m.ExpectedPrevToken = first.AppliedToken
	m.Ops = []api.Op{{Kind: api.OpMapAdd, Path: "maps/host.map", Key: "b.example.com", Value: "be-b"}}
	result := h.apply(&m, files)
	require.True(t, result.OK, "%+v", result.Error)
	require.Equal(t, api.ResultRuntime, result.Mode)

	require.Eventually(t, func() bool {
		return h.state(false).Reloads[api.ReloadDivergence] == 1
	}, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, 1.0, h.reloads("ok", api.ReloadDivergence))
}

func TestARevertIsCountedAsRevert(t *testing.T) {
	h := newHarness(t)
	first := firstApply(t, h)

	files := baseFiles("global\n  maxconn 400\n")
	m := buildManifest("plan-2", files)
	m.ExpectedPrevPlanID = first.AppliedPlanID
	m.ExpectedPrevToken = first.AppliedToken
	second := h.apply(&m, files)
	require.True(t, second.OK, "%+v", second.Error)

	revert := buildManifest(second.AppliedPlanID, nil)
	revert.Mode = api.ModeRevertLKG
	revert.Token = api.Token{LeaderEpoch: 1, RenderSeq: 3}
	result := h.apply(&revert, nil)

	require.True(t, result.OK, "%+v", result.Error)
	assert.Equal(t, api.ReloadRevert, result.Reload.Reason)
	assert.Equal(t, uint64(1), result.Reloads[api.ReloadRevert])
}

// The fallback reload is refused after an op already changed the worker, so the
// agent reloads the last known good set: one failed attempt, one rollback.
func TestARecoveryReloadIsCountedAsRollback(t *testing.T) {
	h := newHarness(t)
	first := firstApply(t, h)
	var refusedReloads atomic.Int32
	h.model.With(func(m *haproxytest.Model) {
		m.Reject = func(command string) (string, bool) {
			if strings.HasPrefix(command, "del map") {
				return "Key not found.", true
			}
			return "reload refused", command == "reload" && refusedReloads.Add(1) == 1
		}
	})

	files := baseFiles("global\n")
	files[1].Content = "b.example.com be-a\n"
	m := buildManifest("plan-2", files)
	m.ExpectedPrevPlanID = first.AppliedPlanID
	m.ExpectedPrevToken = first.AppliedToken
	m.Ops = []api.Op{
		{Kind: api.OpMapAdd, Path: "maps/host.map", Key: "b.example.com", Value: "be-a"},
		{Kind: api.OpMapDel, Path: "maps/host.map", Key: "example.com"},
	}
	result := h.apply(&m, files)

	require.False(t, result.OK)
	require.NotNil(t, result.Rollback)
	require.True(t, result.Rollback.Reloaded, "%+v", result.Error)
	assert.Equal(t, 1.0, h.reloads("failed", api.ReloadOpRejected))
	assert.Equal(t, 1.0, h.reloads("ok", api.ReloadRollback))
	assert.Equal(t, api.ReloadCounts{api.ReloadRequested: 1, api.ReloadRollback: 1}, h.state(false).Reloads)
}

func TestACrashRecoveryReloadIsCounted(t *testing.T) {
	h := newHarness(t)
	firstApply(t, h)
	h.stop()

	statePath := filepath.Join(h.baseDir, ".haptic-agent.json")
	raw, err := os.ReadFile(statePath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(statePath,
		insertJSON(t, raw, `"phase":"written","in_flight_plan_id":"plan-2",`), 0o600))
	restarted := newHarness(t, withBaseDir(h.baseDir), withModel(h.model))

	assert.Equal(t, api.ReloadCounts{api.ReloadRequested: 1, api.ReloadCrashRecovery: 1},
		restarted.state(false).Reloads)
	assert.Equal(t, 1.0, restarted.reloads("ok", api.ReloadCrashRecovery))
}
