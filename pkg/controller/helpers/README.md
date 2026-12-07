# pkg/controller/helpers

Shared controller utilities for template-engine construction and resource input checks.

## Overview

Several code paths need to build a template engine from the controller's loaded config: the reconciliation wiring (`pkg/controller/reconciliation.go`), validation-test runner, playground, benchmarks, and `haptic validate`. The watched-resource webhook reuses the reconciliation engine. This package consolidates construction so a change to template extraction or filter registration lands in one place.

This is a **utility package** — pure functions, no event-bus dependency, no goroutines.

## Quick Start

```go
import "github.com/haproxy-haptic/HAPTIC/pkg/controller/helpers"

// Default — Scriggo engine, all standard filters auto-registered, fail()
// auto-registered, post-processors auto-extracted from cfg.
engine, err := helpers.NewEngineFromConfigWithOptions(cfg, nil, nil, nil, helpers.EngineOptions{})

// Full-featured: pass custom filters / globals / post-processor overrides,
// add domain-specific Scriggo type declarations, enable include profiling.
engine, err = helpers.NewEngineFromConfigWithOptions(
    cfg,
    customGlobals,
    nil,                            // nil → auto-extract from cfg
    map[string]any{"someType": (*someType)(nil)}, // additional Scriggo declarations
    helpers.EngineOptions{EnableProfiling: true},
)
```

The standard filter set (`sort_by`, `glob_match`, `b64decode`, `strip`, `trim`, `debug`) and the `fail()` function are registered inside the engine itself — pass `nil` for the corresponding parameters unless you have *additional* custom filters or globals.

## ExtractTemplatesFromConfig

Used when a caller needs the list of templates without instantiating an engine — e.g. for logging the template count at startup, or for tooling that inspects the loaded config:

```go
extraction := helpers.ExtractTemplatesFromConfig(cfg)
// extraction.AllTemplates → map[string]string for the engine's filesystem
// extraction.EntryPoints  → []string of explicitly-compiled templates
// extraction.IncrementalEntryPoints → []string of restricted component entry points
// extraction.IncrementalBindingEntryPoints → []string of restricted binding planners
```

For Scriggo with `inherit_context`, only entry points are compiled explicitly; snippets are compiled on demand when referenced via `render` / `render_glob`.

## Resource input checks

`AsUnstructured` returns a non-nil `*unstructured.Unstructured` or an error. The configuration and credential loaders use it before parsing event payloads.

## See Also

- [`pkg/templating`](../../templating/) — the engine this helper constructs
- [`pkg/controller/enginecache`](../enginecache/) — the main production caller, which shares one engine among the renderer and the validators
- `pkg/controller/helpers/CLAUDE.md` — design notes (why all filters live inside the engine, etc.)

## License

Apache-2.0 — see root `LICENSE`.
