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

package blobs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The reader of a blob, not the agent, should pay for its page cache: a put
// leaves none of the blob cached.
func TestPutLeavesTheBlobOutOfThePageCache(t *testing.T) {
	dir := t.TempDir()
	store, err := New(dir, 64<<20)
	require.NoError(t, err)
	content := strings.Repeat("mmdb", 4<<20)
	sum := sha256.Sum256([]byte(content))
	digest := hex.EncodeToString(sum[:])
	_, err = store.Put(digest, strings.NewReader(content))
	require.NoError(t, err)

	cached, err := cachedPages(filepath.Join(dir, digest))
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skip("the page cache of this platform or filesystem can't be inspected or dropped")
	}
	require.NoError(t, err)
	require.Zero(t, cached, "pages of the put blob still cached")
}
