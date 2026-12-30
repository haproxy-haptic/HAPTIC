// Copyright 2025 Philipp Hossner
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/e2e-framework/klient"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	"github.com/haproxy-haptic/HAPTIC/tests/e2e/httpclient"
	"github.com/haproxy-haptic/HAPTIC/tests/testutil"
)

func expectedWafLibrarySetting() string {
	if os.Getenv("HAPTIC_E2E_PROFILE") == "api-gateway" {
		return `library = "libwaf_rust_plugin.so"`
	}
	return `library = "libwaf_plugin.so"`
}

// TestHapticWAFPolicies covers the low-maintenance policy path an application
// owner normally uses: one `waf-policy` annotation and no route-local SecLang.
// The streaming-search fixture keeps URI/query/header inspection enabled while
// excluding only its free-form `q` search parameter and leaving request bodies
// untouched, so large uploads remain streaming-compatible. A second centrally
// defined policy proves bounded, complete body inspection explicitly. A
// self-service policy extending streaming-search proves inherited and added
// exclusions both apply.
func TestHapticWAFPolicies(t *testing.T) {
	t.Parallel()

	const (
		streamingHost = "ingress-haptic-waf-streaming.localdev.me"
		webHost       = "ingress-haptic-waf-web.localdev.me"
		extendsHost   = "ingress-haptic-waf-extends.localdev.me"
	)

	feature := features.New("Ingress: reusable Coraza WAF policies are narrow and body-safe").
		Setup(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			client, err := cfg.NewClient()
			if err != nil {
				t.Fatalf("new client: %v", err)
			}
			ns := NamespaceForTest(ctx, t, client)
			DumpLogsOnFailure(t, ns)
			backend := NewEchoServerBackend(ctx, t, client, ns)

			NewIngress(ctx, t, client, ns, &IngressSpec{
				Name:           "streaming",
				Host:           streamingHost,
				BackendService: backend.Service,
				BackendPort:    backend.Port,
				Annotations: map[string]string{
					"haproxy-haptic.org/waf-policy": "streaming-search",
				},
			})
			NewIngress(ctx, t, client, ns, &IngressSpec{
				Name:           "web",
				Host:           webHost,
				BackendService: backend.Service,
				BackendPort:    backend.Port,
				Annotations: map[string]string{
					"haproxy-haptic.org/waf-policy": "form-body-inspection",
				},
			})

			if err := client.Resources().Create(ctx, &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "waf-policies"},
				Data: map[string]string{"policies.yaml": "search-extended:\n" +
					"  extends: streaming-search\n" +
					"  ruleExclusions:\n" +
					"    - tags: [attack-sqli]\n" +
					"      excludeTarget: \"ARGS:other\"\n"},
			}); err != nil {
				t.Fatalf("create self-service WAF catalog: %v", err)
			}
			NewIngress(ctx, t, client, ns, &IngressSpec{
				Name:           "extends",
				Host:           extendsHost,
				BackendService: backend.Service,
				BackendPort:    backend.Port,
				Annotations: map[string]string{
					"haproxy-haptic.org/waf-policy": "search-extended",
				},
			})

			waitForHaproxyIngressWafMap(ctx, t, []string{
				ns + "/streaming deny",
				ns + "/web deny",
				ns + "/extends deny",
			})
			waitForSnippetOnPod(ctx, t, []string{
				expectedWafLibrarySetting(),
				`[plugins.params.applications."policy:streaming-search"]`,
				`[plugins.params.applications."policy:form-body-inspection"]`,
				`[plugins.params.applications."policy:` + ns + `/search-extended"]`,
				`SecRuleUpdateTargetByTag "attack-sqli" "!ARGS:q"`,
				`SecRuleUpdateTargetByTag "attack-sqli" "!ARGS:other"`,
			})
			return ctx
		}).
		Assess("metadata-inspecting policy still blocks hostile headers", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			httpclient.New(t).GET(streamingHost, "/").
				WithHeader("User-Agent", "haptic-waf-block-probe").
				ExpectStatus(t, http.StatusForbidden)
			return ctx
		}).
		Assess("search q exclusion is narrow", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			httpclient.New(t).GET(streamingHost, "/?q=haptic-waf-query-probe").ExpectOK(t)
			httpclient.New(t).GET(streamingHost, "/?other=haptic-waf-query-probe").ExpectStatus(t, http.StatusForbidden)
			return ctx
		}).
		Assess("extended policy keeps inherited checks and adds its own exclusion", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			httpclient.New(t).GET(extendsHost, "/?q=haptic-waf-query-probe").ExpectOK(t)
			httpclient.New(t).GET(extendsHost, "/?other=haptic-waf-query-probe").ExpectOK(t)
			httpclient.New(t).GET(extendsHost, "/?third=haptic-waf-query-probe").ExpectStatus(t, http.StatusForbidden)
			httpclient.New(t).GET(extendsHost, "/").
				WithHeader("User-Agent", "haptic-waf-block-probe").
				ExpectStatus(t, http.StatusForbidden)
			return ctx
		}).
		Assess("streaming uploads are not buffered or body-inspected", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			httpclient.New(t).GET(streamingHost, "/upload").
				WithMethod(http.MethodPost).
				WithHeader("Content-Type", "application/octet-stream").
				WithChunkedBody("haptic-waf-body-probe").
				ExpectOK(t)
			return ctx
		}).
		Assess("web policy inspects complete bounded bodies", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			httpclient.New(t).GET(webHost, "/submit").
				WithMethod(http.MethodPost).
				WithHeader("Content-Type", "application/x-www-form-urlencoded").
				WithBody("payload=haptic-waf-body-probe").
				ExpectStatus(t, http.StatusForbidden)
			httpclient.New(t).GET(webHost, "/submit").
				WithMethod(http.MethodPost).
				WithHeader("Content-Type", "application/x-www-form-urlencoded").
				WithChunkedBody("payload=benign").
				ExpectStatus(t, http.StatusLengthRequired)
			return ctx
		})

	testEnv.Test(t, feature.Feature())
}

