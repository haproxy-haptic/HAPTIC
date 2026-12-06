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

package templating

import (
	"context"
	"fmt"
	"regexp"
	"testing"
)

// Package-level result sinks prevent compiler dead code elimination.
// These variables ensure the benchmark results are actually used.
var (
	benchResultString  string
	benchResultErr     error
	benchmarkRegexExpr = "^value$"
)

// BenchmarkEngine_Render benchmarks template rendering with various configurations.
// Run with: go test -bench=BenchmarkEngine_Render -benchmem -count=6.
func BenchmarkEngine_Render(b *testing.B) {
	b.Run("size=small", func(b *testing.B) {
		benchmarkRenderSimple(b)
	})

	b.Run("size=medium", func(b *testing.B) {
		benchmarkRenderMedium(b)
	})

	b.Run("size=large", func(b *testing.B) {
		benchmarkRenderLarge(b)
	})
}

// BenchmarkEngine_Render_Filters benchmarks template rendering with custom filters.
func BenchmarkEngine_Render_Filters(b *testing.B) {
	b.Run("filter=sort_by", func(b *testing.B) {
		benchmarkFilterSortBy(b)
	})
}

func BenchmarkEngine_Render_RegexReuse(b *testing.B) {
	engine, err := New(map[string]string{
		"regex": `{% for i := 0; i < 100; i++ %}{{ regex_search("value", "^val") }}{% end %}`,
	}, &Options{EntryPoints: []string{"regex"}})
	if err != nil {
		b.Fatalf("creating engine: %v", err)
	}

	ctx := context.Background()
	if _, err = engine.Render(ctx, "regex", nil); err != nil {
		b.Fatalf("warming engine: %v", err)
	}

	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		benchResultString, benchResultErr = engine.Render(ctx, "regex", nil)
	}
}

// BenchmarkEngine_Render_RegexCompilation renders 100 matches against patterns
// a template repeats on every render: a counted repeat through regex_search
// and a short pattern through the regexp builtin.
func BenchmarkEngine_Render_RegexCompilation(b *testing.B) {
	templates := map[string]string{
		"regex_search_counted_repeat": `{% for i := 0; i < 100; i++ %}{{ regex_search("value", "^[A-Za-z0-9/_.:~=&*+@,-]{1,256}$") }}{% end %}`,
		"regexp_builtin":              `{% for i := 0; i < 100; i++ %}{{ regexp("^[a-z][a-z0-9_-]{0,62}$").Match("value") }}{% end %}`,
	}
	for name, source := range templates {
		b.Run(name, func(b *testing.B) {
			engine, err := New(map[string]string{name: source}, &Options{EntryPoints: []string{name}})
			if err != nil {
				b.Fatalf("creating engine: %v", err)
			}
			ctx := context.Background()
			if _, err = engine.Render(ctx, name, nil); err != nil {
				b.Fatalf("warming engine: %v", err)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				benchResultString, benchResultErr = engine.Render(ctx, name, nil)
			}
		})
	}
}

func BenchmarkBoundedRegexCache(b *testing.B) {
	b.Run("direct_compile", benchmarkRegexDirectCompile)
	b.Run("hot", benchmarkRegexCacheHot)
	b.Run("hot_parallel", benchmarkRegexCacheHotParallel)
	b.Run("saturated_miss", benchmarkRegexCacheSaturatedMiss)
	b.Run("negative_decision", benchmarkRegexCacheNegativeDecision)
}

func benchmarkRegexDirectCompile(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		compiled, err := regexp.Compile(benchmarkRegexExpr)
		if err != nil || !compiled.MatchString("value") {
			b.Fail()
		}
	}
}

func benchmarkRegexCacheHot(b *testing.B) {
	cache := warmedRegexCache(b, benchmarkRegexExpr)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		compiled, err := cache.compile(benchmarkRegexExpr, regexp.Compile)
		if err != nil || !compiled.MatchString("value") {
			b.Fail()
		}
	}
}

func benchmarkRegexCacheHotParallel(b *testing.B) {
	cache := warmedRegexCache(b, benchmarkRegexExpr)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			compiled, err := cache.compile(benchmarkRegexExpr, regexp.Compile)
			if err != nil || !compiled.MatchString("value") {
				b.Fail()
			}
		}
	})
}

func benchmarkRegexCacheSaturatedMiss(b *testing.B) {
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: regexCacheEntries}
	for i := range regexCacheEntries {
		if _, err := cache.compile(fmt.Sprintf("^value-%d$", i), regexp.Compile); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		compiled, err := cache.compile(benchmarkRegexExpr, regexp.Compile)
		if err != nil || !compiled.MatchString("value") {
			b.Fail()
		}
	}
}

