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

package httpstore

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/blob"
)

// archiveServer serves a tar.gz of members to the tokens it accepts.
type archiveServer struct {
	*httptest.Server
	requests atomic.Int32
	mu       sync.Mutex
	members  map[string]string
	tokens   map[string]bool
	seen     []string
}

func newArchiveServer(t *testing.T, members map[string]string, tokens ...string) *archiveServer {
	t.Helper()
	server := &archiveServer{members: members, tokens: map[string]bool{}}
	for _, token := range tokens {
		server.tokens["Bearer "+token] = true
	}
	server.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.requests.Add(1)
		server.mu.Lock()
		defer server.mu.Unlock()
		authorization := r.Header.Get("Authorization")
		server.seen = append(server.seen, authorization)
		if len(server.tokens) > 0 && !server.tokens[authorization] {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write(tarGzArchive(t, server.members))
	}))
	t.Cleanup(server.Close)
	return server
}

func (s *archiveServer) set(member, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.members[member] = content
}

func tarGzArchive(t *testing.T, members map[string]string) []byte {
	t.Helper()
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	sort.Strings(names)
	var archive bytes.Buffer
	compressed := gzip.NewWriter(&archive)
	writer := tar.NewWriter(compressed)
	for _, name := range names {
		require.NoError(t, writer.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(members[name])), Typeflag: tar.TypeReg}))
		_, err := writer.Write([]byte(members[name]))
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	require.NoError(t, compressed.Close())
	return archive.Bytes()
}

func memberOptions(member string) FetchOptions {
	return FetchOptions{
		Delay: time.Hour, Retries: 0, RetryDelay: time.Millisecond,
		Blob: blob.Spec{Unpack: blob.UnpackTarGz, Member: member}.Key(),
	}
}

// declareMembers declares every member before any is fetched, as a render does.
func declareMembers(t *testing.T, store *HTTPStore, archiveURL string, auth *AuthConfig, members ...string) []string {
	t.Helper()
	urls := make([]string, len(members))
	for index, member := range members {
		urls[index] = blob.MemberURL(archiveURL, member)
		_, err := store.ReconcileSource(urls[index], memberOptions(member), auth)
		require.NoError(t, err)
	}
	for index, member := range members {
		_, err := store.Fetch(t.Context(), urls[index], memberOptions(member), auth)
		require.NoError(t, err)
	}
	return urls
}

// expireArchiveDownloads moves every download out of the share window, as the
// refresh interval does.
func expireArchiveDownloads(store *HTTPStore) {
	store.archives.mu.Lock()
	defer store.archives.mu.Unlock()
	for _, group := range store.archives.groups {
		if group.last != nil {
			group.last.finished = group.last.finished.Add(-24 * time.Hour)
		}
	}
}

func acceptedRef(t *testing.T, store *HTTPStore, url string) (blob.Ref, bool) {
	t.Helper()
	content, ok := store.Get(url)
	if !ok || content == "" {
		return blob.Ref{}, false
	}
	ref, decoded := blob.DecodeRef(content)
	require.True(t, decoded)
	return ref, true
}

func TestArchiveMembersShareOneDownload(t *testing.T) {
	server := newArchiveServer(t, map[string]string{"a.mmdb": "a v1", "b.mmdb": "b v1", "._a.mmdb": "fork"})
	sink := newMemorySink(1 << 20)
	store, failures := newBlobStore(sink)

	urls := declareMembers(t, store, server.URL+"/db.tar.gz", nil, "a.mmdb", "b.mmdb", "missing.mmdb")

	assert.Equal(t, int32(1), server.requests.Load(), "three members, one download")
	assert.Equal(t, 1, sink.count(), "the archive is read once")
	a, ok := acceptedRef(t, store, urls[0])
	require.True(t, ok)
	assert.Equal(t, blob.Describe([]byte("a v1")), a, "each member is its own blob")
	b, ok := acceptedRef(t, store, urls[1])
	require.True(t, ok)
	assert.Equal(t, blob.Describe([]byte("b v1")), b)
	_, ok = acceptedRef(t, store, urls[2])
	assert.False(t, ok, "a member missing from the archive is refused alone")
	require.Len(t, failures.all(), 1)
	assert.ErrorIs(t, failures.all()[0], blob.ErrRefused)
}