// TestHapticWAFSelfServiceOneApply applies an Ingress and the waf-policies
// ConfigMap defining its policy in one manifest, Ingress first (#703).
func TestHapticWAFSelfServiceOneApply(t *testing.T) {
	t.Parallel()

	const (
		host       = "ingress-haptic-waf-selfservice.localdev.me"
		updateHost = "ingress-haptic-waf-selfservice-update.localdev.me"
	)

	feature := features.New("Ingress: a self-service WAF policy applies together with its catalog").
		Assess("one apply admits both and enforces the policy", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			client, err := cfg.NewClient()
			if err != nil {
				t.Fatalf("new client: %v", err)
			}
			ns := NamespaceForTest(ctx, t, client)
			DumpLogsOnFailure(t, ns)
			backend := NewEchoServerBackend(ctx, t, client, ns)
			NewIngress(ctx, t, client, ns, &IngressSpec{
				Name: "update", Host: updateHost, BackendService: backend.Service, BackendPort: backend.Port,
			})
			probe := httpclient.New(t)
			probe.GET(updateHost, "/").ExpectOK(t)

			ingress := func(name, hostname string) string {
				return fmt.Sprintf(`apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  namespace: %s
  name: %s
  annotations:
    haproxy-haptic.org/waf-policy: team-block
spec:
  ingressClassName: haptic
  rules:
  - host: %s
    http:
      paths:
      - path: /
        pathType: Prefix
        backend:
          service:
            name: %s
            port:
              number: %d
`, ns, name, hostname, backend.Service, backend.Port)
			}
			manifest := []byte(ingress("app", host) + fmt.Sprintf(`---
apiVersion: v1
kind: ConfigMap
metadata:
  namespace: %s
  name: waf-policies
data:
  policies.yaml: |
    team-block:
      requestBody:
        mode: none
      enforcement: deny
`, ns))
			dryRun := func(manifest []byte, name string) {
				t.Helper()
				out, err := kubectlApplyOutput(ctx, manifest, "--server-side", "--dry-run=server")
				require.NoError(t, err, "server-side dry run")
				require.Contains(t, out, "Unknown WAF policy 'team-block' on Ingress "+ns+"/"+name)
			}
			update := []byte(ingress("update", updateHost))
			dryRun(update, "update")
			if _, err := kubectlApplyOutput(ctx, update, "--server-side"); err != nil {
				t.Fatalf("server-side apply to existing Ingress: %v", err)
			}
			probe.GET(updateHost, "/").ExpectStatus(t, http.StatusServiceUnavailable)
			dryRun(manifest, "app")

			registerControllerForgetNamespaceCleanup(t, client, ns)
			t.Cleanup(func() {
				ing := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "app"}}
				if err := client.Resources(ns).Delete(context.Background(), ing); err != nil && !apierrors.IsNotFound(err) {
					t.Logf("delete Ingress %s/app: %v (best-effort)", ns, err)
				}
			})
			if err := kubectlApplyStdin(ctx, manifest); err != nil {
				t.Fatalf("apply Ingress and catalog: %v", err)
			}
			waitForIngressDeployed(ctx, t, client, ns, "app")
			waitForHaproxyIngressWafMap(ctx, t, []string{ns + "/app deny", ns + "/update deny"})

			for _, hostname := range []string{host, updateHost} {
				probe.GET(hostname, "/").ExpectOK(t)
				probe.GET(hostname, "/").
					WithHeader("User-Agent", "haptic-waf-block-probe").
					ExpectStatus(t, http.StatusForbidden)
			}
			return ctx
		})

	testEnv.Test(t, feature.Feature())
}

