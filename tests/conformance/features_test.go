//go:build gateway_conformance

// Copyright 2026 Philipp Hossner
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0

package conformance

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	apiextensionsv1 "k8s.io/apiextensions-api/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	conformancetests "sigs.k8s.io/gateway-api/conformance/tests"
	"sigs.k8s.io/gateway-api/pkg/features"
)

func TestMixedTLSConformanceFeatures(t *testing.T) {
	for _, channel := range []string{"standard", "experimental"} {
		t.Run(channel, func(t *testing.T) {
			crd := &apiextensionsv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{
				Name:        "httproutes.gateway.networking.k8s.io",
				Annotations: map[string]string{"gateway.networking.k8s.io/channel": channel},
			}}
			supported := supportedConformanceFeatures(t, crdClient{crd: crd})
			prerequisites := conformancetests.TLSRouteMixedTerminationSameNamespace.Features
			require.Contains(t, prerequisites, features.SupportTLSRouteModeMixed)
			require.Subset(t, supported.UnsortedList(), prerequisites)
		})
	}
}

func TestRetryCodesFeature(t *testing.T) {
	for _, name := range []features.FeatureName{"HTTPRouteRetry", "HTTPRouteRetryCodes"} {
		t.Run(string(name), func(t *testing.T) {
			available := []features.Feature{{Name: "HTTPRouteRetryConnectionError"}, {Name: name}}
			selected, err := retryCodesFeature(available)
			require.NoError(t, err)
			require.Equal(t, name, selected)
		})
	}
	t.Run("unknown name fails", func(t *testing.T) {
		_, err := retryCodesFeature([]features.Feature{{Name: "HTTPRouteRetryConnectionError"}})
		require.ErrorContains(t, err, "no recognized retry-codes feature")
	})
	t.Run("installed upstream registry", func(t *testing.T) {
		_, err := retryCodesFeature(features.AllFeatures.UnsortedList())
		require.NoError(t, err)
	})
}

// crdClient serves Get for one CustomResourceDefinition, the only read
// supportedConformanceFeatures makes. Any other call panics on the nil
// embedded client.
type crdClient struct {
	client.Client
	crd *apiextensionsv1.CustomResourceDefinition
}

func (c crdClient) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	out, ok := obj.(*apiextensionsv1.CustomResourceDefinition)
	if !ok || key.Name != c.crd.Name {
		return apierrors.NewNotFound(apiextensionsv1.Resource("customresourcedefinitions"), key.Name)
	}
	c.crd.DeepCopyInto(out)
	return nil
}
