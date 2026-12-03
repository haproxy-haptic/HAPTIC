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

package rendercontext

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/renderplan"
)

type hardeningProfile struct {
	parent string
	flags  map[string]bool
}

func readHardeningProfile(name string, raw any) (hardeningProfile, error) {
	p := hardeningProfile{parent: "untrusted", flags: make(map[string]bool)}
	fields, ok := raw.(map[string]any)
	if !ok || !api.ValidHardeningProfile(name) {
		return p, fmt.Errorf("invalid hardening profile %q", name)
	}
	for field, v := range fields {
		switch field {
		case "from":
			p.parent, ok = v.(string)
			if !ok || (!api.ValidHardeningProfile(p.parent) && !api.IsBuiltinHardeningProfile(p.parent)) {
				return p, fmt.Errorf("invalid parent for hardening profile %q", name)
			}
		case "flags":
			if err := readHardeningFlags(name, v, p.flags); err != nil {
				return p, err
			}
		default:
			return p, fmt.Errorf("hardening profile %q has unknown field %q", name, field)
		}
	}
	return p, nil
}

func readHardeningFlags(name string, v any, out map[string]bool) error {
	flags, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("hardening profile %q flags must be a map", name)
	}
	for key, value := range flags {
		enabled, ok := value.(bool)
		if !ok || !api.ValidHardeningOption(key) {
			return fmt.Errorf("hardening profile %q requires a single reject/delete option and boolean value for %q", name, key)
		}
		out[key] = enabled
	}
	return nil
}

// HardeningProfiles emits effective settings because HAProxy copies parent flags at load time.
func (r *PlanRegistry) HardeningProfiles(records map[string]any) (string, error) {
	profiles := make(map[string]hardeningProfile, len(records))
	for name, raw := range records {
		p, err := readHardeningProfile(name, raw)
		if err != nil {
			return "", err
		}
		profiles[name] = p
	}
	order, err := resolveHardeningProfiles(profiles)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var tokens strings.Builder
	emit := func(key, body string) error {
		token, err := r.registerSection(renderplan.SectionKindHardening, key, body)
		tokens.WriteString(token)
		return err
	}
	for _, name := range order {
		p := profiles[name]
		if err := emit(name+":from:"+p.parent, "http-hardening "+name+" from "+p.parent+"\n"); err != nil {
			return "", err
		}
		for _, key := range slices.Sorted(maps.Keys(p.flags)) {
			value := "off"
			if p.flags[key] {
				value = "on"
			}
			if err := emit(name+":"+key, "  "+key+" "+value+"\n"); err != nil {
				return "", err
			}
		}
	}
	return tokens.String(), nil
}

func resolveHardeningProfiles(profiles map[string]hardeningProfile) ([]string, error) {
	var order []string
	done := make(map[string]bool)
	visiting := make(map[string]bool)
	var visit func(string) error
	visit = func(name string) error {
		if done[name] {
			return nil
		}
		if visiting[name] {
			return fmt.Errorf("hardening profile cycle at %q", name)
		}
		visiting[name] = true
		p := profiles[name]
		if !api.IsBuiltinHardeningProfile(p.parent) {
			if _, exists := profiles[p.parent]; !exists {
				return fmt.Errorf("hardening profile %q has undeclared parent %q", name, p.parent)
			}
			if err := visit(p.parent); err != nil {
				return err
			}
			effective := maps.Clone(profiles[p.parent].flags)
			maps.Copy(effective, p.flags)
			p.flags = effective
			profiles[name] = p
		}
		order = append(order, name)
		done[name] = true
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(profiles)) {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	return order, nil
}
