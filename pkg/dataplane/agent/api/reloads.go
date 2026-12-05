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

package api

import "slices"

// Reload reasons say why a pod's HAProxy started a new worker. The set is
// closed so the metrics labelled with it stay bounded; a reason this build
// does not know is reported as ReloadUnknown.
const (
	// ReloadRequested is a reload the manifest asked for (mode reload).
	ReloadRequested = "requested"
	// ReloadRevert restores the last known good set (mode revert_lkg).
	ReloadRevert = "revert"
	// ReloadRollback restores the last known good set after a failed apply
	// had already changed the running worker.
	ReloadRollback = "rollback"
	// ReloadCrashRecovery reloads what is on disk after the agent stopped
	// in the middle of an apply.
	ReloadCrashRecovery = "crash_recovery"
	// ReloadDivergence follows a read-back that found the worker holding
	// something other than the applied files.
	ReloadDivergence = "divergence"
	// The agent's own fallbacks from runtime ops the controller composed.
	ReloadUnknownBaseline      = "unknown_baseline"
	ReloadBackendDraining      = "backend_still_draining"
	ReloadUnknownOp            = "unknown_op"
	ReloadWorkerChanged        = "worker_changed"
	ReloadOpRejected           = "op_rejected"
	ReloadDeferredDeleteCommit = "deferred_delete_commit"
	// ReloadExternal is a new worker the agent did not start: a restarted
	// HAProxy container, or a reload signalled from outside.
	ReloadExternal = "external"
	// ReloadUnknown stands for a reason a newer agent reported.
	ReloadUnknown = "unknown"
)

var reloadReasons = []string{
	ReloadRequested, ReloadRevert, ReloadRollback, ReloadCrashRecovery, ReloadDivergence,
	ReloadUnknownBaseline, ReloadBackendDraining, ReloadUnknownOp, ReloadWorkerChanged,
	ReloadOpRejected, ReloadDeferredDeleteCommit, ReloadExternal,
}

// ReloadReasons lists every reason an agent reports.
func ReloadReasons() []string {
	return slices.Clone(reloadReasons)
}

// KnownReloadReason maps a reported reason onto the closed set.
func KnownReloadReason(reason string) string {
	if slices.Contains(reloadReasons, reason) {
		return reason
	}
	return ReloadUnknown
}

// ReloadCounts are the reloads a pod's HAProxy accepted, by reason, since the
// agent's state file was created. They only grow, and survive agent restarts.
type ReloadCounts map[string]uint64
