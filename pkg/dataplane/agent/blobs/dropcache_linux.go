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

//go:build linux

package blobs

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// dropCache evicts a synced blob's pages from the page cache, so they are
// charged to the container that reads the blob, not to the agent's memory.
func dropCache(f *os.File) error {
	return unix.Fadvise(int(f.Fd()), 0, 0, unix.FADV_DONTNEED)
}

// cachedPages counts the pages of a file in the page cache. It reports
// errors.ErrUnsupported on tmpfs, which keeps every page in memory, and on
// kernels before 6.5, which lack cachestat.
func cachedPages(path string) (uint64, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(path, &fs); err != nil {
		return 0, err
	}
	if fs.Type == unix.TMPFS_MAGIC {
		return 0, errors.ErrUnsupported
	}
	f, err := os.Open(path) // #nosec G304 -- callers pass a blob path they built
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	var stat unix.Cachestat_t
	err = unix.Cachestat(uint(f.Fd()), &unix.CachestatRange{}, &stat, 0)
	if errors.Is(err, unix.ENOSYS) {
		return 0, errors.ErrUnsupported
	}
	return stat.Cache, err
}