func benchmarkRegexCacheNegativeDecision(b *testing.B) {
	cache := warmedRegexCache(b, `\p{L}`)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		compiled, err := cache.compile(`\p{L}`, regexp.Compile)
		if err != nil || !compiled.MatchString("value") {
			b.Fail()
		}
	}
}

func warmedRegexCache(b *testing.B, pattern string) *boundedRegexCache[*regexp.Regexp] {
	b.Helper()
	cache := &boundedRegexCache[*regexp.Regexp]{maxEntries: regexCacheEntries}
	if _, err := cache.compile(pattern, regexp.Compile); err != nil {
		b.Fatal(err)
	}
	return cache
}

// BenchmarkEngine_Render_Scale benchmarks rendering with varying data sizes.
func BenchmarkEngine_Render_Scale(b *testing.B) {
	for _, itemCount := range []int{10, 100, 1000} {
		b.Run(fmt.Sprintf("items=%d", itemCount), func(b *testing.B) {
			benchmarkRenderScale(b, itemCount)
		})
	}
}

// BenchmarkEngine_Compile benchmarks template compilation.
func BenchmarkEngine_Compile(b *testing.B) {
	b.Run("size=small", func(b *testing.B) {
		benchmarkCompileSmall(b)
	})

	b.Run("size=medium", func(b *testing.B) {
		benchmarkCompileMedium(b)
	})

	b.Run("size=large", func(b *testing.B) {
		benchmarkCompileLarge(b)
	})
}

// benchmarkRenderSimple benchmarks simple variable substitution.
func benchmarkRenderSimple(b *testing.B) {
	b.Helper()
	templates := map[string]string{
		"simple": "Hello {{ name }}! Welcome to {{ location }}.",
	}

	engine, err := New(templates, &Options{Declarations: map[string]any{"name": (*string)(nil), "location": (*string)(nil)}, EntryPoints: []string{"simple"}})
	if err != nil {
		b.Fatalf("creating engine: %v", err)
	}

	ctx := map[string]any{
		"name":     "World",
		"location": "HAProxy",
	}

	b.ResetTimer()
	b.ReportAllocs()

	var r string
	for b.Loop() {
		r, _ = engine.Render(context.Background(), "simple", ctx)
	}
	benchResultString = r
}

// benchmarkRenderMedium benchmarks templates with loops and conditionals.
func benchmarkRenderMedium(b *testing.B) {
	b.Helper()
	templates := map[string]string{
		"medium": `{% for _, server := range servers -%}
server {{ server["name"] }} {{ server["address"] }}:{{ server["port"] }}
{%- if server["weight"] %} weight {{ server["weight"] }}{% end %}
{%- if server["check"] %} check{% end %}
{% end %}`,
	}

	engine, err := New(templates, &Options{Declarations: map[string]any{"servers": (*[]map[string]any)(nil)}, EntryPoints: []string{"medium"}})
	if err != nil {
		b.Fatalf("creating engine: %v", err)
	}

	ctx := map[string]any{
		"servers": []map[string]any{
			{"name": "srv1", "address": "192.168.1.1", "port": 8080, "weight": 100, "check": true},
			{"name": "srv2", "address": "192.168.1.2", "port": 8080, "weight": 50, "check": true},
			{"name": "srv3", "address": "192.168.1.3", "port": 8080, "weight": 25, "check": false},
			{"name": "srv4", "address": "192.168.1.4", "port": 8080, "check": true},
			{"name": "srv5", "address": "192.168.1.5", "port": 8080, "weight": 75, "check": true},
		},
	}

	b.ResetTimer()
	b.ReportAllocs()

	var r string
	for b.Loop() {
		r, _ = engine.Render(context.Background(), "medium", ctx)
	}
	benchResultString = r
}

