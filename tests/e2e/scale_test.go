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

//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sync/errgroup"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/e2e-framework/klient"
	"sigs.k8s.io/e2e-framework/pkg/envconf"
	"sigs.k8s.io/e2e-framework/pkg/features"

	hapticv1alpha1 "github.com/haproxy-haptic/HAPTIC/pkg/apis/haproxytemplate/v1alpha1"
	"github.com/haproxy-haptic/HAPTIC/pkg/compression"
	coreconfig "github.com/haproxy-haptic/HAPTIC/pkg/core/config"
	hapticclient "github.com/haproxy-haptic/HAPTIC/pkg/generated/clientset/versioned"
	"github.com/haproxy-haptic/HAPTIC/tests/e2e/httpclient"
	"github.com/haproxy-haptic/HAPTIC/tests/testutil"
)

// Scale/performance tier environment variables. The tier is opt-in: the
// nightly-scale CI job sets scaleEnableEnv; ordinary e2e runs (MR pipelines,
// local `make test-e2e`) skip the test entirely.
//
// Sizing arithmetic (why the defaults yield a 10k+ line haproxy.cfg): every
// Ingress backend renders as its own `backend <ns>_<name>_svc_<svc>_<port>`
// stanza (the chart's first_seen dedup keys on the INGRESS name, not the
// Service — see charts/haptic/charts/ingress/library.yaml util-generate-backends-
// ingress), containing a comment line, the backend + guid lines, a
// default-server line, and 10 server-slot lines (base.yaml's util-backend-
// servers default `slots = 10`): >= 14 lines per Ingress. 20 namespaces x 40
// Ingresses = 800 backends x 14+ = 11,200+ lines from Ingress backends alone,
// plus the chart baseline (frontend/global/defaults/spoa sections, ~470
// lines) and 20 Gateway binds + `gw_h_*` route backends on top: ~12k lines at
// defaults — past the project bar of judging config-apply against 10k+ line
// configs. Cross-checked against a reduced-scale smoke run (4x10 Ingresses
// + 4 Gateways + 5 latency probes = 49 Ingress backends): 1,160 rendered
// lines / 125 KB, i.e. ~108 B/line, extrapolating to ~1.3 MB at defaults —
// over the 1 MiB compression threshold, so the defaults also exercise the
// spec.content compression path (decompressed by this tier's waits).
const (
	// scaleEnableEnv gates the whole tier. Must be "1" to run. Also read by
	// TestMain's helmInstallChart, which then raises the controller memory
	// limit (so the RSS budget is measurable instead of the pod OOM-dying at
	// the dev-oriented 512Mi) and pins INFO logging (production-representative
	// measurement; DEBUG log volume at 800+ resources distorts timings).
	scaleEnableEnv = "HAPTIC_E2E_SCALE"
	// scaleNamespacesEnv tunes how many Ingress-bearing namespaces to seed.
	scaleNamespacesEnv = "SCALE_NAMESPACES"
	// scaleIngressPerNSEnv tunes how many Ingresses each namespace gets.
	scaleIngressPerNSEnv = "SCALE_INGRESSES_PER_NS"
	// scaleGatewaysEnv tunes how many Gateways (each with one HTTPRoute) to seed.
	scaleGatewaysEnv = "SCALE_GATEWAYS"
	// scaleSeedWorkersEnv bounds the seeding concurrency (parallel creates).
	scaleSeedWorkersEnv = "SCALE_SEED_WORKERS"

	scaleDefaultNamespaces   = 20
	scaleDefaultIngressPerNS = 40
	scaleDefaultGateways     = 20
	scaleDefaultSeedWorkers  = 8

	// scaleChangeSamples is how many single-change convergence measurements
	// the tier takes at full scale. At 20 the nearest-rank p95 is the
	// second-slowest sample, so one stalled sample no longer is the p95.
	scaleChangeSamples = 20
)

// Budget environment variables (all env-overridable so a one-off run on
// weaker hardware can relax them without a code change) and their defaults.
//
// Rationale for each default:
//
//   - Change p95 <= 3s: create until every HAProxy pod routes the new host.
//     Measured at 0.23-0.28s p95 on a 16-thread desktop (#283), so 3s is
//     ~10x headroom for slower CI runners.
//   - HAProxyCfg publication p95 <= 15s: create until the HAProxyCfg spec
//     carries the change and every pod's status reports it. Until #283 the
//     change latency was read off this object under this same 15s budget.
//   - Seed <= 600s: 820 resources, each admission-webhook-validated (a
//     dry-run render each) and folded into batched reconciles. Measured well
//     under half of this on CI-class hardware; 600s is ~2x headroom. Blowing
//     it means super-linear render/deploy cost in the resource count.
//   - RSS <= 1 GiB: the controller holds the resource stores, the rendered
//     ~1-2 MiB config, parser caches, and per-iteration Prometheus state.
//     At 10k+ lines that measures in the low hundreds of MiB; 1 GiB catches
//     leaks and accidental O(n^2) blowups while staying deployable on
//     ordinary nodes. (TestMain raises the container limit to 2Gi for this
//     tier so the budget is measured, not masked by an OOM kill.)
//   - Compression: not tunable — an invariant. spec.content must be
//     compressed if and only if the rendered config exceeds the configured
//     compressionThreshold (chart/CRD default 1 MiB).
const (
	scaleBudgetChangeP95Env      = "SCALE_BUDGET_CHANGE_P95_SECONDS"
	scaleBudgetPublicationP95Env = "SCALE_BUDGET_PUBLICATION_P95_SECONDS"
	scaleBudgetSeedEnv           = "SCALE_BUDGET_SEED_SECONDS"
	scaleBudgetRSSEnv            = "SCALE_BUDGET_RSS_BYTES"

	scaleDefaultBudgetChangeP95Seconds      = 3
	scaleDefaultBudgetPublicationP95Seconds = 15
	scaleDefaultBudgetSeedSeconds           = 600
	scaleDefaultBudgetRSSBytes              = int64(1) << 30 // 1 GiB
)

// scaleMetricsFile is where the tier writes its flat-key metrics JSON,
// relative to the repo root. The nightly-scale CI job uploads it as an
// always-artifact and trend-compares it against the previous main run.
const scaleMetricsFile = "scale-metrics.json"

// scaleMetricsVersion is bumped whenever a metric keeps its key but changes
// what it measures; scripts/scale-trend.py skips older baselines for it.
// 2: change_convergence_seconds is create -> routed on every pod (#283).
const scaleMetricsVersion = 2

// scaleRoutePollInterval is the per-pod HTTP poll period while waiting for a
// change to route, i.e. the change latency's resolution.
const scaleRoutePollInterval = 20 * time.Millisecond