// TestHapticWAFClientPenalty proves the anomaly score the WAF returns is charged
// to the client's score in the shared store and read back before the next WAF
// call. The rate-limit profile runs waf.clientPenalty in detect mode, so the
// penalty is recorded, never enforced, and other WAF tests keep their verdicts.
func TestHapticWAFClientPenalty(t *testing.T) {
	RequireRateLimitProfile(t)
	// Serial: TestHapticSharedRateLimit takes the shared store down, and a
	// score that can't be stored is not charged.

	const (
		host = "ingress-haptic-waf-penalty.localdev.me"
		// Each scores 5 against the profile's scoreLimit of 10.
		scoredRequests = 4
	)

	feature := features.New("Ingress: repeated WAF scores mark the client for a penalty").
		Assess("an unscored request from a client over the limit is marked", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			client, err := cfg.NewClient()
			require.NoError(t, err)
			ns := NamespaceForTest(ctx, t, client)
			DumpLogsOnFailure(t, ns)
			backend := NewEchoServerBackend(ctx, t, client, ns)
			NewIngress(ctx, t, client, ns, &IngressSpec{
				Name:           "penalty",
				Host:           host,
				BackendService: backend.Service,
				BackendPort:    backend.Port,
				Annotations:    map[string]string{"haproxy-haptic.org/waf-policy": "streaming-search"},
			})
			waitForHaproxyIngressWafMap(ctx, t, []string{ns + "/penalty deny"})

			path := "/penalty-" + ns
			for range scoredRequests {
				httpclient.New(t).GET(host, path).WithHeader("X-Waf-Score-Probe", "1").ExpectOK(t)
			}

			// A pod that did not take the charges learns of them within the
			// plugin's sync interval, so keep probing until one is marked.
			since := time.Now()
			marked := path + "-after"
			err = testutil.WaitForCondition(ctx, testutil.FastWaitConfig(), func(c context.Context) (bool, error) {
				httpclient.New(t).GET(host, marked).ExpectOK(t)
				logs, err := readHAProxyAccessLog(c, t, since)
				if err != nil {
					return false, err
				}
				return accessLogHasRecord(logs, func(rec map[string]any) bool {
					return rec["path"] == marked && rec["waf_client_penalty"] == "detect"
				}), nil
			})
			require.NoError(t, err, "no unscored request was marked after %d scored ones", scoredRequests)
			return ctx
		})

	testEnv.Test(t, feature.Feature())
}

// TestHapticWAFBodyObservation proves that requestBody.enforcement: detect keeps
// the metadata verdict whatever the body looks like, forwards every request that
// only its body would get refused, and logs what enforcement would have answered.
func TestHapticWAFBodyObservation(t *testing.T) {
	t.Parallel()

	const host = "ingress-haptic-waf-observe.localdev.me"
	form := func(path, body string) *httpclient.Request {
		return httpclient.New(t).GET(host, path).WithMethod(http.MethodPost).
			WithHeader("Content-Type", "application/x-www-form-urlencoded").WithBody(body)
	}
	oversized := "field=" + strings.Repeat("a", 9000)

	feature := features.New("Ingress: a WAF policy denies on metadata and observes bodies").
		Setup(func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			client, err := cfg.NewClient()
			require.NoError(t, err)
			ns := NamespaceForTest(ctx, t, client)
			DumpLogsOnFailure(t, ns)
			newBodyObservationIngress(ctx, t, client, ns, host)
			return ctx
		}).
		Assess("a metadata match is denied whatever the body looks like", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			const attack = "/?other=haptic-waf-query-probe"
			httpclient.New(t).GET(host, attack).ExpectStatus(t, http.StatusForbidden)
			form(attack, "field=benign").ExpectStatus(t, http.StatusForbidden)
			form(attack, oversized).ExpectStatus(t, http.StatusForbidden)
			form(attack, "").WithChunkedBody("field=benign").ExpectStatus(t, http.StatusForbidden)
			return ctx
		}).
		Assess("a request only its body would get refused passes and is logged", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			for path, tc := range map[string]struct {
				request *httpclient.Request
				verdict string
			}{
				"/observe-benign":    {form("/observe-benign", "field=benign"), "allow"},
				"/observe-attack":    {form("/observe-attack", "field=haptic-waf-body-probe"), "waf"},
				"/observe-oversized": {form("/observe-oversized", oversized), "waf_body_too_large"},
				"/observe-chunked":   {form("/observe-chunked", "").WithChunkedBody("field=benign"), "waf_body_chunked"},
			} {
				expectAccessLogRecord(ctx, t, tc.request, func(rec map[string]any) bool {
					return rec["path"] == path && rec["waf_action"] == "allow" && rec["waf_body_verdict"] == tc.verdict
				})
			}
			return ctx
		})

	testEnv.Test(t, feature.Feature())
}

