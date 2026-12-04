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

package deployplan

import (
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
)

// Caps is what one pod can do at runtime: what its HAProxy version accepts and
// which op kinds its agent executes.
type Caps struct {
	Hardening       bool
	PurgeServers    bool
	PurgeBackends   bool
	DynamicServers  bool            // add server / del server
	DynamicBackends bool            // add backend / del backend, 3.4+
	ServerDefaults  bool            // add server ... from be:, 3.5+
	ServerInitState bool            // add server ... init-state up, 3.1+
	AgentOps        map[string]bool // nil: the agent executes every kind
}

// CapsFor derives the capabilities of a pod running haproxyVersion whose agent
// reported agentOps. An unreadable version leaves every capability false, so a
// pod HAPTIC cannot identify reloads instead of receiving ops it may reject.
func CapsFor(haproxyVersion string, agentOps []string) Caps {
	caps := Caps{}
	if len(agentOps) > 0 {
		caps.AgentOps = make(map[string]bool, len(agentOps))
		for _, kind := range agentOps {
			caps.AgentOps[kind] = true
		}
	}
	major, minor, ok := api.ParseSeries(haproxyVersion)
	if !ok {
		return caps
	}
	atLeast := func(minorVersion int) bool {
		return major > 3 || (major == 3 && minor >= minorVersion)
	}
	caps.DynamicServers = atLeast(0)
	caps.ServerInitState = atLeast(1)
	caps.DynamicBackends = atLeast(4)
	caps.ServerDefaults = atLeast(5)
	caps.Hardening = atLeast(5) && caps.AgentOps[api.OpHardeningSet]
	caps.PurgeServers = caps.ServerDefaults && caps.executes(api.OpServerPurge)
	caps.PurgeBackends = caps.ServerDefaults && caps.executes(api.OpBackendPurge)
	return caps
}

// executes reports whether the pod's agent runs this op kind.
func (c *Caps) executes(kind string) bool {
	return c.AgentOps == nil || c.AgentOps[kind]
}