// TestScale is the scale/performance validation tier: seed a 10k+ line
// haproxy.cfg worth of routing resources, verify the system converges and
// routes, then measure and budget-assert the numbers that matter at scale:
//
//	(a) seed SCALE_NAMESPACES x SCALE_INGRESSES_PER_NS Ingresses (each its
//	    own chart backend) + SCALE_GATEWAYS Gateways with one HTTPRoute each,
//	    with bounded concurrency; wait for FULL convergence (every backend
//	    marker present in the deployed HAProxyCfg content on every HAProxy
//	    pod — one batch condition, not per-Ingress polling); spot-check real
//	    routing on a sample via NodePort (Ingress) and ForwardGateway.
//	(b) measure: seed→converged wall time; then wait for the rendered config
//	    to go still, so latency is sampled from idle rather than from the
//	    tail of the seed storm; single-change convergence latency at full
//	    scale (create 1 Ingress, time create→HTTP 200 from every HAProxy
//	    pod — THE key number — and, separately, create→HAProxyCfg
//	    publication, x20, median/p95); rendered config
//	    line count, HAProxyCfg spec size, compression state; controller
//	    container memory (kubelet stats summary via the apiserver node
//	    proxy — headless, no metrics-server dependency); HAProxy reload
//	    count over the run and render/deploy durations (controller /metrics).
//	(c) assert explicit env-overridable budgets (see the budget block above).
//	(d) write everything to scale-metrics.json (flat keys) in the repo root.
//
// All waits are condition-based via testutil.WaitConfig; assertions are
// convergence contracts or budget bounds, never interleavings — scheduling-
// independent per tests/CLAUDE.md.
//
// Deliberately NOT t.Parallel(): the tier owns the cluster's entire load
// budget; a sibling test mutating resources would distort every measurement.
// The nightly job runs it as the only test in the binary
// (TEST_RUN_PATTERN=TestScale).
func TestScale(t *testing.T) {
	if v, _ := lookupEnv(scaleEnableEnv); v != "1" {
		t.Skipf("%s != 1 — scale/performance tier only runs in the nightly-scale job", scaleEnableEnv)
	}

	namespaceCount := envInt(t, scaleNamespacesEnv, scaleDefaultNamespaces)
	ingressPerNS := envInt(t, scaleIngressPerNSEnv, scaleDefaultIngressPerNS)
	gatewayCount := envInt(t, scaleGatewaysEnv, scaleDefaultGateways)
	seedWorkers := envInt(t, scaleSeedWorkersEnv, scaleDefaultSeedWorkers)
	budgetChangeP95 := time.Duration(envInt(t, scaleBudgetChangeP95Env, scaleDefaultBudgetChangeP95Seconds)) * time.Second
	budgetPublicationP95 := time.Duration(envInt(t, scaleBudgetPublicationP95Env, scaleDefaultBudgetPublicationP95Seconds)) * time.Second
	budgetSeed := time.Duration(envInt(t, scaleBudgetSeedEnv, scaleDefaultBudgetSeedSeconds)) * time.Second
	budgetRSS := envInt64(t, scaleBudgetRSSEnv, scaleDefaultBudgetRSSBytes)
	totalIngresses := namespaceCount * ingressPerNS

	// Evidence preservation: metrics are accumulated into the sink AS they
	// are produced, and this cleanup flushes whatever has been measured if a
	// t.Fatalf aborts the run before the final Assess writes the file (the
	// flush is idempotent, so the happy path's explicit write wins and this
	// becomes a no-op). The CI job uploads scale-metrics.json with
	// `when: always`, so even a failed run ships its partial numbers.
	sink := newScaleMetricsSink()
	sink.set("timestamp", time.Now().UTC().Format(time.RFC3339))
	sink.set("scale_metrics_version", scaleMetricsVersion)
	sink.set("haproxy_version", ChartHAProxyVersion)
	sink.set("scale_namespaces", namespaceCount)
	sink.set("scale_ingresses_per_ns", ingressPerNS)
	sink.set("scale_ingresses_total", totalIngresses)
	sink.set("scale_gateways", gatewayCount)
	sink.set("budget_seed_seconds", budgetSeed.Seconds())
	sink.set("budget_change_p95_seconds", budgetChangeP95.Seconds())
	sink.set("budget_haproxycfg_publication_p95_seconds", budgetPublicationP95.Seconds())
	sink.set("budget_rss_bytes", budgetRSS)
	identity, err := expectedControllerIdentity()
	if err != nil {
		t.Fatalf("controller identity: %v", err)
	}
	sink.set("controller_source_hash", identity.sourceHash)
	sink.set("controller_rollout_id", identity.rolloutID)
	sink.set("controller_binary_sha256", identity.binarySHA256)
	if model := hostCPUModel(); model != "" {
		sink.set("runner_cpu_model", model)
	}
	sink.set("runner_cpu_count", goruntime.NumCPU())
	t.Cleanup(func() {
		path, wrote, err := sink.flush()
		switch {
		case err != nil:
			t.Logf("evidence-preservation flush of %s failed: %v", scaleMetricsFile, err)
		case wrote:
			t.Logf("partial scale metrics flushed to %s (run ended before the final Assess wrote them)", path)
		}
	})

	scenario := &scaleScenario{
		namespaceCount:       namespaceCount,
		ingressPerNS:         ingressPerNS,
		gatewayCount:         gatewayCount,
		seedWorkers:          seedWorkers,
		budgetChangeP95:      budgetChangeP95,
		budgetPublicationP95: budgetPublicationP95,
		budgetSeed:           budgetSeed,
		budgetRSS:            budgetRSS,
		totalIngresses:       totalIngresses,
		sink:                 sink,
	}

	feature := features.New(fmt.Sprintf("Scale tier: %d ns x %d Ingresses + %d Gateways, budget-asserted",
		namespaceCount, ingressPerNS, gatewayCount)).
		Setup(scenario.setup).
		Assess("seed to full convergence within budget-bounded wait", scenario.seed).
		Assess("routing spot-check on a sample", scenario.spotCheck).
		Assess("controller quiesces after the seed storm", scenario.quiesce).
		Assess("single-change convergence latency at full scale", scenario.measureChanges).
		Assess("collect metrics, write scale-metrics.json, assert budgets", scenario.collectMetrics).
		Feature()

	testEnv.Test(t, feature)
}

type scaleScenario struct {
	namespaceCount       int
	ingressPerNS         int
	gatewayCount         int
	seedWorkers          int
	budgetChangeP95      time.Duration
	budgetPublicationP95 time.Duration
	budgetSeed           time.Duration
	budgetRSS            int64
	totalIngresses       int
	sink                 *scaleMetricsSink
	cs                   kubernetes.Interface
	dyn                  dynamic.Interface
	hc                   hapticclient.Interface
	ingressNamespaces    []string
	gatewayNS            string
	probeNS              string
	haproxyReplicas      int
	markers              []string
	sampleIngressHosts   []string
	sampleGateways       []string
	reloadsBefore        map[string]float64
	cpuBefore            map[string]controllerCPUCounter
	cpuWindowStart       time.Time
	seedDuration         time.Duration
	publicationDurations []time.Duration
	routedDurations      []time.Duration
}

// ingressBackendMarker is the chart-emitted backend-name prefix for an
// Ingress (see BackendNameIngress in charts/haptic/charts/ingress/library.yaml:
// `<ns>_<ingressName>_svc_<service>_<portId>`). Matching on the prefix keeps
// the marker independent of port-name resolution details.
func ingressBackendMarker(namespace, ingressName string) string {
	return namespace + "_" + ingressName + "_svc_"
}

// gatewayBackendMarker identifies the HTTPRoute backend names emitted by the chart.
func gatewayBackendMarker(namespace, routeName string) string {
	return "gw_h_" + namespace + "_" + routeName + "_"
}

// createScaleIngress creates one Ingress via the typed client, retrying
// transient failures. Under seed load the admission webhook (which dry-run
// renders the full config per request) can exceed its timeout; a bounded
// retry with backoff absorbs that without hiding persistent failures.
func createScaleIngress(ctx context.Context, cs kubernetes.Interface, namespace string, spec *IngressSpec) error {
	ing := buildIngress(namespace, spec)
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		_, err := cs.NetworkingV1().Ingresses(namespace).Create(ctx, ing, metav1.CreateOptions{})
		if err == nil {
			return nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(attempt) * time.Second):
		}
	}
	return fmt.Errorf("create Ingress %s/%s (3 attempts): %w", namespace, spec.Name, lastErr)
}

