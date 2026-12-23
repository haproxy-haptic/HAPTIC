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

package reconciler

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/blob"
	"github.com/haproxy-haptic/HAPTIC/pkg/blobstore"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/events"
	"github.com/haproxy-haptic/HAPTIC/pkg/controller/testutil"
	"github.com/haproxy-haptic/HAPTIC/pkg/core/config"
	busevents "github.com/haproxy-haptic/HAPTIC/pkg/events"
)

// newBlobAcceptanceHarness renders "db=<blob path>" followed by the route's suffix.
func newBlobAcceptanceHarness(t *testing.T, blobURL string, subscribe ...func(*busevents.EventBus)) (*acceptanceHarness, *blobstore.Store) {
	t.Helper()
	cfg := acceptanceConfig()
	cfg.TemplateSnippets = map[string]config.TemplateSnippet{
		"routes": {
			Name:        "routes",
			Requires:    []string{"routes"},
			Incremental: &config.IncrementalTemplate{Source: "routes"},
			Template:    `{{ item | dig_string("", "spec", "suffix") }}`,
		},
	}
	cfg.HAProxyConfig = config.HAProxyConfig{Template: `{%- var db, _ = blob.Fetch("` + blobURL +
		`", map[string]any{"retries": 1, "timeout": "1s"}) -%}` + "\ndb={{ db.path }}{{ render \"routes\" }}"}
	h := newAcceptanceHarnessWithConfig(t, blobURL, cfg, subscribe...)
	store, err := blobstore.New(t.TempDir(), blob.DefaultMaxSize, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	h.component.EnableBlobs(store)
	return h, store
}

func TestRefusedBlobIsRevokedThroughTheCoordinator(t *testing.T) {
	database := []byte("database v1")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(database)
	}))
	t.Cleanup(server.Close)
	ref := blob.Describe(database)
	var observed <-chan busevents.Event
	h, store := newBlobAcceptanceHarness(t, server.URL, func(bus *busevents.EventBus) {
		observed = bus.Subscribe("blob-revocations", 64)
	})

	h.reconcile("start")
	assert.Equal(t, "db=\n", h.deployedFor("start").config, "a deploying render withholds the pending blob")
	accepted := h.deployedFor("http_content_accepted")
	require.Equal(t, "db="+ref.Path()+"\n", accepted.config)
	assert.True(t, store.Has(ref.Digest))
	h.waitForAttempts(0)
	attempts := h.coordinator.ledger.attempted.Load()

	h.verdict(accepted, false)

	revoked := testutil.WaitForEvent[*events.BlobContentRevokedEvent](t, observed, testutil.EventTimeout)
	assert.Equal(t, ref.Digest, revoked.Digest)
	assert.False(t, revoked.Restored)
	assert.Equal(t, "db=\n", h.deployedFor("http_content_revoked").config, "the render without the revoked blob deploys")
	h.waitForAttempts(attempts)
	attempts = h.coordinator.ledger.attempted.Load()
	sequence := h.component.AcceptanceSequence()
	h.reconcile("same inputs")
	assert.Equal(t, "db=\n", h.deployedFor("same inputs").config, "the refused output is not accepted again against the same inputs")
	// The attempt this render requests reads the inputs current when it runs;
	// changing them first would let it accept the blob against the new ones.
	h.waitForAttempts(attempts)
	assert.Equal(t, sequence, h.component.AcceptanceSequence(), "the attempt against the same inputs accepts nothing")

	require.NoError(t, h.routes.Update(h.route(server.URL, "!"), []string{"default", "a"}))
	h.reconcile("inputs change")
	assert.Equal(t, "db=!\n", h.deployedFor("inputs change").config)
	assert.Equal(t, "db="+ref.Path()+"!\n", h.deployedFor("http_content_accepted").config,
		"new inputs let the same blob be accepted again")
}

