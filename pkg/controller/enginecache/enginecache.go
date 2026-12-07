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

// Package enginecache shares the controller's compiled template engine among
// the components that need it for the same configuration.
//
// After a configuration change the template validator, the validationTests
// validator and the renderer each need an engine for the new configuration,
// and they ask for it at about the same time. Compiling a large configuration
// takes tens to hundreds of MiB of transient heap, so three concurrent
// compilations of the same input dominate the controller's peak memory. The
// cache compiles each input once and hands every concurrent caller the same
// engine, which is safe because an engine is immutable after construction and
// safe for concurrent renders.
//
// The cache holds engines weakly: it never keeps one alive on its own, so it
// adds no memory. Once every caller has dropped an engine, the next caller for
// that input compiles it again.
package enginecache

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"weak"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/helpers"
	"github.com/haproxy-haptic/HAPTIC/pkg/core/config"
	"github.com/haproxy-haptic/HAPTIC/pkg/templating"
)

type compileFunc func(cfg *config.Config, declarations map[string]any) (*templating.ScriggoEngine, error)

// Cache shares compiled engines by their input. The zero value is not usable;
// the controller uses the package-level cache through Get.
type Cache struct {
	compile compileFunc

	mu      sync.Mutex
	entries map[[sha256.Size]byte]*entry
}

type entry struct {
	declarations map[string]reflect.Type
	done         chan struct{}

	// Set when done closes. engine is weak so the cache never keeps an engine
	// alive; result holds it strongly only until the callers that waited for
	// the compilation have picked it up.
	engine  weak.Pointer[templating.ScriggoEngine]
	result  *templating.ScriggoEngine
	err     error
	waiters int
}

var shared = newCache(helpers.NewScriggoEngineFromConfig)

// Get returns the engine helpers.NewScriggoEngineFromConfig builds for cfg and
// declarations, compiling it only when no caller holds one for the same input.
func Get(cfg *config.Config, declarations map[string]any) (templating.Engine, error) {
	return shared.Get(cfg, declarations)
}

func newCache(compile compileFunc) *Cache {
	return &Cache{compile: compile, entries: map[[sha256.Size]byte]*entry{}}
}

// Get returns the cached engine for the input, waits for a compilation of the
// same input already in flight, or compiles it.
func (c *Cache) Get(cfg *config.Config, declarations map[string]any) (templating.Engine, error) {
	key, err := inputKey(cfg, declarations)
	if err != nil {
		return nil, err
	}
	declarationTypes := typesOf(declarations)

	c.mu.Lock()
	if existing, ok := c.entries[key]; ok {
		if !maps.Equal(existing.declarations, declarationTypes) {
			// Distinct types with the same names and spelling: never share.
			c.mu.Unlock()
			return engineOrNil(c.compile(cfg, declarations))
		}
		select {
		case <-existing.done:
			if engine := existing.engine.Value(); engine != nil {
				c.mu.Unlock()
				return engine, nil
			}
			// Dropped by every caller; compile again below.
		default:
			existing.waiters++
			c.mu.Unlock()
			return c.await(existing)
		}
	}
	created := &entry{declarations: declarationTypes, done: make(chan struct{})}
	c.entries[key] = created
	c.mu.Unlock()

	return engineOrNil(c.compileEntry(key, created, cfg, declarations))
}

func (c *Cache) await(e *entry) (templating.Engine, error) {
	<-e.done
	c.mu.Lock()
	engine, err := e.result, e.err
	e.waiters--
	if e.waiters == 0 {
		e.result = nil
	}
	c.mu.Unlock()
	return engineOrNil(engine, err)
}

func (c *Cache) compileEntry(key [sha256.Size]byte, e *entry, cfg *config.Config, declarations map[string]any) (engine *templating.ScriggoEngine, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("compiling templates panicked: %v", recovered)
			engine = nil
		}
		c.mu.Lock()
		e.err = err
		if err != nil {
			if c.entries[key] == e {
				delete(c.entries, key)
			}
		} else {
			e.engine = weak.Make(engine)
			if e.waiters > 0 {
				e.result = engine
			}
			runtime.AddCleanup(engine, c.forget, cleanupArg{key: key, entry: e})
		}
		close(e.done)
		c.mu.Unlock()
	}()
	return c.compile(cfg, declarations)
}

type cleanupArg struct {
	key   [sha256.Size]byte
	entry *entry
}

// forget removes the entry of an engine the garbage collector reclaimed,
// unless a newer entry for the same input replaced it meanwhile.
func (c *Cache) forget(arg cleanupArg) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries[arg.key] == arg.entry {
		delete(c.entries, arg.key)
	}
}

func (c *Cache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// engineOrNil keeps a failed compilation from returning a typed nil engine.
func engineOrNil(engine *templating.ScriggoEngine, err error) (templating.Engine, error) {
	if err != nil {
		return nil, err
	}
	return engine, nil
}

// inputKey digests everything helpers.NewScriggoEngineFromConfig reads from
// the configuration, plus the declarations' names and type spellings. The
// declarations' exact type identities are compared separately.
func inputKey(cfg *config.Config, declarations map[string]any) ([sha256.Size]byte, error) {
	extraction := helpers.ExtractTemplatesFromConfig(cfg)
	declarationSpellings := make(map[string]string, len(declarations))
	for name, declarationType := range typesOf(declarations) {
		if declarationType != nil {
			declarationSpellings[name] = declarationType.String()
		}
	}
	hash := sha256.New()
	err := json.NewEncoder(hash).Encode(struct {
		Engine                        string
		Templates                     map[string]string
		EntryPoints                   []string
		IncrementalEntryPoints        []string
		IncrementalBindingEntryPoints []string
		PostProcessors                map[string][]templating.PostProcessorConfig
		Declarations                  map[string]string
	}{
		Engine:                        cfg.TemplatingSettings.Engine,
		Templates:                     extraction.AllTemplates,
		EntryPoints:                   slices.Sorted(slices.Values(extraction.EntryPoints)),
		IncrementalEntryPoints:        slices.Sorted(slices.Values(extraction.IncrementalEntryPoints)),
		IncrementalBindingEntryPoints: slices.Sorted(slices.Values(extraction.IncrementalBindingEntryPoints)),
		PostProcessors:                helpers.ExtractPostProcessorConfigs(cfg),
		Declarations:                  declarationSpellings,
	})
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("digesting template engine input: %w", err)
	}
	return [sha256.Size]byte(hash.Sum(nil)), nil
}

func typesOf(declarations map[string]any) map[string]reflect.Type {
	types := make(map[string]reflect.Type, len(declarations))
	for name, declaration := range declarations {
		types[name] = reflect.TypeOf(declaration)
	}
	return types
}