// waitAllEchoBackendsReady blocks until every listed namespace's echo-server
// Service has at least one ready endpoint — one condition over the whole
// fleet instead of a sequential per-namespace wait.
func waitAllEchoBackendsReady(ctx context.Context, t *testing.T, client klient.Client, namespaces []string) {
	t.Helper()
	cfg := testutil.FastWaitConfig()
	cfg.Timeout = 3 * time.Minute // dozens of pods on a cold CI node
	pending := map[string]bool{}
	for _, ns := range namespaces {
		pending[ns] = true
	}
	if err := testutil.WaitForConditionWithDescription(ctx, cfg,
		fmt.Sprintf("echo-server endpoints ready in all %d namespaces", len(namespaces)),
		func(ctx context.Context) (bool, error) {
			for ns := range pending {
				if err := serviceHasReadyEndpoint(ctx, client, ns, EchoServerBackend.Service); err != nil {
					return false, fmt.Errorf("%d namespaces pending (e.g. %s: %v)", len(pending), ns, err)
				}
				delete(pending, ns)
			}
			return true, nil
		}); err != nil {
		t.Fatalf("seed backends not ready: %v", err)
	}
}

// waitForMarkersDeployed blocks until a single HAProxyCfg render whose
// (decompressed) content contains EVERY marker has been deployed to at least
// expectedReplicas HAProxy pods, with every reported pod at such a render.
//
// Convergence logic mirrors waitForControllerDeployed's membership test:
// checksums observed to be marker-complete are accumulated across polls (a
// content checksum uniquely identifies a render, so once complete, always
// complete), and pods must sit on one of them. Unlike the ordinary-suite
// helper this one (a) takes the whole marker set in one batch, (b)
// decompresses spec.content when the scale config crosses the compression
// threshold, and (c) takes a caller-owned WaitConfig — seed convergence and
// single-change latency need very different timeout/poll shapes.
func waitForMarkersDeployed(ctx context.Context, hc hapticclient.Interface, expectedReplicas int, markers []string, cfg testutil.WaitConfig, description string) error {
	cfgName := HAProxyConfigName + "-haproxycfg"
	completeChecksums := map[string]struct{}{}
	return testutil.WaitForConditionWithDescription(ctx, cfg, description,
		func(ctx context.Context) (bool, error) {
			obj, err := hc.HaproxyTemplateICV1alpha1().HAProxyCfgs(ControllerNamespace).Get(ctx, cfgName, metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			if obj.Spec.Checksum == "" {
				return false, fmt.Errorf("HAProxyCfg.spec.checksum not populated yet")
			}
			content, err := haproxyCfgContent(obj)
			if err != nil {
				return false, err
			}
			if err := requireConfigMarkers(content, markers); err != nil {
				return false, err
			}
			completeChecksums[obj.Spec.Checksum] = struct{}{}
			deployed := obj.Status.DeployedToPods
			if len(deployed) < expectedReplicas {
				return false, fmt.Errorf("only %d/%d HAProxy pods reported deployed", len(deployed), expectedReplicas)
			}
			for index := range deployed {
				p := &deployed[index]
				if _, ok := completeChecksums[p.Checksum]; !ok {
					return false, fmt.Errorf("pod %s at checksum %q, not yet a marker-complete render (spec %q)",
						p.PodName, p.Checksum, obj.Spec.Checksum)
				}
			}
			return true, nil
		})
}

func requireConfigMarkers(content string, markers []string) error {
	missing := 0
	firstMissing := ""
	for _, marker := range markers {
		if strings.Contains(content, marker) {
			continue
		}
		if firstMissing == "" {
			firstMissing = marker
		}
		missing++
	}
	if missing > 0 {
		return fmt.Errorf("%d/%d markers not yet in rendered config (first missing: %s)", missing, len(markers), firstMissing)
	}
	return nil
}

// haproxyCfgContent returns the HAProxyCfg's rendered content, decompressing
// the zstd+base64 encoding when spec.compressed is set (which the scale
// config legitimately triggers once it crosses the compression threshold).
func haproxyCfgContent(obj *hapticv1alpha1.HAProxyCfg) (string, error) {
	if !obj.Spec.Compressed {
		return obj.Spec.Content, nil
	}
	content, err := compression.Decompress(obj.Spec.Content)
	if err != nil {
		return "", fmt.Errorf("decompress HAProxyCfg content: %w", err)
	}
	return content, nil
}

// compressionThreshold returns the effective HAProxyCfg compression
// threshold: the HAProxyTemplateConfig's configured value, or the compiled
// default when unset — the same resolution the config publisher applies.
func compressionThreshold(ctx context.Context, t *testing.T, hc hapticclient.Interface) int64 {
	t.Helper()
	tc, err := hc.HaproxyTemplateICV1alpha1().HAProxyTemplateConfigs(ControllerNamespace).Get(ctx, HAProxyConfigName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get HAProxyTemplateConfig: %v", err)
	}
	if v := tc.Spec.Controller.ConfigPublishing.CompressionThreshold; v > 0 {
		return v
	}
	return coreconfig.DefaultCompressionThreshold
}

// controllerResourceUsage reads memory and cumulative CPU from the kubelet
// stats summary API through the apiserver's node proxy. It needs neither
// metrics-server nor exec access to the shell-less controller image.
type controllerPodRuntime struct {
	nodeName     string
	podUID       string
	containerID  string
	restartCount int32
}

type controllerCPUCounter struct {
	seconds      float64
	podUID       string
	containerID  string
	restartCount int32
}

type kubeletContainerStats struct {
	Name string `json:"name"`
	CPU  struct {
		UsageCoreNanoSeconds *uint64 `json:"usageCoreNanoSeconds"`
	} `json:"cpu"`
	Memory struct {
		WorkingSetBytes *uint64 `json:"workingSetBytes"`
		RSSBytes        *uint64 `json:"rssBytes"`
	} `json:"memory"`
}

type kubeletPodStats struct {
	PodRef struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
	} `json:"podRef"`
	Containers []kubeletContainerStats `json:"containers"`
}

type controllerStatsSnapshot struct {
	cpuSeconds    map[string]float64
	workingSets   map[string]uint64
	rssValues     map[string]uint64
	maxWorkingSet uint64
	maxRSS        uint64
}

func (s *controllerStatsSnapshot) addPods(pods []kubeletPodStats, selected map[string]bool) {
	for _, pod := range pods {
		if pod.PodRef.Namespace != ControllerNamespace || !selected[pod.PodRef.Name] {
			continue
		}
		for i := range pod.Containers {
			container := &pod.Containers[i]
			if container.Name == "controller" {
				s.addContainer(pod.PodRef.Name, container)
			}
		}
	}
}

func (s *controllerStatsSnapshot) addContainer(pod string, c *kubeletContainerStats) {
	if c.Memory.WorkingSetBytes != nil {
		s.workingSets[pod] = *c.Memory.WorkingSetBytes
		s.maxWorkingSet = max(s.maxWorkingSet, *c.Memory.WorkingSetBytes)
	}
	if c.Memory.RSSBytes != nil {
		s.rssValues[pod] = *c.Memory.RSSBytes
		s.maxRSS = max(s.maxRSS, *c.Memory.RSSBytes)
	}
	if c.CPU.UsageCoreNanoSeconds != nil {
		s.cpuSeconds[pod] = float64(*c.CPU.UsageCoreNanoSeconds) / float64(time.Second)
	}
}

func (s *controllerStatsSnapshot) requireComplete(expectedPods int) error {
	for _, field := range []struct {
		name  string
		count int
	}{
		{"working-set", len(s.workingSets)},
		{"RSS", len(s.rssValues)},
		{"CPU", len(s.cpuSeconds)},
	} {
		if field.count != expectedPods {
			return fmt.Errorf("kubelet stats summary carried %s data for %d of %d controller pods", field.name, field.count, expectedPods)
		}
	}
	return nil
}

