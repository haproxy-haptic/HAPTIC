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
	"encoding/json"
	"testing"

	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/deployplan"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/renderplan"
	"github.com/stretchr/testify/require"
)

const methodOption = "reject-lowercase-method"

func hardeningPlan(t *testing.T, enabled bool) *renderplan.Plan {
	t.Helper()
	r := NewPlanRegistry(nil)
	token, err := r.HardeningProfiles(map[string]any{
		"edge":       map[string]any{"flags": map[string]any{methodOption: enabled}},
		"child":      map[string]any{"from": "edge"},
		"grandchild": map[string]any{"from": "child"},
		"override":   map[string]any{"from": "edge", "flags": map[string]any{methodOption: false}},
	})
	require.NoError(t, err)
	_, sections, err := r.Assemble(t.Context(), token+"global\n", nil)
	require.NoError(t, err)
	return &renderplan.Plan{SchemaVersion: renderplan.SchemaVersion, Sections: sections}
}

func TestManagedHardeningDiff(t *testing.T) {
	before, after := hardeningPlan(t, false), hardeningPlan(t, true)
	// Repeat from the exact representation recovered after a controller restart.
	serialized, err := json.Marshal(before)
	require.NoError(t, err)
	var recovered renderplan.Plan
	require.NoError(t, json.Unmarshal(serialized, &recovered))
	ops := []string{api.OpHardeningSet}
	for _, base := range []*renderplan.Plan{before, &recovered} {
		decision := deployplan.Diff(after, &deployplan.Baseline{Applied: base, Caps: deployplan.CapsFor("3.5.0", ops)})
		require.Equal(t, deployplan.VerdictRuntime, decision.Verdict, "%v", decision.Reasons)
		require.Len(t, decision.Ops, 1)
		op := decision.Ops[0]
		require.ElementsMatch(t, []string{"edge", "child", "grandchild", "override"}, op.Hardening.Profiles)
		require.ElementsMatch(t, []api.HardeningFlag{
			{Profile: "edge", Option: methodOption, Value: "on"},
			{Profile: "child", Option: methodOption, Value: "on"},
			{Profile: "grandchild", Option: methodOption, Value: "on"},
		}, op.Hardening.Flags)
	}
	for _, caps := range []deployplan.Caps{deployplan.CapsFor("3.4", ops), deployplan.CapsFor("3.5", nil)} {
		require.Equal(t, deployplan.VerdictReload, deployplan.Diff(after, &deployplan.Baseline{Applied: before, Caps: caps}).Verdict)
	}
}

func TestManagedHardeningInvalid(t *testing.T) {
	for _, profiles := range []map[string]any{
		{"trusted": map[string]any{}},
		{"a": map[string]any{"from": "b"}},
		{"a": map[string]any{"from": "b"}, "b": map[string]any{"from": "a"}},
		{"a": map[string]any{"flags": map[string]any{"all": true}}},
		{"a": map[string]any{"flags": map[string]any{methodOption: "false"}}},
	} {
		_, err := NewPlanRegistry(nil).HardeningProfiles(profiles)
		require.Error(t, err)
	}
}
