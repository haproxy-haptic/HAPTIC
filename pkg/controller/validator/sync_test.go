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
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	coreconfig "github.com/haproxy-haptic/HAPTIC/pkg/core/config"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/dataplanetest"
)

// configWithSlowSuite returns a config whose tests each run `haproxy -c` once,
// on a fake HAProxy that takes checkDuration and never answers the first
// hangingChecks calls.
func configWithSlowSuite(t *testing.T, tests int, checkDuration time.Duration, hangingChecks int32) *coreconfig.Config {
	t.Helper()
	cfg := configWithValidationTest("frontend http")
	cfg.WatchedResources = map[string]coreconfig.WatchedResource{
		"records": {APIVersion: "example.com/v1", Resources: "records", IndexBy: []string{"metadata.name"}},
	}
	cfg.ValidationTests = make(map[string]coreconfig.ValidationTest, tests)
	for i := range tests {
		cfg.ValidationTests[fmt.Sprintf("test-%d", i)] = coreconfig.ValidationTest{
			Assertions: []coreconfig.ValidationAssertion{{Type: "haproxy_valid"}},
		}
	}
	// The process-wide engine cache must not share an entry between synctest bubbles.
	cfg.HAProxyConfig.Template += "# " + t.Name() + "\n"
	var checks atomic.Int32
	t.Cleanup(dataplanetest.InstallFakeHAProxy(dataplanetest.WithCheckContext(
		func(ctx context.Context, _ string, _ []string) ([]byte, error) {
			answer := time.After(checkDuration)
			if checks.Add(1) <= hangingChecks {
				answer = nil
			}
			select {
			case <-answer:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})))
	return cfg
}

// A slow node must not fail a suite that keeps finishing tests (#944).
func TestValidateConfigSyncOutlastsTheStallTimeoutWhileTestsFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tests := 10 * runtime.GOMAXPROCS(0)
		cfg := configWithSlowSuite(t, tests, 40*time.Second, 0)
		started := time.Now()
		var progress []int

		failures := ValidateConfigSync(t.Context(), cfg, stubTypeBootstrapper, time.Minute, func(finished, total int) {
			assert.Equal(t, tests, total)
			progress = append(progress, finished)
		}, testLogger())

		assert.Empty(t, failures)
		assert.False(t, failures.Inconclusive())
		assert.Greater(t, time.Since(started), 3*time.Minute)
		require.Len(t, progress, tests+1)
		assert.Zero(t, progress[0])
		assert.Equal(t, tests, progress[tests])
	})
}

func TestValidateConfigSyncStopsAStalledSuite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := configWithSlowSuite(t, 20, time.Second, 1)
		started := time.Now()

		failures := ValidateConfigSync(t.Context(), cfg, stubTypeBootstrapper, time.Minute, nil, testLogger())

		require.Len(t, failures, 1)
		assert.True(t, failures.Inconclusive(), "no test failed, so the config is not at fault")
		assert.Less(t, time.Since(started), 2*time.Minute)
		message := failures.Error()
		assert.Contains(t, message, "no validationTest finished for 1m0s")
		assert.Contains(t, message, "unfinished: 1, still running: test-")
		assert.Contains(t, message, "controller.startupProbe.failureThreshold")
	})
}

func TestValidateConfigSyncRejectsAFailingTestInAStalledSuite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := configWithSlowSuite(t, 2, time.Second, 1)
		cfg.ValidationTests["test-failing"] = coreconfig.ValidationTest{
			Assertions: []coreconfig.ValidationAssertion{{Type: "contains", Target: "haproxy.cfg", Pattern: "never rendered"}},
		}

		failures := ValidateConfigSync(t.Context(), cfg, stubTypeBootstrapper, time.Minute, nil, testLogger())

		assert.False(t, failures.Inconclusive())
		assert.Contains(t, failures.Error(), "test-failing")
	})
}

func TestValidateConfigSyncRejectsIncompleteValidationTests(t *testing.T) {
	cfg := configWithValidationTest("frontend http")
	cfg.WatchedResources = map[string]coreconfig.WatchedResource{
		"records": {APIVersion: "example.com/v1", Resources: "records", IndexBy: []string{"metadata.name"}},
	}

	failures := ValidateConfigSync(t.Context(), cfg, stubTypeBootstrapper, time.Nanosecond, nil, testLogger())
	require.Len(t, failures, 1)
	require.Contains(t, failures, ValidatorNameValidationTests)
	assert.Contains(t, failures[ValidatorNameValidationTests].Errors[0], "no validationTest finished for 1ns")
}

func TestValidateConfigSyncRejectsMalformedNewlyUnstrippedTemplateWithoutValidationTests(t *testing.T) {
	cfg := &coreconfig.Config{
		HAProxyConfig: coreconfig.HAProxyConfig{Template: `{{ render "newly-active" }}`},
		TemplateSnippets: map[string]coreconfig.TemplateSnippet{
			"newly-active": {Template: "{{ unclosed"},
		},
	}
	coreconfig.SetDefaults(cfg)
	require.Empty(t, cfg.ValidationTests)

	failures := ValidateConfigSync(t.Context(), cfg, stubTypeBootstrapper, 0, nil, testLogger())
	require.Contains(t, failures, ValidatorNameTemplate)
	assert.Contains(t, failures[ValidatorNameTemplate].Errors[0], "syntax error")
	assert.NotContains(t, failures, ValidatorNameValidationTests,
		"the template gate must run even when the optional validationTests suite is empty")
}
