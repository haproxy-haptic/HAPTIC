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

// Package blobstore keeps binary blobs on the controller's disk, named by
// their SHA-256 digest (ADR-0041). It is a pure component: the HTTP store
// streams response bodies into it, and the controller's event adapter decides
// which digests to retain.
package blobstore

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/haproxy-haptic/HAPTIC/pkg/blob"
)

// OrphanGrace protects a blob that no holder references yet: a render-local
// candidate is ingested before the render that accepts it publishes it.
const OrphanGrace = time.Hour

const (
	ingestPattern = ".ingest-*"
	ingestPrefix  = ".ingest-"
	blobFileMode  = 0o444
)

// Store holds immutable blobs in one directory.
type Store struct {
	dir     string
	maxSize int64
	logger  *slog.Logger
	now     func() time.Time
	started time.Time

	mu         sync.Mutex
	ingested   map[string]time.Time
	holders    map[uint64]func() []string
	nextHolder uint64
}

// Option configures a Store.
type Option func(*Store)

// WithClock replaces the wall clock that ages orphans.
func WithClock(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

// New opens a store in dir. maxSize caps every blob, whatever its declaration asks.
func New(dir string, maxSize int64, logger *slog.Logger, options ...Option) (*Store, error) {
	if dir == "" {
		return nil, errors.New("blob directory is empty")
	}
	if maxSize <= 0 {
		return nil, fmt.Errorf("blob max size %d must be positive", maxSize)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("creating blob directory: %w", err)
	}
	store := &Store{
		dir:      dir,
		maxSize:  maxSize,
		logger:   logger.With("component", "blob-store"),
		now:      time.Now,
		ingested: make(map[string]time.Time),
		holders:  make(map[uint64]func() []string),
	}
	for _, option := range options {
		option(store)
	}
	store.started = store.now()
	return store, nil
}

// MaxSize is the cap no declaration can raise.
func (s *Store) MaxSize() int64 {
	return s.maxSize
}

// Ingest streams body into the store as spec declares and returns the blob's
// reference. Refused content (size cap, digest pin, missing member) wraps
// blob.ErrRefused; nothing of it is kept.
func (s *Store) Ingest(ctx context.Context, body io.Reader, spec blob.Spec) (blob.Ref, error) {
	if err := spec.Validate(); err != nil {
		return blob.Ref{}, fmt.Errorf("%w: %w", blob.ErrRefused, err)
	}
	if spec.Unpack == blob.UnpackTarGz {
		result := s.IngestMembers(ctx, body, []blob.Spec{spec})[0]
		return result.Ref, result.Err
	}
	file, err := s.newBlobFile()
	if err != nil {
		return blob.Ref{}, err
	}
	defer file.discard()
	if _, err := unpack(ctx, file, body, spec, s.limit(spec)); err != nil {
		return blob.Ref{}, err
	}
	return s.keep(file, spec)
}

// IngestMembers keeps the member each spec names from one pass over a tar.gz
// body, one result per spec in order. Each member is refused alone: its own
// maxSize bounds the archive up to its end, as for a single member, and a
// missing member or a wrong digest refuses only that member.
func (s *Store) IngestMembers(ctx context.Context, body io.Reader, specs []blob.Spec) []blob.IngestResult {
	results := make([]blob.IngestResult, len(specs))
	wanted, overall := s.wantedMembers(specs, results)
	if len(wanted) == 0 {
		return results
	}
	fail := func(err error) {
		for _, indexes := range wanted {
			for _, index := range indexes {
				results[index].Err = err
			}
		}
	}
	decompressed, err := gzip.NewReader(&contextReader{ctx: ctx, reader: body})
	if err != nil {
		fail(fmt.Errorf("%w: body is not gzip: %w", blob.ErrRefused, err))
		return results
	}
	defer decompressed.Close()
	archive := &countingReader{reader: decompressed, remaining: overall, limit: overall}
	entries := tar.NewReader(archive)
	for len(wanted) > 0 {
		header, err := entries.Next()
		if err != nil {
			s.failUnfound(results, wanted, specs, archive, err)
			return results
		}
		member := blob.CleanMember(header.Name)
		indexes, found := wanted[member]
		if !found {
			continue
		}
		delete(wanted, member)
		if header.Typeflag != tar.TypeReg {
			for _, index := range indexes {
				results[index].Err = fmt.Errorf("%w: archive member %q is not a regular file", blob.ErrRefused, specs[index].Member)
			}
			continue
		}
		s.ingestMember(ctx, entries, archive, specs, indexes, results)
	}
	return results
}

// wantedMembers maps each valid spec's member to its indexes, refuses the
// others in results, and returns the largest limit.
func (s *Store) wantedMembers(specs []blob.Spec, results []blob.IngestResult) (wanted map[string][]int, overall int64) {
	wanted = make(map[string][]int, len(specs))
	for index, spec := range specs {
		if err := spec.Validate(); err != nil {
			results[index].Err = fmt.Errorf("%w: %w", blob.ErrRefused, err)
			continue
		}
		if spec.Unpack != blob.UnpackTarGz {
			results[index].Err = fmt.Errorf("%w: unpack %q has no members", blob.ErrRefused, spec.Unpack)
			continue
		}
		member := blob.CleanMember(spec.Member)
		wanted[member] = append(wanted[member], index)
		overall = max(overall, s.limit(spec))
	}
	return wanted, overall
}

// ingestMember keeps one archive member for every spec in indexes. Each spec's
// limit covers the archive up to the member's end.
func (s *Store) ingestMember(
	ctx context.Context,
	entries io.Reader,
	archive *countingReader,
	specs []blob.Spec,
	indexes []int,
	results []blob.IngestResult,
) {
	consumed := archive.limit - archive.remaining
	files := make([]*blobFile, 0, len(indexes))
	defer func() {
		for _, file := range files {
			file.discard()
		}
	}()
	writers := make([]io.Writer, 0, len(indexes))
	var room int64
	for _, index := range indexes {
		limit := s.limit(specs[index])
		if consumed >= limit {
			results[index].Err = tooLarge(limit)
			continue
		}
		file, err := s.newBlobFile()
		if err != nil {
			results[index].Err = err
			continue
		}
		files = append(files, file)
		writers = append(writers, &limitedWriter{writer: file, remaining: limit - consumed, limit: limit})
		room = max(room, limit-consumed)
	}
	if len(files) == 0 {
		return
	}
	_, err := io.Copy(io.MultiWriter(writers...), &contextReader{ctx: ctx, reader: io.LimitReader(entries, room+1)})
	position := 0
	for _, index := range indexes {
		if results[index].Err != nil {
			continue
		}
		file, writer := files[position], writers[position].(*limitedWriter)
		position++
		switch {
		case writer.exceeded:
			results[index].Err = tooLarge(writer.limit)
		case err != nil:
			results[index].Err = archive.refusal(fmt.Errorf("reading blob: %w", err))
		default:
			results[index].Ref, results[index].Err = s.keep(file, specs[index])
		}
	}
}

// failUnfound settles every spec whose member the archive ended without.
func (s *Store) failUnfound(
	results []blob.IngestResult,
	wanted map[string][]int,
	specs []blob.Spec,
	archive *countingReader,
	readErr error,
) {
	for _, indexes := range wanted {
		for _, index := range indexes {
			limit := s.limit(specs[index])
			switch {
			case errors.Is(readErr, io.EOF):
				results[index].Err = fmt.Errorf("%w: archive has no member %q", blob.ErrRefused, specs[index].Member)
			case archive.exceeded || archive.limit-archive.remaining > limit:
				results[index].Err = tooLarge(limit)
			default:
				results[index].Err = archive.refusal(fmt.Errorf("reading archive: %w", readErr))
			}
		}
	}
}

// limitedWriter stops one member at its own limit while the others go on.
type limitedWriter struct {
	writer    io.Writer
	remaining int64
	limit     int64
	exceeded  bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.exceeded {
		return len(p), nil
	}
	if int64(len(p)) > w.remaining {
		w.exceeded = true
		return len(p), nil
	}
	w.remaining -= int64(len(p))
	if _, err := w.writer.Write(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// blobFile is a blob being written: a temporary file and its running digest.
type blobFile struct {
	temporary *os.File
	digest    hash.Hash
	size      int64
	kept      bool
}

func (s *Store) newBlobFile() (*blobFile, error) {
	temporary, err := os.CreateTemp(s.dir, ingestPattern)
	if err != nil {
		return nil, fmt.Errorf("creating blob file: %w", err)
	}
	return &blobFile{temporary: temporary, digest: sha256.New()}, nil
}

func (f *blobFile) Write(p []byte) (int, error) {
	n, err := f.temporary.Write(p)
	f.digest.Write(p[:n])
	f.size += int64(n)
	return n, err
}

func (f *blobFile) discard() {
	if !f.kept {
		_ = f.temporary.Close()
		_ = os.Remove(f.temporary.Name())
	}
}

// keep checks file against spec's pin and stores it under its digest.
func (s *Store) keep(file *blobFile, spec blob.Spec) (blob.Ref, error) {
	ref := blob.Ref{Digest: hex.EncodeToString(file.digest.Sum(nil)), Size: file.size}
	if spec.SHA256 != "" && ref.Digest != spec.SHA256 {
		return blob.Ref{}, fmt.Errorf("%w: sha256 is %s, the declaration pins %s", blob.ErrRefused, ref.Digest, spec.SHA256)
	}
	temporary := file.temporary
	if err := temporary.Sync(); err != nil {
		return blob.Ref{}, fmt.Errorf("writing blob file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return blob.Ref{}, fmt.Errorf("writing blob file: %w", err)
	}
	if err := os.Chmod(temporary.Name(), blobFileMode); err != nil { // #nosec G302 -- read-only seal; the blob content is not secret
		return blob.Ref{}, fmt.Errorf("sealing blob file: %w", err)
	}
	// Retain decides and removes under s.mu, so it never deletes this file
	// between its rename and its ingest time.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Rename(temporary.Name(), s.path(ref.Digest)); err != nil {
		return blob.Ref{}, fmt.Errorf("storing blob file: %w", err)
	}
	file.kept = true
	s.ingested[ref.Digest] = s.now()
	return ref, nil
}

func (s *Store) limit(spec blob.Spec) int64 {
	limit := spec.MaxSize
	if limit == 0 {
		limit = blob.DefaultMaxSize
	}
	return min(limit, s.maxSize)
}

// unpack copies at most limit unpacked bytes of a none or gzip body to w.
func unpack(ctx context.Context, w io.Writer, body io.Reader, spec blob.Spec, limit int64) (int64, error) {
	if spec.Unpack == blob.UnpackNone {
		return copyLimited(ctx, w, body, limit)
	}
	decompressed, err := gzip.NewReader(body)
	if err != nil {
		return 0, fmt.Errorf("%w: body is not gzip: %w", blob.ErrRefused, err)
	}
	defer decompressed.Close()
	return copyLimited(ctx, w, decompressed, limit)
}

func copyLimited(ctx context.Context, w io.Writer, r io.Reader, limit int64) (int64, error) {
	n, err := io.Copy(w, &contextReader{ctx: ctx, reader: io.LimitReader(r, limit+1)})
	if err != nil {
		return 0, fmt.Errorf("reading blob: %w", err)
	}
	if n > limit {
		return 0, tooLarge(limit)
	}
	return n, nil
}

func tooLarge(limit int64) error {
	return fmt.Errorf("%w: blob exceeds its size limit of %d bytes", blob.ErrRefused, limit)
}

// countingReader stops an archive at the remaining byte budget.
type countingReader struct {
	reader    io.Reader
	remaining int64
	limit     int64
	exceeded  bool
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		r.exceeded = true
		return 0, tooLarge(r.limit)
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	return n, err
}

func (r *countingReader) refusal(err error) error {
	if err != nil && r.exceeded {
		return tooLarge(r.limit)
	}
	return err
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// Open opens a held blob for streaming.
func (s *Store) Open(digest string) (*os.File, error) {
	if !blob.ValidDigest(digest) {
		return nil, fmt.Errorf("blob digest %q is invalid", digest)
	}
	return os.Open(s.path(digest))
}

// Has reports whether the store holds digest.
func (s *Store) Has(digest string) bool {
	if !blob.ValidDigest(digest) {
		return false
	}
	_, err := os.Stat(s.path(digest))
	return err == nil
}

func (s *Store) path(digest string) string {
	return filepath.Join(s.dir, digest)
}

// AddHolder registers digests that must stay; the returned function removes it.
func (s *Store) AddHolder(digests func() []string) (remove func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextHolder
	s.nextHolder++
	s.holders[id] = digests
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.holders, id)
	}
}

// Retain deletes every blob that neither a holder nor inUse references, once
// it is older than OrphanGrace, and returns the deleted digests.
func (s *Store) Retain(inUse []string) ([]string, error) {
	keep := s.kept(inUse)
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("listing blobs: %w", err)
	}
	var removed []string
	var errs []error
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() {
			continue
		}
		switch {
		case blob.ValidDigest(name):
			if _, kept := keep[name]; kept {
				continue
			}
			deleted, err := s.removeExpiredOrphan(name)
			if err != nil {
				errs = append(errs, err)
			} else if deleted {
				removed = append(removed, name)
			}
		case strings.HasPrefix(name, ingestPrefix) && s.leftoverExpired(entry):
			if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
	}
	if len(removed) > 0 {
		s.logger.Info("Removed unreferenced blobs", "count", len(removed))
	}
	return removed, errors.Join(errs...)
}

func (s *Store) kept(inUse []string) map[string]struct{} {
	s.mu.Lock()
	holders := make([]func() []string, 0, len(s.holders))
	for _, holder := range s.holders {
		holders = append(holders, holder)
	}
	s.mu.Unlock()
	keep := make(map[string]struct{}, len(inUse))
	for _, digest := range inUse {
		keep[digest] = struct{}{}
	}
	for _, holder := range holders {
		for _, digest := range holder() {
			keep[digest] = struct{}{}
		}
	}
	return keep
}

// removeExpiredOrphan deletes an unheld blob once its grace has passed. A blob
// found on disk at start gets the grace from the start, since the process that
// ingested it is gone.
func (s *Store) removeExpiredOrphan(digest string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	since, ingested := s.ingested[digest]
	if !ingested {
		since = s.started
	}
	if s.now().Sub(since) < OrphanGrace {
		return false, nil
	}
	if err := os.Remove(s.path(digest)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	delete(s.ingested, digest)
	return true, nil
}

func (s *Store) leftoverExpired(entry fs.DirEntry) bool {
	info, err := entry.Info()
	return err == nil && s.now().Sub(info.ModTime()) >= OrphanGrace
}