func TestConfirmedBlobSurvivesALaterRefusal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("database"))
	}))
	t.Cleanup(server.Close)
	ref := blob.Describe([]byte("database"))
	h, _ := newBlobAcceptanceHarness(t, server.URL)

	h.reconcile("start")
	h.deployedFor("start")
	accepted := h.deployedFor("http_content_accepted")
	h.waitForAttempts(0)
	window, recorded := h.coordinator.ledger.window(accepted.occurrence)
	require.True(t, recorded)
	require.NotEmpty(t, window.observations, "a blob read is exact confirmation evidence")
	h.verdict(accepted, true)

	require.NoError(t, h.routes.Update(h.route(server.URL, "!"), []string{"default", "a"}))
	h.reconcile("broken change")
	refused := h.deployedFor("broken change")
	require.Equal(t, "db="+ref.Path()+"!\n", refused.config)
	h.verdict(refused, false)

	h.reconcile("next change")
	assert.Equal(t, "db="+ref.Path()+"!\n", h.deployedFor("next change").config)
	assert.Equal(t, []string{ref.Digest}, blob.ReferencedDigests(accepted.config))
}

// newRotatingCredentialHarness downloads a blob with a bearer token read from a
// watched resource, as a template reads it from a Secret. bodies maps each token
// the server accepts to the blob it serves.
func newRotatingCredentialHarness(
	t *testing.T,
	bodies *atomic.Value,
	subscribe ...func(*busevents.EventBus),
) (harness *acceptanceHarness, declare func(token, suffix string)) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, accepted := bodies.Load().(map[string]string)[r.Header.Get("Authorization")]
		if !accepted {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	cfg := acceptanceConfig()
	cfg.TemplateSnippets = map[string]config.TemplateSnippet{
		"routes": {
			Name: "routes", Requires: []string{"routes"},
			Incremental: &config.IncrementalTemplate{Source: "routes"},
			Template:    `{{ item | dig_string("", "spec", "suffix") }}`,
		},
	}
	cfg.HAProxyConfig = config.HAProxyConfig{Template: `{%- var token = "" -%}
{%- for _, route := range resources.routes.List() -%}{%- token = route | dig_string("", "spec", "token") -%}{%- end -%}
{%- var db, _ = blob.Fetch("` + server.URL + `", map[string]any{"retries": 0, "timeout": "1s"}, map[string]any{"type": "bearer", "token": token}) -%}` +
		"\ndb={{ db.path }}{{ render \"routes\" }}"}
	harness = newAcceptanceHarnessWithConfig(t, server.URL, cfg, subscribe...)
	store, err := blobstore.New(t.TempDir(), blob.DefaultMaxSize, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	harness.component.EnableBlobs(store)
	declare = func(token, suffix string) {
		route := harness.route(server.URL, suffix)
		route["spec"].(map[string]any)["token"] = token
		require.NoError(t, harness.routes.Update(route, []string{"default", "a"}))
	}
	declare("token-1", "")
	return harness, declare
}

// A rotated credential downloads the blob again, and the accepted blob keeps
// serving until the new download is accepted.
func TestRotatedBlobCredentialKeepsTheAcceptedBlobUntilTheNewOneIsAccepted(t *testing.T) {
	var bodies atomic.Value
	bodies.Store(map[string]string{"Bearer token-1": "database v1"})
	var validations <-chan busevents.Event
	h, declare := newRotatingCredentialHarness(t, &bodies, func(bus *busevents.EventBus) {
		validations = bus.SubscribeTypes("credential-validations", 8, events.EventTypeProposalValidationRequested)
	})
	v1 := blob.Describe([]byte("database v1"))
	v2 := blob.Describe([]byte("database v2"))

	h.reconcile("start")
	h.deployedFor("start")
	require.Equal(t, "db="+v1.Path()+"\n", h.deployedFor("http_content_accepted").config)
	h.waitForAttempts(0)

	bodies.Store(map[string]string{"Bearer token-1": "database v1", "Bearer token-2": "database v2"})
	declare("token-2", "!")
	h.reconcile("token rotated")
	assert.Equal(t, "db="+v1.Path()+"!\n", h.deployedFor("token rotated").config,
		"the accepted blob keeps serving while the new credential downloads")

	request := testutil.WaitForEvent[*events.ProposalValidationRequestedEvent](t, validations, testutil.EventTimeout)
	h.bus.Publish(events.NewProposalValidationCompletedEvent(request.ID, 1))
	assert.Equal(t, "db="+v2.Path()+"!\n", h.deployedFor("http_content_validated").config,
		"the blob downloaded with the new credential replaces the old one once accepted")
}

func TestRefusedBlobCredentialKeepsTheAcceptedBlob(t *testing.T) {
	var bodies atomic.Value
	bodies.Store(map[string]string{"Bearer token-1": "database"})
	var failures <-chan busevents.Event
	h, declare := newRotatingCredentialHarness(t, &bodies, func(bus *busevents.EventBus) {
		failures = bus.SubscribeTypes("credential-failures", 8, events.EventTypeBlobFetchFailed)
	})
	ref := blob.Describe([]byte("database"))

	h.reconcile("start")
	h.deployedFor("start")
	require.Equal(t, "db="+ref.Path()+"\n", h.deployedFor("http_content_accepted").config)
	h.waitForAttempts(0)

	declare("token-2", "!")
	h.reconcile("refused token")
	assert.Equal(t, "db="+ref.Path()+"!\n", h.deployedFor("refused token").config)
	failed := testutil.WaitForEvent[*events.BlobFetchFailedEvent](t, failures, 5*time.Second)
	assert.Contains(t, failed.Error, "401")
	declare("token-2", "?")
	h.reconcile("later change")
	assert.Equal(t, "db="+ref.Path()+"?\n", h.deployedFor("later change").config,
		"the refused credential leaves the accepted blob in place")
}

// Members of one archive declared in one render share its download; a member
// missing from the archive is left out alone.
func TestArchiveMembersDeclaredInOneRenderShareOneDownload(t *testing.T) {
	members := map[string]string{"a.mmdb": "database a", "b.mmdb": "database b", "c.mmdb": "database c"}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		var archive bytes.Buffer
		compressed := gzip.NewWriter(&archive)
		writer := tar.NewWriter(compressed)
		for _, name := range []string{"a.mmdb", "b.mmdb", "c.mmdb"} {
			_ = writer.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(members[name])), Typeflag: tar.TypeReg})
			_, _ = writer.Write([]byte(members[name]))
		}
		_ = writer.Close()
		_ = compressed.Close()
		_, _ = w.Write(archive.Bytes())
	}))
	t.Cleanup(server.Close)
	cfg := acceptanceConfig()
	cfg.TemplateSnippets = map[string]config.TemplateSnippet{
		"routes": {
			Name: "routes", Requires: []string{"routes"},
			Incremental: &config.IncrementalTemplate{Source: "routes"},
			Template:    `{{ item | dig_string("", "spec", "suffix") }}`,
		},
	}
	cfg.HAProxyConfig = config.HAProxyConfig{Template: `
{%- for _, member := range []string{"a.mmdb", "b.mmdb", "c.mmdb", "missing.mmdb"} -%}
{%- var db, _ = blob.Fetch("` + server.URL + `/db.tar.gz", map[string]any{"retries": 1, "timeout": "1s", "unpack": "tar.gz", "member": member}) -%}
{{ member }}={{ db.path }}
{% end -%}
{{ render "routes" }}`}
	h := newAcceptanceHarnessWithConfig(t, server.URL, cfg)
	store, err := blobstore.New(t.TempDir(), blob.DefaultMaxSize, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, err)
	h.component.EnableBlobs(store)

	h.reconcile("start")
	h.deployedFor("start")
	accepted := h.deployedFor("http_content_accepted").config

	for _, name := range []string{"a.mmdb", "b.mmdb", "c.mmdb"} {
		assert.Contains(t, accepted, name+"="+blob.Describe([]byte(members[name])).Path(), "each member is its own blob")
	}
	assert.Contains(t, accepted, "missing.mmdb=\n", "a member missing from the archive is left out alone")
	assert.Equal(t, int32(1), requests.Load(), "the members share one download")
}
