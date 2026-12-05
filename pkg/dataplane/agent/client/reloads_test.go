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

package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
)

// The client reports what a pod's reload counts grew by between two answers,
// whichever call carried them: a reload the pod did between applies shows up
// on the next state read, one an apply did on its result.
func TestOnReloadsReportsWhatGrewSinceThePreviousAnswer(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	counts := api.ReloadCounts{api.ReloadRequested: 3, api.ReloadExternal: 1}
	answer := func() api.ReloadCounts {
		mu.Lock()
		defer mu.Unlock()
		out := api.ReloadCounts{}
		for reason, n := range counts {
			out[reason] = n
		}
		return out
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_, _ = io.Copy(io.Discard, r.Body)
			writeJSON(t, w, http.StatusOK, api.ApplyResult{PlanID: "plan-2", OK: true, Reloads: answer()})
			return
		}
		writeJSON(t, w, http.StatusOK, api.State{APIVersion: api.Version, Reloads: answer()})
	}))
	defer srv.Close()

	reported := map[string]uint64{}
	c, err := New(&Config{
		BaseURL: srv.URL, Username: "admin", Password: "adminpwd", Timeout: 5 * time.Second,
		OnReloads: func(reason string, n uint64) { reported[reason] += n },
	})
	require.NoError(t, err)
	t.Cleanup(c.Close)
	ctx := context.Background()

	_, err = c.State(ctx, api.StateRead{})
	require.NoError(t, err)
	assert.Empty(t, reported, "the first answer is the baseline: those reloads predate this client")

	mu.Lock()
	counts[api.ReloadDivergence] = 1
	counts[api.ReloadRequested] = 4
	mu.Unlock()
	_, err = c.State(ctx, api.StateRead{})
	require.NoError(t, err)
	assert.Equal(t, map[string]uint64{api.ReloadDivergence: 1, api.ReloadRequested: 1}, reported)

	mu.Lock()
	counts[api.ReloadRequested] = 5
	mu.Unlock()
	_, err = c.Apply(ctx, testManifest(), nil, nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]uint64{api.ReloadDivergence: 1, api.ReloadRequested: 2}, reported)

	mu.Lock()
	counts[api.ReloadRequested] = 4
	mu.Unlock()
	_, err = c.State(ctx, api.StateRead{})
	require.NoError(t, err)
	mu.Lock()
	counts[api.ReloadRequested] = 5
	mu.Unlock()
	_, err = c.State(ctx, api.StateRead{})
	require.NoError(t, err)
	assert.Equal(t, map[string]uint64{api.ReloadDivergence: 1, api.ReloadRequested: 2}, reported,
		"an answer overtaken by a later one must not count that reload twice")
}