// benchmarkRenderLarge benchmarks complex templates with nested loops and includes.
func benchmarkRenderLarge(b *testing.B) {
	b.Helper()
	templates := map[string]string{
		"large": `
{{ render "globals" }}
{{ render "defaults" }}
{%- for _, frontend := range frontends %}
{{ render "frontend" }}
{%- end %}
{%- for _, backend := range backends %}
{{ render "backend" }}
{%- end %}
`,
		"globals": `
global
    maxconn {{ fallback(global.maxconn, 4096) }}
    log stdout format raw local0
`,
		"defaults": `
defaults
    mode http
    timeout connect {{ fallback(defaults.connect_timeout, "5s") }}
    timeout client {{ fallback(defaults.client_timeout, "50s") }}
    timeout server {{ fallback(defaults.server_timeout, "50s") }}
`,
		"frontend": `
frontend {{ frontend["name"] }}
    bind *:{{ frontend["port"] }}
{%- for _, acl := range frontend["acls"] %}
    acl {{ acl["name"] }} {{ acl["condition"] }}
{%- end %}
{%- for _, rule := range frontend["rules"] %}
    use_backend {{ rule["backend"] }} if {{ rule["condition"] }}
{%- end %}
    default_backend {{ frontend["default_backend"] }}
`,
		"backend": `
backend {{ backend["name"] }}
    balance {{ fallback(backend["balance"], "roundrobin") }}
{%- for _, server := range backend["servers"] %}
    server {{ server["name"] }} {{ server["address"] }}:{{ server["port"] }}{% if server["weight"] %} weight {{ server["weight"] }}{% end %}{% if server["check"] %} check{% end %}

{%- end %}
`,
	}

	engine, err := New(templates, &Options{Declarations: map[string]any{"global": (*map[string]any)(nil), "defaults": (*map[string]any)(nil), "frontends": (*[]map[string]any)(nil), "backends": (*[]map[string]any)(nil), "frontend": (*map[string]any)(nil), "backend": (*map[string]any)(nil)}})
	if err != nil {
		b.Fatalf("creating engine: %v", err)
	}

	ctx := map[string]any{
		"global": map[string]any{
			"maxconn": 10000,
		},
		"defaults": map[string]any{
			"connect_timeout": "10s",
			"client_timeout":  "30s",
			"server_timeout":  "30s",
		},
		"frontends": []map[string]any{
			{
				"name": "http_front",
				"port": 80,
				"acls": []map[string]any{
					{"name": "is_api", "condition": "path_beg /api"},
					{"name": "is_static", "condition": "path_beg /static"},
				},
				"rules": []map[string]any{
					{"backend": "api_backend", "condition": "is_api"},
					{"backend": "static_backend", "condition": "is_static"},
				},
				"default_backend": "main_backend",
			},
			{
				"name": "https_front",
				"port": 443,
				"acls": []map[string]any{
					{"name": "is_admin", "condition": "path_beg /admin"},
				},
				"rules": []map[string]any{
					{"backend": "admin_backend", "condition": "is_admin"},
				},
				"default_backend": "main_backend",
			},
		},
		"backends": []map[string]any{
			{
				"name":    "api_backend",
				"balance": "leastconn",
				"servers": []map[string]any{
					{"name": "api1", "address": "10.0.0.1", "port": 8080, "weight": 100, "check": true},
					{"name": "api2", "address": "10.0.0.2", "port": 8080, "weight": 100, "check": true},
				},
			},
			{
				"name": "main_backend",
				"servers": []map[string]any{
					{"name": "main1", "address": "10.0.1.1", "port": 8080, "check": true},
					{"name": "main2", "address": "10.0.1.2", "port": 8080, "check": true},
					{"name": "main3", "address": "10.0.1.3", "port": 8080, "check": true},
				},
			},
			{
				"name":    "static_backend",
				"balance": "roundrobin",
				"servers": []map[string]any{
					{"name": "static1", "address": "10.0.2.1", "port": 80},
				},
			},
			{
				"name": "admin_backend",
				"servers": []map[string]any{
					{"name": "admin1", "address": "10.0.3.1", "port": 9000, "check": true},
				},
			},
		},
	}

	b.ResetTimer()
	b.ReportAllocs()

	var r string
	for b.Loop() {
		r, _ = engine.Render(context.Background(), "large", ctx)
	}
	benchResultString = r
}

// benchmarkFilterSortBy benchmarks the sort_by filter.
func benchmarkFilterSortBy(b *testing.B) {
	b.Helper()
	templates := map[string]string{
		"sort": `
{%- var sorted, _ = sort_by(items, []string{"$.priority:desc", "$.name"}) %}
{%- for _, item := range sorted %}
{{ item["name"] }}: {{ item["priority"] }}
{%- end %}
`,
	}

	engine, err := New(templates, &Options{Declarations: map[string]any{"items": (*[]map[string]any)(nil)}})
	if err != nil {
		b.Fatalf("creating engine: %v", err)
	}

	ctx := map[string]any{
		"items": []map[string]any{
			{"name": "alpha", "priority": 1},
			{"name": "beta", "priority": 3},
			{"name": "gamma", "priority": 2},
			{"name": "delta", "priority": 3},
			{"name": "epsilon", "priority": 1},
			{"name": "zeta", "priority": 2},
			{"name": "eta", "priority": 4},
			{"name": "theta", "priority": 1},
		},
	}

	b.ResetTimer()
	b.ReportAllocs()

	var r string
	for b.Loop() {
		r, _ = engine.Render(context.Background(), "sort", ctx)
	}
	benchResultString = r
}

