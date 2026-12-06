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

package templating

import (
	"context"
	"fmt"
	"reflect"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/haproxy-haptic/scriggo/native"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type regexCacheEnv struct {
	fatalValues []any
}

func (e *regexCacheEnv) CallPath() string                    { return "" }
func (e *regexCacheEnv) CallLine() int                       { return 0 }
func (e *regexCacheEnv) Context() context.Context            { return context.Background() }
func (e *regexCacheEnv) Fatal(value any)                     { e.fatalValues = append(e.fatalValues, value) }
func (e *regexCacheEnv) MarkdownConverter() native.Converter { return nil }
func (e *regexCacheEnv) Print(...any)                        {}
func (e *regexCacheEnv) Println(...any)                      {}
func (e *regexCacheEnv) Stop(error)                          {}
func (e *regexCacheEnv) TypeOf(v reflect.Value) reflect.Type { return v.Type() }

func TestBoundedRegexCacheReusesSuccessfulCompilation(t *testing.T) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: regexCacheEntries}
	var compileCalls atomic.Int64
	compile := func(pattern string) (*regexp.Regexp, error) {
		compileCalls.Add(1)
		return regexp.Compile(pattern)
	}

	first, err := cache.compile("^value$", compile)
	require.NoError(t, err)
	second, err := cache.compile("^value$", compile)
	require.NoError(t, err)

	assert.Same(t, first, second)
	assert.Equal(t, int64(1), compileCalls.Load())
}

func TestBoundedRegexCacheOwnsRetainedPattern(t *testing.T) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: 1}
	parent := strings.Repeat("x", 1<<20) + "^value$"
	pattern := parent[len(parent)-len("^value$"):]

	_, err := cache.compile(pattern, regexp.Compile)
	require.NoError(t, err)
	require.Len(t, cache.entries, 1)

	var retainedPattern string
	for key := range cache.entries {
		retainedPattern = key
	}
	if unsafe.StringData(pattern) == unsafe.StringData(retainedPattern) {
		t.Fatal("retained pattern aliases its source")
	}
}

func TestBoundedRegexCacheDoesNotRetainInvalidOrLongPatterns(t *testing.T) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: regexCacheEntries}

	for range 2 {
		_, err := cache.compile("[", regexp.Compile)
		require.Error(t, err)
	}

	longPattern := strings.Repeat("a", regexCachePatternMaxBytes+1)
	first, err := cache.compile(longPattern, regexp.Compile)
	require.NoError(t, err)
	second, err := cache.compile(longPattern, regexp.Compile)
	require.NoError(t, err)

	assert.NotSame(t, first, second)
	assert.Empty(t, cache.entries)
}

func TestBoundedRegexCacheDoesNotRetainLargeCompiledPrograms(t *testing.T) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: regexCacheEntries}
	var compileCalls atomic.Int64
	compile := func(pattern string) (*regexp.Regexp, error) {
		compileCalls.Add(1)
		return regexp.Compile(pattern)
	}
	var patternBuilder strings.Builder
	for r := 'a'; r <= 'z'; r++ {
		fmt.Fprintf(&patternBuilder, "%c{1000}", r)
	}
	pattern := patternBuilder.String()

	first, err := cache.compile(pattern, compile)
	require.NoError(t, err)
	second, err := cache.compile(pattern, compile)
	require.NoError(t, err)

	assert.NotSame(t, first, second)
	require.Len(t, cache.entries, 1)
	assert.True(t, cache.entries[pattern].compileEveryTime)
	assert.Nil(t, cache.entries[pattern].compiled)
	assert.Equal(t, int64(2), compileCalls.Load())
}

func TestRegexCacheBounds(t *testing.T) {
	assert.Equal(t, 64, regexCacheEntries)
	assert.Equal(t, 256, regexCachePatternMaxBytes)
	assert.Equal(t, 64*256, regexCacheComplexityBudget)
}

// Counted repeats such as a{0,62} cost more than an equal share of the budget,
// yet a template that repeats one must compile it once per engine.
func TestBoundedRegexCacheRetainsCountedRepeatsWithinBudget(t *testing.T) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: regexCacheEntries}
	var compileCalls atomic.Int64
	compile := func(pattern string) (*regexp.Regexp, error) {
		compileCalls.Add(1)
		return regexp.Compile(pattern)
	}
	patterns := []string{`^[a-z0-9][a-z0-9._-]{0,62}$`, `^[A-Za-z0-9/_.:~=&*+@,-]{1,256}$`}

	for range 3 {
		for _, pattern := range patterns {
			_, err := cache.compile(pattern, compile)
			require.NoError(t, err)
		}
	}

	assert.Equal(t, int64(len(patterns)), compileCalls.Load())
}

