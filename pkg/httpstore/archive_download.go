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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"time"

	"github.com/haproxy-haptic/HAPTIC/pkg/blob"
)

// Each tar.gz member is its own source (blob.MemberURL), with its own pending,
// accepted, and revocation state. Members of one archive whose options and
// credential match share its downloads: a download extracts every member the
// group has declared, and a member's fetch uses a download that ended within
// the share window instead of starting its own. Refresh timers of members
// accepted together fire together, so a refresh downloads the archive once.

// minArchiveShareWindow is the share window of a source without an interval.
const minArchiveShareWindow = time.Minute

type archiveDownloads struct {
	mu     sync.Mutex
	groups map[string]*archiveGroup
}

type archiveGroup struct {
	// members maps each member source URL to its spec and last fetch.
	members  map[string]archiveMember
	inflight *archiveDownload
	last     *archiveDownload
}

type archiveMember struct {
	spec blob.Spec
	seen time.Time
}

type archiveDownload struct {
	done chan struct{}
	// specs maps each member source URL the download extracts to its spec.
	specs        map[string]blob.Spec
	etag         string
	lastModified string
	finished     time.Time

	notModified     bool
	err             error
	contents        map[string]string
	memberErrs      map[string]error
	newEtag         string
	newLastModified string
}

func (s *HTTPStore) isArchiveMember(opts *FetchOptions) bool {
	if !opts.Blob.Declared() || s.blobSink() == nil {
		return false
	}
	spec, err := opts.Blob.Spec()
	return err == nil && spec.Unpack == blob.UnpackTarGz
}

// archiveGroupKey identifies the members that may share a download: the same
// archive URL, options apart from the member's own, and credential. The
// credential is hashed so the key holds none.
func archiveGroupKey(url string, opts *FetchOptions, auth *AuthConfig) (string, error) {
	spec, err := opts.Blob.Spec()
	if err != nil {
		return "", err
	}
	spec.Member, spec.SHA256, spec.MaxSize = "", "", 0
	shared := *opts
	shared.Blob = blob.Key(mustJSON(spec))
	encoded, err := json.Marshal(struct {
		URL     string
		Options FetchOptions
		Auth    *AuthConfig
	}{blob.ArchiveURL(url), shared, auth})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

func mustJSON(value any) []byte {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic("httpstore: encoding a blob spec: " + err.Error())
	}
	return encoded
}

func archiveShareWindow(opts *FetchOptions) time.Duration {
	return max(minArchiveShareWindow, opts.Delay/2)
}

// fetchArchiveMember returns the member's content from a shared download of
// its archive, as fetchWithRetry does for a single source.
func (s *HTTPStore) fetchArchiveMember(
	ctx context.Context,
	url string,
	opts FetchOptions,
	auth *AuthConfig,
	etag string,
	lastModified string,
) (content, newEtag, newLastModified string, err error) {
	spec, err := opts.Blob.Spec()
	if err != nil {
		return "", "", "", fmt.Errorf("%w: %w", blob.ErrRefused, err)
	}
	group, err := archiveGroupKey(url, &opts, auth)
	if err != nil {
		return "", "", "", err
	}
	for {
		download, starter := s.archives.join(group, url, spec, &opts, etag, lastModified)
		if starter {
			s.runArchiveDownload(ctx, download, url, opts, auth)
			s.archives.finish(group, download)
		} else {
			select {
			case <-download.done:
			case <-ctx.Done():
				return "", "", "", ctx.Err()
			}
		}
		if !starter && download.err != nil && isContextError(download.err) && ctx.Err() == nil {
			continue
		}
		if !download.serves(url, etag, lastModified) {
			continue
		}
		content, newEtag, newLastModified, err = download.outcome(url, etag)
		if err != nil && !errors.Is(err, errNotModified) && ctx.Err() == nil {
			s.reportBlobFetchFailure(url, &opts, err)
		}
		return content, newEtag, newLastModified, err
	}
}

// registerArchiveMember lets the next download of the member's archive extract
// it, so members declared in one render share their first download.
func (s *HTTPStore) registerArchiveMember(url string, opts FetchOptions, auth *AuthConfig) {
	opts = opts.WithDefaults()
	if !s.isArchiveMember(&opts) {
		return
	}
	spec, err := opts.Blob.Spec()
	if err != nil {
		return
	}
	group, err := archiveGroupKey(url, &opts, auth)
	if err != nil {
		return
	}
	s.archives.mu.Lock()
	defer s.archives.mu.Unlock()
	s.archives.groupLocked(group).members[url] = archiveMember{spec: spec, seen: time.Now()}
}

func (d *archiveDownloads) groupLocked(group string) *archiveGroup {
	if d.groups == nil {
		d.groups = make(map[string]*archiveGroup)
	}
	entry := d.groups[group]
	if entry == nil {
		entry = &archiveGroup{members: make(map[string]archiveMember)}
		d.groups[group] = entry
	}
	return entry
}

