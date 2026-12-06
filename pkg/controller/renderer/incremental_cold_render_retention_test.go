// Copyright 2026 Philipp Hossner
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package renderer

import (
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	coldRetentionRoutes       = 200
	coldRetentionSmallPadding = 16 << 10
	coldRetentionLargePadding = 48 << 10
)

// A controller's first render is cold: every watched resource becomes a graph
// input at once. Holding each one as encoded bytes, a graph copy, a cache key
// and decoded values made the start-up peak several times the watched data.
// The pending render now holds each resource's bytes twice: once as the
// graph's input and once decoded for the templates.
func TestColdRenderRetainsEachResourceAsOneInputAndOneDecodedValue(t *testing.T) {
	small := coldRenderPendingRetained(t, coldRetentionSmallPadding)
	large := coldRenderPendingRetained(t, coldRetentionLargePadding)
	require.Greater(t, large, small)

	added := float64(coldRetentionRoutes * (coldRetentionLargePadding - coldRetentionSmallPadding))
	copies := float64(large-small) / added
	t.Logf("pending cold render retains %.2f copies of each resource's bytes", copies)
	assert.Less(t, copies, 3.0, "a pending cold render retained %.2f copies of every resource", copies)
}

// coldRenderPendingRetained renders the chart cold over routes whose
// annotations carry padding bytes no template reads, and returns the heap the
// render retains while its input transaction is still pending.
func coldRenderPendingRetained(t *testing.T, padding int) uint64 {
	t.Helper()
	fixture := newCustomCRDChartFixture(t)
	for index := range coldRetentionRoutes {
		name := fmt.Sprintf("route-%04d", index)
		route := customCRDRoute(name, fmt.Sprintf("10.0.%d.%d", index/250, index%250+1), 8080, "X-Env", "prod")
		route["metadata"].(map[string]any)["annotations"] = map[string]any{
			"kubectl.kubernetes.io/last-applied-configuration": strings.Repeat("x", padding) + name,
		}
		fixture.addRoute(t, route)
	}

	var result *RenderResult
	retained := heapRetainedAfter(func() {
		var err error
		result, err = fixture.render(t)
		require.NoError(t, err)
	})
	assert.Equal(t, coldRetentionRoutes, strings.Count(result.HAProxyConfig, "server primary "))
	require.NoError(t, result.InputTransaction.Commit(t.Context()))
	waitForIncrementalCache(t, fixture.service)
	return retained
}

func heapRetainedAfter(fn func()) uint64 {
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
