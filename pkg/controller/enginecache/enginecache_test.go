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

package enginecache

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/helpers"
	"github.com/haproxy-haptic/HAPTIC/pkg/core/config"
	"github.com/haproxy-haptic/HAPTIC/pkg/templating"
)

type declA struct{ A string }
type declB struct{ B string }

func testConfig(template string) *config.Config {
	return &config.Config{
		HAProxyConfig: config.HAProxyConfig{Template: template},
		TemplateSnippets: map[string]config.TemplateSnippet{
			"snippet": {Template: "backend b"},
		},
	}
}

// countingCache compiles through the real engine constructor and counts compilations.
func countingCache(compiles *atomic.Int32, gate <-chan struct{}) *Cache {
	return newCache(func(cfg *config.Config, decls map[string]any) (*templating.ScriggoEngine, error) {
		compiles.Add(1)
		if gate != nil {
			<-gate
		}
		return helpers.NewScriggoEngineFromConfig(cfg, decls)
	})
}

// The validators and the renderer ask for the engine of the same config at the
// same time after a config change; they must share one compilation.
func TestCacheCompilesOnceForConcurrentCallers(t *testing.T) {
	var compiles atomic.Int32
	gate := make(chan struct{})
	cache := countingCache(&compiles, gate)
	decls := map[string]any{"a": (*declA)(nil)}

	const callers = 3
	engines := make([]templating.Engine, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			engine, err := cache.Get(testConfig("global\n    daemon"), decls)
			assert.NoError(t, err)
			engines[i] = engine
		})
	}
	require.Eventually(t, func() bool { return compiles.Load() == 1 }, time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond) // let the other callers reach the cache
	close(gate)
	wg.Wait()

	assert.Equal(t, int32(1), compiles.Load())
	for _, engine := range engines[1:] {
		assert.Same(t, engines[0], engine)
	}
}

func TestCacheReusesEngineWhileHeld(t *testing.T) {
	var compiles atomic.Int32
	cache := countingCache(&compiles, nil)
	decls := map[string]any{"a": (*declA)(nil)}

	first, err := cache.Get(testConfig("global\n    daemon"), decls)
	require.NoError(t, err)
	second, err := cache.Get(testConfig("global\n    daemon"), map[string]any{"a": (*declA)(nil)})
	require.NoError(t, err)

	assert.Same(t, first, second)
	assert.Equal(t, int32(1), compiles.Load())
	runtime.KeepAlive(first)
}

func TestCacheSeparatesDifferentInputs(t *testing.T) {
	var compiles atomic.Int32
	cache := countingCache(&compiles, nil)

	base, err := cache.Get(testConfig("global\n    daemon"), map[string]any{"a": (*declA)(nil)})
	require.NoError(t, err)
	otherTemplate, err := cache.Get(testConfig("global\n    nbthread 2"), map[string]any{"a": (*declA)(nil)})
	require.NoError(t, err)
	otherDeclType, err := cache.Get(testConfig("global\n    daemon"), map[string]any{"a": (*declB)(nil)})
	require.NoError(t, err)
	postProcessed := testConfig("global\n    daemon")
	postProcessed.HAProxyConfig.PostProcessing = []config.PostProcessorConfig{
		{Type: "regex_replace", Params: map[string]string{"pattern": "x", "replace": "y"}},
	}
	otherPostProcessing, err := cache.Get(postProcessed, map[string]any{"a": (*declA)(nil)})
	require.NoError(t, err)

	assert.NotSame(t, base, otherTemplate)
	assert.NotSame(t, base, otherDeclType)
	assert.NotSame(t, base, otherPostProcessing)
	assert.Equal(t, int32(4), compiles.Load())
	runtime.KeepAlive([]templating.Engine{base, otherTemplate, otherDeclType, otherPostProcessing})
}

// The cache must not keep an engine alive on its own: once every caller has
// dropped it, the memory is reclaimed and the next caller compiles again.
func TestCacheDoesNotRetainDroppedEngines(t *testing.T) {
	var compiles atomic.Int32
	cache := countingCache(&compiles, nil)
	decls := map[string]any{"a": (*declA)(nil)}

	func() {
		engine, err := cache.Get(testConfig("global\n    daemon"), decls)
		require.NoError(t, err)
		require.NotNil(t, engine)
	}()

	require.Eventually(t, func() bool {
		runtime.GC()
		return cache.len() == 0
	}, 5*time.Second, 10*time.Millisecond)

	_, err := cache.Get(testConfig("global\n    daemon"), decls)
	require.NoError(t, err)
	assert.Equal(t, int32(2), compiles.Load())
}

func TestCacheDoesNotKeepErrors(t *testing.T) {
	var calls atomic.Int32
	cache := newCache(func(cfg *config.Config, decls map[string]any) (*templating.ScriggoEngine, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("boom")
		}
		return helpers.NewScriggoEngineFromConfig(cfg, decls)
	})

	failed, err := cache.Get(testConfig("global\n    daemon"), nil)
	require.EqualError(t, err, "boom")
	assert.Nil(t, failed)
	engine, err := cache.Get(testConfig("global\n    daemon"), nil)
	require.NoError(t, err)
	assert.NotNil(t, engine)
}

func TestGetReturnsCompilationErrors(t *testing.T) {
	_, err := Get(testConfig("{% if %}"), nil)
	require.Error(t, err)
}