// benchmarkRenderScale benchmarks rendering with different data sizes.
func benchmarkRenderScale(b *testing.B, itemCount int) {
	b.Helper()
	templates := map[string]string{
		"scale": `
{%- for _, server := range servers %}
server {{ server["name"] }} {{ server["address"] }}:{{ server["port"] }} check
{%- end %}
`,
	}

	engine, err := New(templates, &Options{Declarations: map[string]any{"servers": (*[]map[string]any)(nil)}})
	if err != nil {
		b.Fatalf("creating engine: %v", err)
	}

	// Generate test data
	servers := make([]map[string]any, itemCount)
	for i := range itemCount {
		servers[i] = map[string]any{
			"name":    fmt.Sprintf("srv%d", i),
			"address": fmt.Sprintf("10.0.%d.%d", i/256, i%256),
			"port":    8080 + (i % 10),
		}
	}

	ctx := map[string]any{
		"servers": servers,
	}

	b.ResetTimer()
	b.ReportAllocs()

	var r string
	for b.Loop() {
		r, _ = engine.Render(context.Background(), "scale", ctx)
	}
	benchResultString = r
}

// benchmarkCompileSmall benchmarks compiling a small template.
func benchmarkCompileSmall(b *testing.B) {
	b.Helper()
	templates := map[string]string{
		"small": "Hello {{ name }}!",
	}

	b.ResetTimer()
	b.ReportAllocs()

	var engine Engine
	var err error
	for b.Loop() {
		engine, err = New(templates, &Options{Declarations: map[string]any{"name": (*string)(nil)}})
		if err != nil {
			b.Fatalf("creating engine: %v", err)
		}
	}
	_ = engine
	benchResultErr = err
}

// benchmarkCompileMedium benchmarks compiling a medium-sized template.
func benchmarkCompileMedium(b *testing.B) {
	b.Helper()
	templates := map[string]string{
		"medium": `
{%- for _, server := range servers %}
server {{ server["name"] }} {{ server["address"] }}:{{ server["port"] }}
{%- if server["weight"] %} weight {{ server["weight"] }}{% end %}
{%- if server["check"] %} check{% end %}
{%- end %}
`,
	}

	b.ResetTimer()
	b.ReportAllocs()

	var engine Engine
	var err error
	for b.Loop() {
		engine, err = New(templates, &Options{Declarations: map[string]any{"servers": (*[]map[string]any)(nil)}})
		if err != nil {
			b.Fatalf("creating engine: %v", err)
		}
	}
	_ = engine
	benchResultErr = err
}

// benchmarkCompileLarge benchmarks compiling multiple templates.
func benchmarkCompileLarge(b *testing.B) {
	b.Helper()
	templates := map[string]string{
		"main": `
{{ render "globals" }}
{{ render "defaults" }}
{%- for _, frontend := range frontends %}
{{ render "frontend" }}
{%- end %}
`,
		"globals": `
global
    maxconn {{ fallback(global.maxconn, 4096) }}
    log stdout format raw local0
`,
		"defaults": `
defaults
    mode http
    timeout connect {{ fallback(defaults.connect_timeout, "5s") }}
    timeout client {{ fallback(defaults.client_timeout, "50s") }}
    timeout server {{ fallback(defaults.server_timeout, "50s") }}
`,
		"frontend": `
frontend {{ frontend["name"] }}
    bind *:{{ frontend["port"] }}
{%- for _, acl := range frontend["acls"] %}
    acl {{ acl["name"] }} {{ acl["condition"] }}
{%- end %}
{%- for _, rule := range frontend["rules"] %}
    use_backend {{ rule["backend"] }} if {{ rule["condition"] }}
{%- end %}
    default_backend {{ frontend["default_backend"] }}
`,
	}

	b.ResetTimer()
	b.ReportAllocs()

	var engine Engine
	var err error
	for b.Loop() {
		engine, err = New(templates, &Options{Declarations: map[string]any{
			"global":    (*map[string]any)(nil),
			"defaults":  (*map[string]any)(nil),
			"frontends": (*[]map[string]any)(nil),
			"frontend":  (*map[string]any)(nil),
		}})
		if err != nil {
			b.Fatalf("creating engine: %v", err)
		}
	}
	_ = engine
	benchResultErr = err
}
