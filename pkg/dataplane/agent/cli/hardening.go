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

package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
)

func compileHardening(op *api.Op, _ Content) (cmds, abort []Command, err error) {
	if op.Hardening == nil {
		return nil, nil, fmt.Errorf("missing hardening edit")
	}
	if len(op.Hardening.Flags) == 0 || len(op.Hardening.Flags) > api.MaxOpsPerApply {
		return nil, nil, fmt.Errorf("invalid hardening flag count: %d", len(op.Hardening.Flags))
	}
	known := make(map[string]bool, len(op.Hardening.Profiles))
	for _, name := range op.Hardening.Profiles {
		if !api.ValidHardeningProfile(name) || known[name] {
			return nil, nil, fmt.Errorf("invalid or duplicate managed hardening profile %q", name)
		}
		known[name] = true
	}
	for _, flag := range op.Hardening.Flags {
		if !known[flag.Profile] || !api.ValidHardeningOption(flag.Option) || (flag.Value != "on" && flag.Value != "off") {
			return nil, nil, fmt.Errorf("invalid hardening setting for %q/%q", flag.Profile, flag.Option)
		}
		cmds = append(cmds, Command{Text: "set http-hardening " + flag.Profile + " " + flag.Option + " " + flag.Value})
	}
	return cmds, nil, nil
}

func (e *execution) applyHardening(index int, p *Program) error {
	if err := e.flush(); err != nil {
		return err
	}
	raw, err := e.client.worker.ExecuteRaw("show http-hardening")
	if err != nil {
		return err
	}
	// A raw profile outside the managed tree could inherit any changed flag.
	expected := slices.Clone(p.hardening.Profiles)
	expected = append(expected, "trusted (implicit)", "untrusted (implicit)", "basic-web (implicit)")
	actual := strings.Split(strings.TrimSpace(raw), "\n")
	slices.Sort(expected)
	slices.Sort(actual)
	if !slices.Equal(expected, actual) {
		return e.record(index, CommandResult{Err: ErrRejected, Output: "worker hardening profile inventory differs from the managed profiles"})
	}
	for _, cmd := range p.Commands {
		raw, err = e.client.worker.ExecuteRaw(cmd.Text)
		if err != nil {
			return err
		}
		if strings.TrimSpace(raw) != "" {
			return e.record(index, CommandResult{Err: ErrRejected, Output: raw})
		}
	}
	return nil
}