func controllerResourceUsage(
	ctx context.Context,
	t *testing.T,
	cs kubernetes.Interface,
) (workingSet, rss uint64, cpuCounters map[string]controllerCPUCounter) {
	t.Helper()
	runtimes := controllerPodRuntimes(ctx, t, cs)
	pods := make(map[string]bool, len(runtimes))
	// Synthetic scale nodes have no kubelet; proxy only real controller hosts.
	nodeSet := map[string]bool{}
	for pod, runtime := range runtimes {
		pods[pod] = true
		nodeSet[runtime.nodeName] = true
	}
	nodes := make([]string, 0, len(nodeSet))
	for node := range nodeSet {
		nodes = append(nodes, node)
	}
	sort.Strings(nodes)
	stats := controllerStatsSnapshot{
		cpuSeconds:  map[string]float64{},
		workingSets: map[string]uint64{},
		rssValues:   map[string]uint64{},
	}
	for _, node := range nodes {
		raw, err := cs.CoreV1().RESTClient().Get().
			Resource("nodes").Name(node).
			SubResource("proxy").Suffix("stats/summary").
			DoRaw(ctx)
		if err != nil {
			t.Fatalf("kubelet stats summary for node %s: %v", node, err)
		}
		var summary struct {
			Pods []kubeletPodStats `json:"pods"`
		}
		if err := json.Unmarshal(raw, &summary); err != nil {
			t.Fatalf("decode stats summary for node %s: %v", node, err)
		}
		stats.addPods(summary.Pods, pods)
	}
	if err := stats.requireComplete(len(pods)); err != nil {
		t.Fatal(err)
	}
	currentRuntimes := controllerPodRuntimes(ctx, t, cs)
	if err := controllerPodRuntimesEqual(runtimes, currentRuntimes); err != nil {
		t.Fatalf("controller runtime changed during kubelet stats snapshot: %v", err)
	}
	cpuCounters = make(map[string]controllerCPUCounter, len(stats.cpuSeconds))
	for pod, seconds := range stats.cpuSeconds {
		runtime := runtimes[pod]
		cpuCounters[pod] = controllerCPUCounter{
			seconds:      seconds,
			podUID:       runtime.podUID,
			containerID:  runtime.containerID,
			restartCount: runtime.restartCount,
		}
	}
	return stats.maxWorkingSet, stats.maxRSS, cpuCounters
}

// controllerPodNames returns the current controller pod names as a set.
func controllerPodNames(ctx context.Context, t *testing.T, cs kubernetes.Interface) map[string]bool {
	t.Helper()
	runtimes := controllerPodRuntimes(ctx, t, cs)
	names := make(map[string]bool, len(runtimes))
	for pod := range runtimes {
		names[pod] = true
	}
	return names
}

func controllerPodRuntimes(ctx context.Context, t *testing.T, cs kubernetes.Interface) map[string]controllerPodRuntime {
	t.Helper()
	list, err := cs.CoreV1().Pods(ControllerNamespace).List(ctx, metav1.ListOptions{
		LabelSelector: LabelSelectorController,
	})
	if err != nil {
		t.Fatalf("list controller pods: %v", err)
	}
	if len(list.Items) == 0 {
		t.Fatalf("no controller pods match %q", LabelSelectorController)
	}
	runtimes := map[string]controllerPodRuntime{}
	for i := range list.Items {
		pod := &list.Items[i]
		if pod.Spec.NodeName == "" {
			t.Fatalf("controller pod %s is not scheduled", pod.Name)
		}
		var runtime *controllerPodRuntime
		for index := range pod.Status.ContainerStatuses {
			status := &pod.Status.ContainerStatuses[index]
			if status.Name != "controller" {
				continue
			}
			if status.ContainerID == "" {
				t.Fatalf("controller pod %s has no container ID", pod.Name)
			}
			value := controllerPodRuntime{
				nodeName:     pod.Spec.NodeName,
				podUID:       string(pod.UID),
				containerID:  status.ContainerID,
				restartCount: status.RestartCount,
			}
			runtime = &value
			break
		}
		if runtime == nil {
			t.Fatalf("controller pod %s has no controller container status", pod.Name)
		}
		runtimes[pod.Name] = *runtime
	}
	return runtimes
}

func controllerPodRuntimesEqual(before, after map[string]controllerPodRuntime) error {
	if len(before) != len(after) {
		return fmt.Errorf("pod count changed: %d before, %d after", len(before), len(after))
	}
	for pod, want := range before {
		got, ok := after[pod]
		if !ok {
			return fmt.Errorf("pod %s was replaced", pod)
		}
		if got != want {
			return fmt.Errorf("pod %s runtime changed", pod)
		}
	}
	return nil
}

func parseUnlabelledMetrics(body string) map[string]float64 {
	out := map[string]float64{}
	for _, line := range strings.Split(body, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || strings.ContainsRune(fields[0], '{') {
			continue
		}
		if v, err := strconv.ParseFloat(fields[1], 64); err == nil {
			out[fields[0]] = v
		}
	}
	return out
}

func scrapeControllerMetricsBody(ctx context.Context, cs kubernetes.Interface, pod string) (string, error) {
	body, err := cs.CoreV1().Pods(ControllerNamespace).ProxyGet(
		"http", pod, strconv.Itoa(ControllerMetricsPort), "/metrics", nil,
	).DoRaw(ctx)
	if err != nil {
		return "", fmt.Errorf("scrape %s/metrics: %w", pod, err)
	}
	return string(body), nil
}

// snapshotReloadCounters reads haptic_haproxy_reloads_total from every
// controller pod (only the leader increments it, but which pod leads can
// change between snapshots). Per-pod scrape failures are tolerated — a
// follower whose metrics server isn't up yet must not fail the run — but at
// least one pod must answer.
func snapshotReloadCounters(ctx context.Context, t *testing.T, cs kubernetes.Interface) map[string]float64 {
	t.Helper()
	snapshot := map[string]float64{}
	scraped := 0
	for pod := range controllerPodNames(ctx, t, cs) {
		reloads, err := labelledMetricSum(ctx, cs, pod, "haptic_haproxy_reloads_total")
		if err != nil {
			t.Logf("reload-counter snapshot: %v (tolerated)", err)
			continue
		}
		scraped++
		snapshot[pod] = reloads
	}
	if scraped == 0 {
		t.Fatalf("reload-counter snapshot: no controller pod's /metrics was reachable")
	}
	return snapshot
}

// reloadCounterDelta is soft evidence: a pod replacement or registry reset
// can undercount, so the trend metric is clamped and never gates the run.
func reloadCounterDelta(before, after map[string]float64) float64 {
	var sumBefore, sumAfter float64
	for _, v := range before {
		sumBefore += v
	}
	for _, v := range after {
		sumAfter += v
	}
	if delta := sumAfter - sumBefore; delta > 0 {
		return delta
	}
	return 0
}

func controllerCPUSecondsDelta(before, after map[string]controllerCPUCounter) (float64, error) {
	if len(before) != len(after) {
		return 0, fmt.Errorf("pod count changed: %d before, %d after", len(before), len(after))
	}
	var delta float64
	for pod, start := range before {
		end, ok := after[pod]
		if !ok {
			return 0, fmt.Errorf("pod %s was replaced", pod)
		}
		if end.podUID != start.podUID {
			return 0, fmt.Errorf("pod %s UID changed", pod)
		}
		if end.containerID != start.containerID {
			return 0, fmt.Errorf("pod %s container changed", pod)
		}
		if end.restartCount != start.restartCount {
			return 0, fmt.Errorf("pod %s restart count changed", pod)
		}
		if end.seconds < start.seconds {
			return 0, fmt.Errorf("pod %s CPU counter reset", pod)
		}
		delta += end.seconds - start.seconds
	}
	return delta, nil
}