func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// join registers the member and returns the download that serves it: the one
// in flight, a recent one, or a new one the caller starts.
func (d *archiveDownloads) join(
	group, url string,
	spec blob.Spec,
	opts *FetchOptions,
	etag, lastModified string,
) (download *archiveDownload, starter bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	entry := d.groupLocked(group)
	now := time.Now()
	window := archiveShareWindow(opts)
	entry.members[url] = archiveMember{spec: spec, seen: now}
	for member, declared := range entry.members {
		if now.Sub(declared.seen) > 2*max(window, opts.Delay) {
			delete(entry.members, member)
		}
	}
	if current := entry.inflight; current != nil {
		// A download that doesn't extract this member is awaited, then joined anew.
		return current, false
	}
	if recent := entry.last; recent != nil && !isContextError(recent.err) &&
		now.Sub(recent.finished) < window && recent.serves(url, etag, lastModified) {
		return recent, false
	}
	download = &archiveDownload{
		done:         make(chan struct{}),
		specs:        make(map[string]blob.Spec, len(entry.members)),
		etag:         etag,
		lastModified: lastModified,
	}
	for member, declared := range entry.members {
		download.specs[member] = declared.spec
	}
	entry.inflight = download
	return download, true
}

func (d *archiveDownloads) finish(group string, download *archiveDownload) {
	d.mu.Lock()
	defer d.mu.Unlock()
	download.finished = time.Now()
	if entry := d.groups[group]; entry != nil {
		if entry.inflight == download {
			entry.inflight = nil
		}
		entry.last = download
	}
	close(download.done)
}

// serves reports whether the finished download answers the member's fetch: a
// 304 only answers the validators it was asked with.
func (a *archiveDownload) serves(url, etag, lastModified string) bool {
	select {
	case <-a.done:
	default:
		return false
	}
	switch {
	case a.err != nil:
		return true
	case a.notModified:
		return a.etag == etag && a.lastModified == lastModified
	default:
		_, extracted := a.specs[url]
		return extracted
	}
}

func (a *archiveDownload) outcome(url, etag string) (content, newEtag, newLastModified string, err error) {
	switch {
	case a.err != nil:
		return "", "", "", a.err
	case a.notModified:
		return "", etag, a.newLastModified, errNotModified
	case a.memberErrs[url] != nil:
		return "", "", "", a.memberErrs[url]
	default:
		return a.contents[url], a.newEtag, a.newLastModified, nil
	}
}

// runArchiveDownload downloads the archive once, with retries, and extracts
// every member of the download.
func (s *HTTPStore) runArchiveDownload(
	ctx context.Context,
	download *archiveDownload,
	url string,
	opts FetchOptions,
	auth *AuthConfig,
) {
	urls, specs := download.members()
	archiveURL := blob.ArchiveURL(url)
	var lastErr error
	for attempt := 0; attempt <= opts.Retries; attempt++ {
		if err := s.waitBeforeRetry(ctx, archiveURL, &opts, attempt); err != nil {
			download.err = err
			return
		}
		var results []blob.IngestResult
		_, etag, lastModified, err := s.doFetchWith(ctx, archiveURL, opts, auth, download.etag, download.lastModified,
			func(ctx context.Context, body io.Reader) (string, error) {
				results = s.blobSink().IngestMembers(ctx, body, specs)
				return "", nil
			})
		if errors.Is(err, errNotModified) {
			download.notModified = true
			download.newLastModified = lastModified
			return
		}
		if err == nil {
			err = transientArchiveFailure(results)
		}
		if err == nil {
			download.record(urls, results, etag, lastModified)
			return
		}
		lastErr = err
		if permanentFetchError(err) || ctx.Err() != nil {
			download.err = err
			return
		}
	}
	download.err = fmt.Errorf("all %d retry attempts failed: %w", opts.Retries+1, lastErr)
}

// members returns the member source URLs in order and their specs.
func (a *archiveDownload) members() (urls []string, specs []blob.Spec) {
	urls = make([]string, 0, len(a.specs))
	for member := range a.specs {
		urls = append(urls, member)
	}
	slices.Sort(urls)
	specs = make([]blob.Spec, len(urls))
	for index, member := range urls {
		specs[index] = a.specs[member]
	}
	return urls, specs
}

func (a *archiveDownload) record(urls []string, results []blob.IngestResult, etag, lastModified string) {
	a.contents = make(map[string]string, len(urls))
	a.memberErrs = make(map[string]error)
	for index, member := range urls {
		if results[index].Err != nil {
			a.memberErrs[member] = results[index].Err
			continue
		}
		a.contents[member] = results[index].Ref.Encode()
	}
	a.newEtag, a.newLastModified = etag, lastModified
}

// transientArchiveFailure returns the error of a download whose every member
// failed for a reason a retry can fix, such as a body cut short.
func transientArchiveFailure(results []blob.IngestResult) error {
	for _, result := range results {
		if result.Err == nil || errors.Is(result.Err, blob.ErrRefused) {
			return nil
		}
	}
	if len(results) == 0 {
		return nil
	}
	return results[0].Err
}
