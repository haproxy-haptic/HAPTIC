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

package testrunner

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/apis/haproxytemplate/v1alpha1"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/conversion"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane"
	"github.com/haproxy-haptic/HAPTIC/pkg/templating"
)

const (
	retentionSuiteTests  = 64
	retentionConfigLines = 4096
	retentionLine        = "# padding line that makes every rendered config large ................\n"
	retentionConfigBytes = retentionConfigLines * len(retentionLine)
)

// The controller's load gate runs the whole suite at every start; holding each
// test's render until the suite ends made its memory grow with the suite.
func TestRunTestsRetainsRenderedOutputOnlyWhenAsked(t *testing.T) {
	for _, retain := range []bool{false, true} {
		t.Run(fmt.Sprintf("retain=%t", retain), func(t *testing.T) {
			runner := newRetentionRunner(t, retain)

			var results *TestResults
			retained := heapRetainedBy(func() {
				var err error
				results, err = runner.RunTests(t.Context(), "")
				require.NoError(t, err)
			})

			require.Equal(t, retentionSuiteTests, results.PassedTests, "every test passes")
			suiteOutput := uint64(retentionSuiteTests * retentionConfigBytes)
			for i := range results.TestResults {
				result := &results.TestResults[i]
				if retain {
					assert.Len(t, result.RenderedConfig, retentionConfigBytes, result.TestName)
					assert.Contains(t, result.RenderedMaps, "hosts.map", result.TestName)
				} else {
					assert.Zero(t, len(result.RenderedConfig), result.TestName)
					assert.Empty(t, result.RenderedMaps, result.TestName)
				}
			}
			if retain {
				assert.Greater(t, retained, suiteOutput, "retained output is what --dump-rendered prints")
			} else {
				assert.Less(t, retained, suiteOutput/8,
					"results retained %d bytes for a suite rendering %d bytes", retained, suiteOutput)
			}
			runtime.KeepAlive(results)
		})
	}
}

func newRetentionRunner(t *testing.T, retain bool) *Runner {
	t.Helper()

	template := fmt.Sprintf(`{%% for i := 0; i < %d; i++ %%}%s{%% end %%}`, retentionConfigLines, retentionLine)
	mapTemplate := "example.com backend\n"
	tests := make(map[string]v1alpha1.ValidationTest, retentionSuiteTests)
	for i := range retentionSuiteTests {
		tests[fmt.Sprintf("test-%03d", i)] = v1alpha1.ValidationTest{
			Assertions: []v1alpha1.ValidationAssertion{
				{Type: "contains", Target: "haproxy.cfg", Pattern: "padding line"},
			},
		}
	}
	spec := &v1alpha1.HAProxyTemplateConfigSpec{
		TemplatingSettings: v1alpha1.TemplatingSettings{Engine: "scriggo"},
		HAProxyConfig:      v1alpha1.HAProxyConfig{Template: template},
		Maps:               map[string]v1alpha1.MapFile{"hosts.map": {Template: mapTemplate}},
		ValidationTests:    tests,
	}
	cfg, err := conversion.ConvertSpec(spec)
	require.NoError(t, err)
	engine, err := templating.New(map[string]string{"haproxy.cfg": template, "hosts.map": mapTemplate}, nil)
	require.NoError(t, err)

	return New(cfg, engine, &dataplane.ValidationPaths{}, &Options{Workers: 4, RetainRendered: retain})
}

func heapRetainedBy(fn func()) uint64 {
	runtime.GC()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	fn()
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	if after.HeapAlloc < before.HeapAlloc {
		return 0
	}
	return after.HeapAlloc - before.HeapAlloc
}