func stableCPUCounters(seconds map[string]float64) map[string]controllerCPUCounter {
	counters := make(map[string]controllerCPUCounter, len(seconds))
	for pod, value := range seconds {
		counters[pod] = controllerCPUCounter{
			seconds:     value,
			podUID:      "pod-" + pod,
			containerID: "container-" + pod,
		}
	}
	return counters
}

func controllerRuntimeIdentities(counters map[string]controllerCPUCounter) map[string]controllerRuntimeIdentity {
	runtimes := make(map[string]controllerRuntimeIdentity, len(counters))
	for pod, counter := range counters {
		runtimes[pod] = controllerRuntimeIdentity{
			podUID:       counter.podUID,
			containerID:  counter.containerID,
			restartCount: counter.restartCount,
		}
	}
	return runtimes
}

func TestControllerCPUSecondsDelta(t *testing.T) {
	tests := []struct {
		name       string
		before     map[string]controllerCPUCounter
		after      map[string]controllerCPUCounter
		want       float64
		wantErrSub string
	}{
		{name: "sum replicas", before: stableCPUCounters(map[string]float64{"a": 1, "b": 2}), after: stableCPUCounters(map[string]float64{"a": 1.5, "b": 3.5}), want: 2},
		{name: "pod count changed", before: stableCPUCounters(map[string]float64{"a": 1}), after: stableCPUCounters(map[string]float64{"a": 2, "b": 1}), wantErrSub: "pod count changed"},
		{name: "pod replaced", before: stableCPUCounters(map[string]float64{"a": 1}), after: stableCPUCounters(map[string]float64{"b": 2}), wantErrSub: "pod a was replaced"},
		{name: "pod UID changed", before: stableCPUCounters(map[string]float64{"a": 1}), after: map[string]controllerCPUCounter{"a": {seconds: 2, podUID: "other", containerID: "container-a"}}, wantErrSub: "UID changed"},
		{name: "container changed", before: stableCPUCounters(map[string]float64{"a": 1}), after: map[string]controllerCPUCounter{"a": {seconds: 2, podUID: "pod-a", containerID: "other"}}, wantErrSub: "container changed"},
		{name: "restart count changed", before: stableCPUCounters(map[string]float64{"a": 1}), after: map[string]controllerCPUCounter{"a": {seconds: 2, podUID: "pod-a", containerID: "container-a", restartCount: 1}}, wantErrSub: "restart count changed"},
		{name: "counter reset", before: stableCPUCounters(map[string]float64{"a": 2}), after: stableCPUCounters(map[string]float64{"a": 1}), wantErrSub: "CPU counter reset"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := controllerCPUSecondsDelta(tt.before, tt.after)
			if tt.wantErrSub != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErrSub) {
					t.Fatalf("controllerCPUSecondsDelta() error = %v, want substring %q", err, tt.wantErrSub)
				}
				return
			}
			if err != nil {
				t.Fatalf("controllerCPUSecondsDelta() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("controllerCPUSecondsDelta() = %v, want %v", got, tt.want)
			}
		})
	}
}

// histogramSnapshot is one Prometheus histogram summed across pods.
// cumulative maps each bucket's upper bound (le, +Inf included) to its
// cumulative count.
type histogramSnapshot struct {
	sum, count float64
	cumulative map[float64]float64
}

func scrapeHistogram(ctx context.Context, cs kubernetes.Interface, name, selector string, leaderOnly bool) (histogramSnapshot, error) {
	list, err := cs.CoreV1().Pods(ControllerNamespace).List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return histogramSnapshot{}, fmt.Errorf("list histogram sources: %w", err)
	}
	var total histogramSnapshot
	for i := range list.Items {
		pod := &list.Items[i]
		if pod.DeletionTimestamp != nil {
			return histogramSnapshot{}, fmt.Errorf("histogram source %s is terminating", pod.Name)
		}
		body, err := scrapeControllerMetricsBody(ctx, cs, pod.Name)
		if err != nil {
			return histogramSnapshot{}, err
		}
		if leaderOnly && parseUnlabelledMetrics(body)["haptic_leader_election_is_leader"] != 1 {
			continue
		}
		if err := total.add(body, name); err != nil {
			return histogramSnapshot{}, fmt.Errorf("histogram %s on %s: %w", name, pod.Name, err)
		}
	}
	if total.count == 0 {
		return histogramSnapshot{}, fmt.Errorf("histogram %s has no observations from %s", name, selector)
	}
	return total, nil
}

// add folds one pod's exposition of the unlabelled histogram name into h.
func (h *histogramSnapshot) add(body, name string) error {
	if h.cumulative == nil {
		h.cumulative = map[float64]float64{}
	}
	bucketPrefix := name + `_bucket{le="`
	for _, line := range strings.Split(body, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		value, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			continue
		}
		switch {
		case fields[0] == name+"_sum":
			h.sum += value
		case fields[0] == name+"_count":
			h.count += value
		case strings.HasPrefix(fields[0], bucketPrefix):
			le, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimPrefix(fields[0], bucketPrefix), `"}`), 64)
			if err != nil {
				return fmt.Errorf("parse bucket %q: %w", fields[0], err)
			}
			h.cumulative[le] += value
		}
	}
	return nil
}

func (h histogramSnapshot) average() float64 {
	return h.sum / h.count
}

// quantile interpolates linearly within the bucket holding rank q, as
// Prometheus's histogram_quantile does. A rank in the +Inf bucket reports
// the largest finite bound, so the true value is at least that.
func (h histogramSnapshot) quantile(q float64) float64 {
	bounds := make([]float64, 0, len(h.cumulative))
	for le := range h.cumulative {
		bounds = append(bounds, le)
	}
	sort.Float64s(bounds)
	rank := q * h.count
	lower, below := 0.0, 0.0
	for _, le := range bounds {
		count := h.cumulative[le]
		if count >= rank {
			if math.IsInf(le, 1) {
				return lower
			}
			if count == below {
				return le
			}
			return lower + (le-lower)*(rank-below)/(count-below)
		}
		lower, below = le, count
	}
	return lower
}

func TestHistogramSnapshotQuantile(t *testing.T) {
	const exposition = `# TYPE h histogram
h_bucket{le="1"} 50
h_bucket{le="5"} 90
h_bucket{le="10"} 98
h_bucket{le="+Inf"} 100
h_sum 300
h_count 100
`
	var h histogramSnapshot
	for range 2 {
		if err := h.add(exposition, "h"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		q, want float64
	}{
		{q: 0.25, want: 0.5},
		{q: 0.70, want: 3},
		{q: 0.95, want: 8.125},
		{q: 0.99, want: 10},
	} {
		if got := h.quantile(tt.q); math.Abs(got-tt.want) > 1e-9 {
			t.Errorf("quantile(%v) = %v, want %v", tt.q, got, tt.want)
		}
	}
	if got := h.average(); got != 3 {
		t.Errorf("average() = %v, want 3", got)
	}
}

// scaleMetricsSink accumulates the tier's flat-key metrics AS they are
// produced (seed duration right after convergence, each latency sample when
// measured, config stats when fetched) so that a t.Fatalf anywhere mid-run
// still leaves a partial scale-metrics.json with everything measured up to
// that point. TestScale registers a t.Cleanup that flushes the current state;
// the final Assess flushes explicitly and the flush is idempotent, so the
// cleanup is a no-op on the happy path.
type scaleMetricsSink struct {
	mu      sync.Mutex
	values  map[string]any
	written bool
}

func newScaleMetricsSink() *scaleMetricsSink {
	return &scaleMetricsSink{values: map[string]any{}}
}

// set records one metric under the sink's lock.
func (s *scaleMetricsSink) set(key string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = value
}

// flush writes the accumulated metrics as indented JSON to scale-metrics.json
// in the repo root (= CI project dir, where the job's artifacts:paths picks
// it up). Idempotent: only the first call writes; wrote reports whether THIS
// call performed the write.
func (s *scaleMetricsSink) flush() (path string, wrote bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	root, err := repoRoot()
	if err != nil {
		return "", false, fmt.Errorf("locate repo root for %s: %w", scaleMetricsFile, err)
	}
	path = filepath.Join(root, scaleMetricsFile)
	if s.written {
		return path, false, nil
	}
	data, err := json.MarshalIndent(s.values, "", "  ")
	if err != nil {
		return path, false, fmt.Errorf("marshal scale metrics: %w", err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return path, false, fmt.Errorf("write %s: %w", path, err)
	}
	s.written = true
	return path, true, nil
}

func hostCPUModel() string {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return ""
	}
	return testutil.CPUModel(data)
}

// durationPercentile returns the nearest-rank percentile of the samples.
func durationPercentile(samples []time.Duration, pct int) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]time.Duration{}, samples...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	rank := (pct*len(sorted) + 99) / 100
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