func TestArchiveRefreshChangesOnlyTheChangedMember(t *testing.T) {
	server := newArchiveServer(t, map[string]string{"a.mmdb": "a v1", "b.mmdb": "b v1"})
	store, _ := newBlobStore(newMemorySink(1 << 20))
	urls := declareMembers(t, store, server.URL+"/db.tar.gz", nil, "a.mmdb", "b.mmdb")
	server.set("b.mmdb", "b v2")
	expireArchiveDownloads(store)

	unchanged, err := store.RefreshURLVersion(t.Context(), urls[0])
	require.NoError(t, err)
	changed, err := store.RefreshURLVersion(t.Context(), urls[1])
	require.NoError(t, err)

	assert.Nil(t, unchanged, "the member whose content is the same has nothing pending")
	require.NotNil(t, changed)
	pending, ok := store.GetForValidation(urls[1])
	require.True(t, ok)
	assert.Equal(t, blob.Describe([]byte("b v2")).Encode(), pending)
	assert.Equal(t, int32(2), server.requests.Load(), "the refresh of both members downloads once")
}

func TestArchiveMembersWithDifferentCredentialsDownloadSeparately(t *testing.T) {
	server := newArchiveServer(t, map[string]string{"a.mmdb": "a", "b.mmdb": "b"}, "first", "second")
	store, _ := newBlobStore(newMemorySink(1 << 20))
	archiveURL := server.URL + "/db.tar.gz"

	declareMembers(t, store, archiveURL, &AuthConfig{Type: AuthTypeBearer, Token: "first"}, "a.mmdb")
	declareMembers(t, store, archiveURL, &AuthConfig{Type: AuthTypeBearer, Token: "second"}, "b.mmdb")

	assert.Equal(t, int32(2), server.requests.Load())
	assert.ElementsMatch(t, []string{"Bearer first", "Bearer second"}, server.seen, "each credential downloads for itself")
	_, ok := acceptedRef(t, store, blob.MemberURL(archiveURL, "a.mmdb"))
	assert.True(t, ok)
	_, ok = acceptedRef(t, store, blob.MemberURL(archiveURL, "b.mmdb"))
	assert.True(t, ok)
}

func TestRefusedRotatedCredentialKeepsEveryMembersAcceptedBlob(t *testing.T) {
	server := newArchiveServer(t, map[string]string{"a.mmdb": "a", "b.mmdb": "b"}, "old")
	store, _ := newBlobStore(newMemorySink(1 << 20))
	urls := declareMembers(t, store, server.URL+"/db.tar.gz", &AuthConfig{Type: AuthTypeBearer, Token: "old"}, "a.mmdb", "b.mmdb")

	refused := &AuthConfig{Type: AuthTypeBearer, Token: "refused"}
	for index, member := range []string{"a.mmdb", "b.mmdb"} {
		rotated, err := store.UpdateCredentials(urls[index], memberOptions(member), refused)
		require.NoError(t, err)
		require.True(t, rotated)
	}
	for _, url := range urls {
		_, err := store.RefreshURLVersion(t.Context(), url)
		require.ErrorContains(t, err, "401")
	}

	assert.Equal(t, int32(1+1+DefaultRetries), server.requests.Load(), "the rotated credential is tried once for both members")
	for index, content := range []string{"a", "b"} {
		ref, ok := acceptedRef(t, store, urls[index])
		require.True(t, ok)
		assert.Equal(t, blob.Describe([]byte(content)), ref, "a refused credential keeps the accepted blob")
	}
}