func TestBoundedRegexCacheBoundsRetainedComplexity(t *testing.T) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: regexCacheEntries}
	for index := range regexCacheEntries {
		_, err := cache.compile(fmt.Sprintf("^%d[a-z]{0,600}$", index), regexp.Compile)
		require.NoError(t, err)
	}

	retained, complexity := 0, 0
	for pattern, entry := range cache.entries {
		if entry.compileEveryTime {
			continue
		}
		retained++
		parsed, err := syntax.Parse(pattern, syntax.Perl)
		require.NoError(t, err)
		complexity += regexComplexity(parsed, regexCacheComplexityBudget)
	}
	assert.Positive(t, retained)
	assert.Less(t, retained, regexCacheEntries)
	assert.LessOrEqual(t, complexity, regexCacheComplexityBudget)
	assert.Equal(t, complexity, cache.retainedComplexity)
}

func TestRegexCacheComplexity(t *testing.T) {
	atLimitPattern := strings.Repeat("a", 127) + ".$"
	overLimitPattern := "^" + atLimitPattern

	const limit = 256
	tests := []struct {
		name    string
		pattern string
		cost    int
	}{
		{name: "literal", pattern: "value", cost: 10},
		{name: "empty", pattern: "(?:)", cost: 1},
		{name: "anchor", pattern: "^", cost: 1},
		{name: "wildcard", pattern: ".", cost: 1},
		{name: "character class", pattern: "[ab]", cost: 3},
		{name: "capture", pattern: "(a)", cost: 4},
		{name: "star", pattern: "a*", cost: 4},
		{name: "plus", pattern: "a+", cost: 3},
		{name: "question", pattern: "a?", cost: 3},
		{name: "alternation", pattern: "ab|cd", cost: 9},
		{name: "finite repeat", pattern: "a{2,3}", cost: 7},
		{name: "unbounded repeat", pattern: "a{2,}", cost: 5},
		{name: "at limit", pattern: atLimitPattern, cost: 256},
		{name: "saturated above limit", pattern: overLimitPattern, cost: 257},
		{name: "unicode class", pattern: `\p{L}`, cost: 257},
		{name: "large counted repeat", pattern: "a{1000}", cost: 257},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parsed, err := syntax.Parse(tt.pattern, syntax.Perl)
			require.NoError(t, err)
			assert.Equal(t, tt.cost, regexComplexity(parsed, limit))
		})
	}

	zeroMinimumRepeat := &syntax.Regexp{
		Op:  syntax.OpRepeat,
		Min: 0,
		Max: -1,
		Sub: []*syntax.Regexp{{Op: syntax.OpLiteral, Rune: []rune{'a'}}},
	}
	assert.Equal(t, 4, regexComplexity(zeroMinimumRepeat, limit))
	assert.Equal(t, 1, regexComplexity(&syntax.Regexp{Op: syntax.OpNoMatch}, limit))
}

func TestBoundedRegexCachePatternLengthBoundary(t *testing.T) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: 2}
	atLimit := strings.Repeat(".", regexCachePatternMaxBytes)
	overLimit := atLimit + "."

	_, err := cache.compile(atLimit, regexp.Compile)
	require.NoError(t, err)
	_, err = cache.compile(overLimit, regexp.Compile)
	require.NoError(t, err)

	assert.Contains(t, cache.entries, atLimit)
	assert.NotContains(t, cache.entries, overLimit)
}

func TestBoundedRegexCacheHasFixedCapacity(t *testing.T) {
	const capacity = 3
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: capacity}
	var firstCached *regexp.Regexp

	for i := range capacity {
		compiled, err := cache.compile(fmt.Sprintf("^value-%d$", i), regexp.Compile)
		require.NoError(t, err)
		if i == 0 {
			firstCached = compiled
		}
	}

	overflow := fmt.Sprintf("^value-%d$", capacity)
	overflowFirst, err := cache.compile(overflow, regexp.Compile)
	require.NoError(t, err)
	overflowSecond, err := cache.compile(overflow, regexp.Compile)
	require.NoError(t, err)

	assert.Len(t, cache.entries, capacity)
	assert.NotContains(t, cache.entries, overflow)
	assert.NotSame(t, overflowFirst, overflowSecond)

	var compileCalls atomic.Int64
	cached, err := cache.compile("^value-0$", func(pattern string) (*regexp.Regexp, error) {
		compileCalls.Add(1)
		return regexp.Compile(pattern)
	})
	require.NoError(t, err)
	assert.Same(t, firstCached, cached)
	assert.Zero(t, compileCalls.Load())
}