// TestHapticWAFBodyObservationPenalty proves that a score found only in an
// observed body never counts towards the client penalty, while a metadata score
// on the same policy still does.
func TestHapticWAFBodyObservationPenalty(t *testing.T) {
	RequireRateLimitProfile(t)
	// Serial for the same reason as TestHapticWAFClientPenalty.

	const (
		host = "ingress-haptic-waf-observe-penalty.localdev.me"
		// Each would score 5 against the profile's scoreLimit of 10.
		scoredRequests = 8
	)

	feature := features.New("Ingress: observed body scores are not charged to the client").
		Assess("only metadata scores mark the client", func(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
			t.Helper()
			client, err := cfg.NewClient()
			require.NoError(t, err)
			ns := NamespaceForTest(ctx, t, client)
			DumpLogsOnFailure(t, ns)
			newBodyObservationIngress(ctx, t, client, ns, host)

			since := time.Now()
			bodyPath := "/body-scored-" + ns
			for range scoredRequests {
				expectAccessLogRecord(ctx, t,
					httpclient.New(t).GET(host, bodyPath).WithMethod(http.MethodPost).
						WithHeader("Content-Type", "application/x-www-form-urlencoded").
						WithBody("field=haptic-waf-body-score"),
					func(rec map[string]any) bool {
						return rec["path"] == bodyPath && rec["waf_body_score"] == float64(5)
					})
			}
			logs, err := readHAProxyAccessLog(ctx, t, since)
			require.NoError(t, err)
			require.False(t, accessLogHasRecord(logs, func(rec map[string]any) bool {
				return rec["path"] == bodyPath && (rec["waf_client_penalty"] == "detect" || rec["waf_score"] == float64(5))
			}), "a body-only score was charged to the client")

			metadataPath := "/metadata-scored-" + ns
			expectAccessLogRecord(ctx, t,
				httpclient.New(t).GET(host, metadataPath).WithHeader("X-Waf-Score-Probe", "1"),
				func(rec map[string]any) bool {
					return rec["path"] == metadataPath && rec["waf_client_penalty"] == "detect"
				})
			return ctx
		})

	testEnv.Test(t, feature.Feature())
}

func newBodyObservationIngress(ctx context.Context, t *testing.T, client klient.Client, ns, host string) {
	t.Helper()
	backend := NewEchoServerBackend(ctx, t, client, ns)
	NewIngress(ctx, t, client, ns, &IngressSpec{
		Name:           "observe",
		Host:           host,
		BackendService: backend.Service,
		BackendPort:    backend.Port,
		Annotations:    map[string]string{"haproxy-haptic.org/waf-policy": "body-observation"},
	})
	waitForHaproxyIngressWafMap(ctx, t, []string{ns + "/observe deny"})
}

// expectAccessLogRecord repeats request, which must be answered with 200 each
// time, until an access-log record satisfies want.
func expectAccessLogRecord(ctx context.Context, t *testing.T, request *httpclient.Request, want func(map[string]any) bool) {
	t.Helper()
	since := time.Now()
	var lastLogs string
	err := testutil.WaitForCondition(ctx, testutil.FastWaitConfig(), func(ctx context.Context) (bool, error) {
		request.ExpectOK(t)
		logs, err := readHAProxyAccessLog(ctx, t, since)
		if err != nil {
			return false, err
		}
		lastLogs = logs
		return accessLogHasRecord(logs, want), nil
	})
	if err != nil {
		lines := strings.Split(strings.TrimSpace(lastLogs), "\n")
		t.Fatalf("no matching access-log record: %v\nlast records:\n%s", err, strings.Join(lines[max(0, len(lines)-5):], "\n"))
	}
}

// accessLogHasRecord reports whether any JSON access-log record in logs
// satisfies want. Lines carry a pod prefix before the record.
func accessLogHasRecord(logs string, want func(map[string]any) bool) bool {
	for line := range strings.SplitSeq(logs, "\n") {
		start := strings.Index(line, "{")
		if start < 0 {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line[start:]), &rec) == nil && want(rec) {
			return true
		}
	}
	return false
}
