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

package validator

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/configtest"
	coreconfig "github.com/haproxy-haptic/HAPTIC/pkg/core/config"
)

// maxReportedInterrupted bounds the running tests a stall message names.
const maxReportedInterrupted = 3

// SyncFailures holds the verdict of every validator that didn't pass.
type SyncFailures map[string]Verdict

// ValidateConfigSync applies the same four validators as the live
// scatter-gather before an iteration adopts a re-resolved config. The
// validationTests may take as long as they need while they keep finishing;
// stallTimeout without a finished test ends them (ADR-0042). onProgress may be nil.
func ValidateConfigSync(
	ctx context.Context,
	cfg *coreconfig.Config,
	bootstrap TypeBootstrapper,
	stallTimeout time.Duration,
	onProgress func(finished, total int),
	logger *slog.Logger,
) SyncFailures {
	failures := SyncFailures{}
	if errs := validateBasic(cfg); len(errs) > 0 {
		failures[ValidatorNameBasic] = verdictFromErrors(errs)
	}
	if verdict := validateTemplates(ctx, cfg, bootstrap); !verdict.Valid {
		failures[ValidatorNameTemplate] = verdict
	}
	if errs := validateJSONPaths(cfg); len(errs) > 0 {
		failures[ValidatorNameJSONPath] = verdictFromErrors(errs)
	}

	budget := configtest.Budget{Stall: stallTimeout, OnProgress: onProgress}
	result, err := RunValidationTestsSync(ctx, cfg, bootstrap, budget, logger)
	if verdict := validationTestsVerdict(result, err, stallMessage(&result, stallTimeout)); !verdict.Valid {
		failures[ValidatorNameValidationTests] = verdict
	}
	return failures
}

func stallMessage(result *configtest.Result, stallTimeout time.Duration) string {
	running := result.Interrupted
	if len(running) > maxReportedInterrupted {
		running = append(slices.Clone(running[:maxReportedInterrupted]),
			fmt.Sprintf("%d more", len(result.Interrupted)-maxReportedInterrupted))
	}
	return fmt.Sprintf("no validationTest finished for %s, so the run stopped; unfinished: %d, still running: %s. "+
		"Fix a test that hangs. On a slow node, give the controller more CPU or raise "+
		"controller.startupProbe.failureThreshold (LOAD_GATE_TIMEOUT)",
		stallTimeout, result.Remaining, strings.Join(running, ", "))
}

// Inconclusive reports that no validator rejected the config, but at least one
// could not judge it.
func (f SyncFailures) Inconclusive() bool {
	for _, verdict := range f {
		if !verdict.Inconclusive {
			return false
		}
	}
	return len(f) > 0
}

// Error returns a deterministic summary suitable for the startup error.
func (f SyncFailures) Error() string {
	if len(f) == 0 {
		return ""
	}
	names := slices.Sorted(maps.Keys(f))
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s: %s", name, strings.Join(f[name].Errors, "; ")))
	}
	return strings.Join(parts, "; ")
}

// Flat returns the deterministic messages written to config status.
func (f SyncFailures) Flat() []string {
	if len(f) == 0 {
		return nil
	}
	names := slices.Sorted(maps.Keys(f))
	flat := make([]string, 0, len(names))
	for _, name := range names {
		for _, failure := range f[name].Errors {
			flat = append(flat, fmt.Sprintf("%s: %s", name, failure))
		}
	}
	return flat
}