// round2 rounds to two decimals so the metrics JSON stays legible.
func round2(v float64) float64 {
	return float64(int64(v*100+0.5)) / 100
}

// envInt64 mirrors envInt for int64-sized values (byte budgets).
func envInt64(t *testing.T, key string, def int64) int64 {
	t.Helper()
	n, err := parseEnvInt64(key, def)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// envInt64OrDefault is envInt64 without a *testing.T, for TestMain — which
// needs the same budget the assertion will use in order to aim GOMEMLIMIT at
// it, and has no t to fail on. A malformed value falls back to the default
// rather than aborting the suite; the assertion re-parses it and reports the
// error properly.
func envInt64OrDefault(key string, def int64) int64 {
	n, err := parseEnvInt64(key, def)
	if err != nil {
		return def
	}
	return n
}

func parseEnvInt64(key string, def int64) (int64, error) {
	v, ok := lookupEnv(key)
	if !ok || v == "" {
		return def, nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s=%q: want a positive integer", key, v)
	}
	return n, nil
}

func (s *scaleScenario) setup(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	t.Helper()
	client, err := cfg.NewClient()
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	s.cs, err = newClientsetForE2E(client.RESTConfig())
	if err != nil {
		t.Fatalf("build clientset: %v", err)
	}
	s.dyn, err = newDynamicForE2E(client.RESTConfig())
	if err != nil {
		t.Fatalf("build dynamic client: %v", err)
	}
	s.hc, err = hapticclient.NewForConfig(client.RESTConfig())
	if err != nil {
		t.Fatalf("build haptic clientset: %v", err)
	}

	s.haproxyReplicas, err = discoverHAProxyReplicaCount(ctx, client)
	if err != nil {
		t.Fatalf("discover HAProxy replica count: %v", err)
	}
	s.sink.set("haproxy_replicas", s.haproxyReplicas)

	// Probe namespace: hosts the single-change latency Ingresses. The
	// only namespace worth per-test log capture — the 20+ seed
	// namespaces would just multiply identical dumps (the CI
	// after_script captures suite-level controller/HAProxy logs).
	s.probeNS = NamespaceForTest(ctx, t, client)
	DumpLogsOnFailure(t, s.probeNS)
	NewEchoServerBackend(ctx, t, client, s.probeNS)

	// Seed namespaces: create them all plus their echo backends
	// WITHOUT waiting per-namespace, then wait for every backend's
	// endpoint in one condition. This is fixture bring-up (pod
	// scheduling + image start), deliberately outside the measured
	// seed window — the system under test is haptic, not kubelet.
	for i := 0; i < s.namespaceCount; i++ {
		ns := NamespaceForTest(ctx, t, client)
		if err := applyEchoServerBackend(ctx, client, ns); err != nil {
			t.Fatalf("seed namespace %s: %v", ns, err)
		}
		s.ingressNamespaces = append(s.ingressNamespaces, ns)
	}
	s.gatewayNS = NamespaceForTest(ctx, t, client)
	if err := applyEchoServerBackend(ctx, client, s.gatewayNS); err != nil {
		t.Fatalf("gateway namespace %s: %v", s.gatewayNS, err)
	}
	waitAllEchoBackendsReady(ctx, t, client, append(append([]string{}, s.ingressNamespaces...), s.gatewayNS))

	// Snapshot before seed so both seed and latency probes contribute.
	s.reloadsBefore = snapshotReloadCounters(ctx, t, s.cs)
	_, _, s.cpuBefore = controllerResourceUsage(ctx, t, s.cs)
	s.cpuWindowStart = time.Now()
	return ctx
}

func (s *scaleScenario) seed(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	t.Helper()
	seedStart := time.Now()

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(s.seedWorkers)
	s.queueIngresses(gctx, g)
	s.queueGateways(gctx, g)
	if err := g.Wait(); err != nil {
		t.Fatalf("seeding failed: %v", err)
	}
	t.Logf("seeded %d Ingresses across %d namespaces + %d Gateways in %s (creates only)",
		s.totalIngresses, s.namespaceCount, s.gatewayCount, time.Since(seedStart).Round(time.Second))

	waitCfg := testutil.WaitConfig{
		InitialInterval: time.Second,
		MaxInterval:     3 * time.Second,
		Timeout:         s.budgetSeed + s.budgetSeed/2,
		Multiplier:      1.2,
	}
	if err := waitForMarkersDeployed(ctx, s.hc, s.haproxyReplicas, s.markers, waitCfg,
		fmt.Sprintf("all %d backend markers deployed to %d HAProxy pods", len(s.markers), s.haproxyReplicas)); err != nil {
		t.Fatalf("seed convergence: %v", err)
	}
	s.seedDuration = time.Since(seedStart)
	s.sink.set("seed_to_converged_seconds", round2(s.seedDuration.Seconds()))
	t.Logf("seed -> full convergence: %s", s.seedDuration.Round(time.Millisecond))
	return ctx
}

func (s *scaleScenario) queueIngresses(gctx context.Context, g *errgroup.Group) {
	for nsIdx, ns := range s.ingressNamespaces {
		for i := 0; i < s.ingressPerNS; i++ {
			name := fmt.Sprintf("ing-%03d", i)
			host := fmt.Sprintf("s%02d-i%03d.scale.localdev.me", nsIdx, i)
			s.markers = append(s.markers, ingressBackendMarker(ns, name))
			g.Go(func() error {
				return createScaleIngress(gctx, s.cs, ns, &IngressSpec{
					Name:           name,
					Host:           host,
					BackendService: EchoServerBackend.Service,
					BackendPort:    EchoServerBackend.Port,
				})
			})
			switch {
			case nsIdx == 0 && i == 0,
				nsIdx == len(s.ingressNamespaces)/2 && i == s.ingressPerNS/2,
				nsIdx == len(s.ingressNamespaces)-1 && i == s.ingressPerNS-1:
				s.sampleIngressHosts = append(s.sampleIngressHosts, host)
			}
		}
	}
}

func (s *scaleScenario) queueGateways(gctx context.Context, g *errgroup.Group) {
	for gi := 0; gi < s.gatewayCount; gi++ {
		gwName := fmt.Sprintf("gw-%02d", gi)
		host := fmt.Sprintf("%s.scale.localdev.me", gwName)
		s.markers = append(s.markers, gatewayBackendMarker(s.gatewayNS, gwName))
		if gi == 0 || gi == s.gatewayCount-1 {
			s.sampleGateways = append(s.sampleGateways, gwName)
		}
		g.Go(func() error {
			if err := createChurnGateway(gctx, s.dyn, s.gatewayNS, gwName); err != nil {
				return fmt.Errorf("create Gateway %s/%s: %w", s.gatewayNS, gwName, err)
			}
			if err := createChurnHTTPRoute(gctx, s.dyn, s.gatewayNS, gwName, host); err != nil {
				return fmt.Errorf("create HTTPRoute %s/%s: %w", s.gatewayNS, gwName, err)
			}
			return nil
		})
	}
}

func (s *scaleScenario) spotCheck(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	t.Helper()
	for _, host := range s.sampleIngressHosts {
		resp := httpclient.New(t).GET(host, "/").ExpectOK(t)
		if resp.Echo == nil {
			t.Fatalf("spot-check %s: expected echo-server JSON, got %d bytes", host, len(resp.Body))
		}
	}
	for _, gw := range s.sampleGateways {
		fwd := ForwardGateway(ctx, t, s.gatewayNS, gw, 80)
		host := fmt.Sprintf("%s.scale.localdev.me", gw)
		resp := httpclient.ForForwarded(t, fwd.HTTPPort, 0).GET(host, "/").ExpectOK(t)
		if resp.Echo == nil {
			t.Fatalf("spot-check Gateway %s: expected echo-server JSON, got %d bytes", gw, len(resp.Body))
		}
	}
	return ctx
}

func (s *scaleScenario) quiesce(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	t.Helper()
	// The last marker landing does not mean the controller is idle:
	// Gateway status write-back is itself a watched input, so seeding
	// keeps triggering renders after convergence. A latency sample
	// taken here measures the tail of that storm, not a single change
	// — which is what the p95 budget is about. Gate on the rendered
	// config going still, so every sample starts from idle.
	const stableFor = 5 * time.Second
	cfgName := HAProxyConfigName + "-haproxycfg"
	var (
		lastRV      string
		stableSince time.Time
	)
	quiesceStart := time.Now()
	quiesceWait := testutil.WaitConfig{
		InitialInterval: 500 * time.Millisecond,
		MaxInterval:     time.Second,
		Timeout:         2 * time.Minute,
		Multiplier:      1.0,
	}
	if err := testutil.WaitForConditionWithDescription(ctx, quiesceWait,
		fmt.Sprintf("HAProxyCfg resourceVersion stable for %s", stableFor),
		func(ctx context.Context) (bool, error) {
			obj, err := s.hc.HaproxyTemplateICV1alpha1().HAProxyCfgs(ControllerNamespace).
				Get(ctx, cfgName, metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			now := time.Now()
			if obj.ResourceVersion != lastRV {
				lastRV = obj.ResourceVersion
				stableSince = now
				return false, fmt.Errorf("still re-rendering (resourceVersion %s)", obj.ResourceVersion)
			}
			return now.Sub(stableSince) >= stableFor, nil
		}); err != nil {
		t.Fatalf("controller never went quiescent after seeding: %v", err)
	}
	quiesceDuration := time.Since(quiesceStart)
	s.sink.set("post_seed_quiesce_seconds", round2(quiesceDuration.Seconds()))
	t.Logf("post-seed quiescence reached in %s", quiesceDuration.Round(time.Millisecond))
	return ctx
}

// forwardHAProxyPods opens one port-forward per ready HAProxy pod, so a change
// is probed on every replica rather than on whichever one a Service picks.
func (s *scaleScenario) forwardHAProxyPods(ctx context.Context, t *testing.T) map[string]*httpclient.Client {
	t.Helper()
	list, err := s.cs.CoreV1().Pods(ControllerNamespace).List(ctx, metav1.ListOptions{LabelSelector: LabelSelectorHAProxy})
	if err != nil {
		t.Fatalf("list HAProxy pods: %v", err)
	}
	clients := map[string]*httpclient.Client{}
	for i := range list.Items {
		pod := &list.Items[i]
		if pod.DeletionTimestamp != nil || !podReady(pod) {
			continue
		}
		fwd := ForwardPod(t, pod.Name, 80)
		clients[pod.Name] = httpclient.ForForwarded(t, fwd.HTTPPort, 0)
	}
	if len(clients) != s.haproxyReplicas {
		t.Fatalf("forwarded %d ready HAProxy pods, want %d", len(clients), s.haproxyReplicas)
	}
	return clients
}

// waitRouted polls host through one pod's tunnel until the echo backend
// answers. Each poll dials anew so it never rides a keep-alive connection
// pinned to a HAProxy worker that predates the change.
func waitRouted(ctx context.Context, client *httpclient.Client, host string) (time.Time, error) {
	ticker := time.NewTicker(scaleRoutePollInterval)
	defer ticker.Stop()
	var last string
	for {
		resp, err := client.GET(host, "/").Do(ctx)
		client.CloseIdleConnections()
		switch {
		case err == nil && resp.Status == 200 && resp.Echo != nil:
			return time.Now(), nil
		case err != nil:
			last = err.Error()
		default:
			last = fmt.Sprintf("HTTP %d", resp.Status)
		}
		select {
		case <-ctx.Done():
			return time.Time{}, fmt.Errorf("%s not routed (last: %s): %w", host, last, ctx.Err())
		case <-ticker.C:
		}
	}
}

// waitChangeSample returns when the probe Ingress name last started routing
// on any pod and when the HAProxyCfg showed it on every pod.
func (s *scaleScenario) waitChangeSample(
	ctx context.Context, pods map[string]*httpclient.Client, name, host string, timeout time.Duration,
) (routedAt, publishedAt time.Time, err error) {
	sampleCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	g, gctx := errgroup.WithContext(sampleCtx)
	var routedMu sync.Mutex
	for pod, client := range pods {
		g.Go(func() error {
			at, err := waitRouted(gctx, client, host)
			if err != nil {
				return fmt.Errorf("pod %s: %w", pod, err)
			}
			routedMu.Lock()
			defer routedMu.Unlock()
			if at.After(routedAt) {
				routedAt = at
			}
			return nil
		})
	}
	g.Go(func() error {
		// Same poll shape as before #283, so the series continues.
		waitCfg := testutil.WaitConfig{
			InitialInterval: 100 * time.Millisecond,
			MaxInterval:     500 * time.Millisecond,
			Timeout:         timeout,
			Multiplier:      1.3,
		}
		if err := waitForMarkersDeployed(gctx, s.hc, s.haproxyReplicas,
			[]string{ingressBackendMarker(s.probeNS, name)}, waitCfg,
			fmt.Sprintf("probe Ingress %s published in HAProxyCfg for all HAProxy pods", name)); err != nil {
			return err
		}
		publishedAt = time.Now()
		return nil
	})
	err = g.Wait()
	return routedAt, publishedAt, err
}

func (s *scaleScenario) measureChanges(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	t.Helper()
	// Capped well past both budgets so a slow sample is MEASURED and fails
	// the budget assert with its real value instead of dying in the wait.
	perSampleTimeout := max(2*time.Minute, 4*s.budgetChangeP95, 4*s.budgetPublicationP95)
	pods := s.forwardHAProxyPods(ctx, t)
	for k := 1; k <= scaleChangeSamples; k++ {
		name := fmt.Sprintf("probe-%d", k)
		host := fmt.Sprintf("scale-probe-%d.localdev.me", k)
		start := time.Now()
		createErr := createScaleIngress(ctx, s.cs, s.probeNS, &IngressSpec{
			Name:           name,
			Host:           host,
			BackendService: EchoServerBackend.Service,
			BackendPort:    EchoServerBackend.Port,
		})
		admissionDur := time.Since(start)
		s.sink.set(fmt.Sprintf("change_admission_seconds_sample_%d", k), round2(admissionDur.Seconds()))
		if createErr != nil {
			t.Fatalf("latency sample %d: %v", k, createErr)
		}

		routedAt, publishedAt, err := s.waitChangeSample(ctx, pods, name, host, perSampleTimeout)
		if err != nil {
			t.Fatalf("latency sample %d: %v", k, err)
		}

		routedDur := routedAt.Sub(start)
		publicationDur := publishedAt.Sub(start)
		s.routedDurations = append(s.routedDurations, routedDur)
		s.publicationDurations = append(s.publicationDurations, publicationDur)
		// Record the sample and the running aggregates immediately so
		// an abort mid-loop still ships every measured sample.
		s.sink.set(fmt.Sprintf("change_post_admission_seconds_sample_%d", k), round2((routedDur - admissionDur).Seconds()))
		s.sink.set(fmt.Sprintf("change_convergence_seconds_sample_%d", k), round2(routedDur.Seconds()))
		s.sink.set("change_convergence_seconds_median", round2(durationPercentile(s.routedDurations, 50).Seconds()))
		s.sink.set("change_convergence_seconds_p95", round2(durationPercentile(s.routedDurations, 95).Seconds()))
		s.sink.set(fmt.Sprintf("haproxycfg_publication_seconds_sample_%d", k), round2(publicationDur.Seconds()))
		s.sink.set("haproxycfg_publication_seconds_median", round2(durationPercentile(s.publicationDurations, 50).Seconds()))
		s.sink.set("haproxycfg_publication_seconds_p95", round2(durationPercentile(s.publicationDurations, 95).Seconds()))
		t.Logf("latency sample %d: admission %s, create->routed on all %d pods %s, create->HAProxyCfg published %s",
			k, admissionDur.Round(time.Millisecond), len(pods), routedDur.Round(time.Millisecond), publicationDur.Round(time.Millisecond))
	}
	return ctx
}

func (s *scaleScenario) collectMetrics(ctx context.Context, t *testing.T, cfg *envconf.Config) context.Context {
	t.Helper()
	changeMedian := durationPercentile(s.routedDurations, 50)
	changeP95 := durationPercentile(s.routedDurations, 95)
	publicationP95 := durationPercentile(s.publicationDurations, 95)

	// Final rendered-config shape, straight from the HAProxyCfg CR.
	// Each measurement lands in the sink the moment it exists, so a
	// Fatal on a later step still preserves the earlier ones.
	cfgName := HAProxyConfigName + "-haproxycfg"
	obj, err := s.hc.HaproxyTemplateICV1alpha1().HAProxyCfgs(ControllerNamespace).Get(ctx, cfgName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get HAProxyCfg: %v", err)
	}
	content, err := haproxyCfgContent(obj)
	if err != nil {
		t.Fatalf("decode HAProxyCfg content: %v", err)
	}
	configLines := strings.Count(content, "\n") + 1
	s.sink.set("config_lines", configLines)
	s.sink.set("config_bytes", len(content))
	s.sink.set("haproxycfg_spec_content_bytes", len(obj.Spec.Content))
	s.sink.set("compression_engaged", obj.Spec.Compressed)

	threshold := compressionThreshold(ctx, t, s.hc)
	s.sink.set("compression_threshold_bytes", threshold)

	// Keep the established working-set budget and record kubelet RSS separately.
	workingSet, rss, cpuAfter := controllerResourceUsage(ctx, t, s.cs)
	cpuWindowEnd := time.Now()
	s.sink.set("controller_rss_bytes", workingSet)
	s.sink.set("controller_memory_rss_bytes", rss)

	// Reload + duration counters from the controller's /metrics.
	reloadsAfter := snapshotReloadCounters(ctx, t, s.cs)
	reloadDelta := reloadCounterDelta(s.reloadsBefore, reloadsAfter)
	s.sink.set("haproxy_reloads_total_delta", reloadDelta)
	cpuDelta, err := controllerCPUSecondsDelta(s.cpuBefore, cpuAfter)
	if err != nil {
		t.Fatalf("measure controller CPU: %v", err)
	}
	s.sink.set("controller_container_cpu_seconds_delta", round2(cpuDelta))
	s.sink.set("controller_cpu_sampling_window_seconds", round2(cpuWindowEnd.Sub(s.cpuWindowStart).Seconds()))
	s.collectHistogramMetrics(ctx, t)
	if err := verifyControllerBinary(ctx, s.cs, controllerRuntimeIdentities(cpuAfter)); err != nil {
		t.Fatalf("verify measured controller binary: %v", err)
	}
	s.sink.set("controller_identity_verified", true)

	path, _, err := s.sink.flush()
	if err != nil {
		t.Fatalf("write scale metrics: %v", err)
	}
	t.Logf("scale metrics written to %s", path)
	t.Logf("scale metrics: %d config lines, %d B uncompressed (compressed=%v, threshold=%d B), "+
		"seed=%s, change median=%s p95=%s, HAProxyCfg publication p95=%s, controller workingSet=%d MiB, reloads=%.0f",
		configLines, len(content), obj.Spec.Compressed, threshold,
		s.seedDuration.Round(time.Second), changeMedian.Round(time.Millisecond),
		changeP95.Round(time.Millisecond), publicationP95.Round(time.Millisecond), workingSet/(1<<20), reloadDelta)

	// ── Budget assertions (metrics JSON is already on disk, so a
	// failing budget still ships full artifacts). ──
	if s.seedDuration > s.budgetSeed {
		t.Errorf("BUDGET: seed->converged %s exceeds %s (%s to relax)",
			s.seedDuration.Round(time.Second), s.budgetSeed, scaleBudgetSeedEnv)
	}
	if changeP95 > s.budgetChangeP95 {
		t.Errorf("BUDGET: single-change convergence p95 %s exceeds %s at full scale (%s to relax)",
			changeP95.Round(time.Millisecond), s.budgetChangeP95, scaleBudgetChangeP95Env)
	}
	if publicationP95 > s.budgetPublicationP95 {
		t.Errorf("BUDGET: HAProxyCfg publication p95 %s exceeds %s at full scale (%s to relax)",
			publicationP95.Round(time.Millisecond), s.budgetPublicationP95, scaleBudgetPublicationP95Env)
	}
	if workingSet > uint64(s.budgetRSS) {
		t.Errorf("BUDGET: controller workingSet %d bytes exceeds %d (%s to relax)",
			workingSet, s.budgetRSS, scaleBudgetRSSEnv)
	}
	// Compression invariant: engaged iff the rendered content is over
	// the threshold. (The publisher also skips compression when it
	// wouldn't shrink the payload; for haproxy.cfg text zstd always
	// shrinks by >80%, so the iff holds.)
	if wantCompressed := int64(len(content)) > threshold; obj.Spec.Compressed != wantCompressed {
		t.Errorf("compression invariant violated: content %d B vs threshold %d B, want compressed=%v got %v",
			len(content), threshold, wantCompressed, obj.Spec.Compressed)
	}
	return ctx
}

func (s *scaleScenario) collectHistogramMetrics(ctx context.Context, t *testing.T) {
	t.Helper()
	for _, histogram := range []struct {
		metric     string
		leaderOnly bool
	}{
		{"haptic_reconciliation_duration_seconds", true},
		{"haptic_deployment_duration_seconds", true},
		{"haptic_webhook_request_duration_seconds", false},
		{"haptic_admission_render_slot_wait_seconds", false},
	} {
		key := strings.TrimPrefix(histogram.metric, "haptic_")
		snapshot, err := scrapeHistogram(ctx, s.cs, histogram.metric, LabelSelectorController, histogram.leaderOnly)
		if err != nil {
			t.Fatalf("measure %s: %v", key, err)
		}
		s.sink.set(key+"_avg", round2(snapshot.average()))
		s.sink.set(key+"_p95", round2(snapshot.quantile(0.95)))
	}
}
