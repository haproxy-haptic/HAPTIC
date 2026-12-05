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

package dryrunvalidator

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/haproxy-haptic/HAPTIC/pkg/controller/pipeline"
	"github.com/haproxy-haptic/HAPTIC/pkg/core/config"
)

type countingOutputValidator struct{ calls atomic.Int64 }

func (v *countingOutputValidator) ValidateRenderedOutput(context.Context, *pipeline.PipelineResult) ([]string, error) {
	v.calls.Add(1)
	return nil, nil
}

func selectedIngressComponent(t *testing.T, output pipeline.RenderedOutputValidator) *Component {
	t.Helper()
	component, err := New(&ComponentConfig{
		RESTMapper: newTestRESTMapper(),
		WatchedResources: map[string]config.WatchedResource{
			"ingresses": {
				APIVersion:    "networking.k8s.io/v1",
				Resources:     "ingresses",
				FieldSelector: "spec.ingressClassName=haptic",
			},
		},
		ProposalValidator: createMockProposalValidatorWithStores(slog.Default(), output, "ingresses"),
	})
	require.NoError(t, err)
	return component
}

// An object no store selects is not a render input, so admitting it must not
// cost a render and an output check: every class's webhook sees every
// Ingress in the cluster.
func TestValidateAdmission_ObjectNoStoreSelectsIsNotRendered(t *testing.T) {
	other := createTestIngressWithClass("app", "other")
	tests := []struct {
		name      string
		operation string
		object    *unstructured.Unstructured
		oldObject *unstructured.Unstructured
	}{
		{name: "create", operation: operationCreate, object: other},
		{name: "update", operation: operationUpdate, object: other, oldObject: other},
		{name: "delete", operation: operationDelete, oldObject: other},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := &countingOutputValidator{}
			component := selectedIngressComponent(t, output)

			allowed, reason, warnings, failure := component.ValidateAdmission(t.Context(),
				"networking.k8s.io/v1.Ingress", "default", "app", nilIfEmpty(tt.object), nilIfEmpty(tt.oldObject), tt.operation)

			require.NoError(t, failure)
			assert.True(t, allowed, reason)
			assert.Empty(t, warnings)
			assert.Zero(t, output.calls.Load(), "an unselected object must not be rendered and checked")
		})
	}
}

// An object entering or leaving a store's selection changes the render
// inputs and keeps the full check.
func TestValidateAdmission_SelectionTransitionsAreRendered(t *testing.T) {
	selected := createTestIngressWithClass("app", "haptic")
	other := createTestIngressWithClass("app", "other")
	tests := []struct {
		name      string
		operation string
		object    *unstructured.Unstructured
		oldObject *unstructured.Unstructured
	}{
		{name: "create selected", operation: operationCreate, object: selected},
		{name: "update selected", operation: operationUpdate, object: selected, oldObject: selected},
		{name: "update enters selection", operation: operationUpdate, object: selected, oldObject: other},
		{name: "update leaves selection", operation: operationUpdate, object: other, oldObject: selected},
		{name: "delete selected", operation: operationDelete, oldObject: selected},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output := &countingOutputValidator{}
			component := selectedIngressComponent(t, output)

			allowed, reason, _, failure := component.ValidateAdmission(t.Context(),
				"networking.k8s.io/v1.Ingress", "default", "app", nilIfEmpty(tt.object), nilIfEmpty(tt.oldObject), tt.operation)

			require.NoError(t, failure)
			assert.True(t, allowed, reason)
			assert.Equal(t, int64(1), output.calls.Load())
		})
	}
}

func nilIfEmpty(object *unstructured.Unstructured) any {
	if object == nil {
		return nil
	}
	return object
}