func TestBoundedRegexCacheConcurrentColdHit(t *testing.T) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: regexCacheEntries}
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan *regexp.Regexp, 64)
	errs := make(chan error, 64)

	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			compiled, err := cache.compile("^value$", regexp.Compile)
			if err != nil {
				errs <- err
				return
			}
			results <- compiled
		}()
	}

	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.Len(t, results, 64)
	var first *regexp.Regexp
	for compiled := range results {
		if first == nil {
			first = compiled
		}
		assert.Same(t, first, compiled)
	}
	assert.Len(t, cache.entries, 1)
}

func TestBoundedRegexCacheConcurrentCapacity(t *testing.T) {
	const capacity = 4
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: capacity}
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, 64)

	for i := range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := cache.compile(fmt.Sprintf("^value-%d$", i), regexp.Compile)
			if err != nil {
				errs <- err
			}
		}()
	}

	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	assert.Len(t, cache.entries, capacity)
}

func TestBoundedRegexCachesAreIndependent(t *testing.T) {
	firstCache := &boundedRegexCache[*regexp.Regexp]{maxEntries: 1}
	secondCache := &boundedRegexCache[*regexp.Regexp]{maxEntries: 1}
	first, err := firstCache.compile("^value$", regexp.Compile)
	require.NoError(t, err)
	second, err := secondCache.compile("^value$", regexp.Compile)
	require.NoError(t, err)

	assert.NotSame(t, first, second)
	assert.Len(t, firstCache.entries, 1)
	assert.Len(t, secondCache.entries, 1)
}

func TestRegexSearchInvalidPatternKeepsFatalError(t *testing.T) {
	search := newScriggoRegexSearch()
	env := &regexCacheEnv{}

	assert.False(t, search(env, "value", "["))
	require.Len(t, env.fatalValues, 1)
	fatalErr, ok := env.fatalValues[0].(error)
	require.True(t, ok)
	assert.Equal(t, "regex_search: invalid pattern \"[\": error parsing regexp: missing closing ]: `[`", fatalErr.Error())
}

func TestRegexSearchCachePreservesTemplateResults(t *testing.T) {
	tests := []struct {
		name     string
		template string
		expected string
	}{
		{name: "substring", template: `{{ regex_search("prefix-value-suffix", "value") }}`, expected: "true\n"},
		{name: "anchored", template: `{{ regex_search("prefix-value", "^value$") }}`, expected: "false\n"},
		{name: "empty", template: `{{ regex_search("", "") }}`, expected: "true\n"},
		{name: "unicode", template: `{{ regex_search("Grüße", "üß") }}`, expected: "true\n"},
		{name: "lenient coercion", template: `{{ regex_search(12345, 234) }} {{ regex_search(true, "ru") }}`, expected: "true true\n"},
		{name: "regexp reuses its compiled pattern", template: `{{ regexp("value") == regexp("value") }}`, expected: "true\n"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine, err := New(map[string]string{"test": tt.template}, &Options{EntryPoints: []string{"test"}})
			require.NoError(t, err)

			for range 2 {
				output, renderErr := engine.Render(context.Background(), "test", nil)
				require.NoError(t, renderErr)
				assert.Equal(t, tt.expected, output)
			}
		})
	}
}

func TestRegexSearchCanBeOverridden(t *testing.T) {
	engine, err := New(map[string]string{
		"test": `{{ regex_search() }}`,
	}, &Options{
		EntryPoints: []string{"test"},
		Functions: map[string]GlobalFunc{
			FuncRegexSearch: func(...any) (any, error) { return "custom-search", nil },
		},
	})
	require.NoError(t, err)

	output, err := engine.Render(context.Background(), "test", nil)
	require.NoError(t, err)
	assert.Equal(t, "custom-search\n", output)
}

func TestRegexpInvalidPatternFailsEveryRender(t *testing.T) {
	engine, err := New(map[string]string{"test": `{{ regexp("[").Match("value") }}`}, &Options{EntryPoints: []string{"test"}})
	require.NoError(t, err)

	for range 2 {
		_, renderErr := engine.Render(context.Background(), "test", nil)
		require.ErrorContains(t, renderErr, "missing closing ]")
	}
}
