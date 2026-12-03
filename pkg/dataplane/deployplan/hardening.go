// Copyright 2026 Philipp Hossner
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package deployplan

import (
	"strings"

	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/agent/api"
	"github.com/haproxy-haptic/HAPTIC/pkg/dataplane/renderplan"
)

func (b *builder) hardeningChange(s *renderplan.Section) {
	profile, option, found := strings.Cut(s.Name, ":")
	if !found || !api.ValidHardeningOption(option) || !b.caps.Hardening {
		b.failf("hardening profile %s requires a reload", profile)
		return
	}
	if value := hardeningFlagValue(s, option); value != "" {
		b.hardeningFlags = append(b.hardeningFlags, api.HardeningFlag{Profile: profile, Option: option, Value: value})
		return
	}
	b.failf("hardening option %s has unexpected rendered content", s.Name)
}

func hardeningFlagValue(s *renderplan.Section, option string) string {
	for _, value := range []string{"on", "off"} {
		if sectionHasText(s, "  "+option+" "+value+"\n") {
			return value
		}
	}
	return ""
}

func sectionHasText(s *renderplan.Section, text string) bool {
	if s.TextKnown {
		return s.Text == text
	}
	return s.Length == len(text) && s.TextDigest == renderplan.DigestString(text)
}

func (b *builder) hardeningBoundary(s *renderplan.Section) bool {
	if !s.TextKnown {
		exact := b.nextIndex.sections[sectionKey{s.Kind, s.Name}]
		if exact == nil || !sameSectionText(s, exact) {
			return false
		}
		s = exact
	}
	return s.TextKnown && strings.HasPrefix(strings.TrimLeft(s.Text, " \t\n"), "global\n")
}

// The managed block must end before raw configuration can append or override an option.
func (b *builder) managedHardeningProfiles(sections []renderplan.Section) ([]string, bool) {
	var profiles []string
	var current string
	closed := false
	for i := range sections {
		s := &sections[i]
		if current != "" && s.Kind != renderplan.SectionKindHardening {
			if !b.hardeningBoundary(s) {
				return nil, false
			}
			current = ""
			closed = true
		}
		if s.Kind != renderplan.SectionKindHardening {
			continue
		}
		if closed {
			return nil, false
		}
		profile, item, _ := strings.Cut(s.Name, ":")
		parent, isHeader := strings.CutPrefix(item, "from:")
		if !isHeader {
			if profile != current || !api.ValidHardeningOption(item) || hardeningFlagValue(s, item) == "" {
				return nil, false
			}
			continue
		}
		if !api.ValidHardeningProfile(profile) || !sectionHasText(s, "http-hardening "+profile+" from "+parent+"\n") {
			return nil, false
		}
		current = profile
		profiles = append(profiles, profile)
	}
	return profiles, len(profiles) > 0
}

func (b *builder) finishHardening() {
	if len(b.hardeningFlags) == 0 || b.reload {
		return
	}
	_, previousManaged := b.managedHardeningProfiles(b.prev.Sections)
	profiles, ok := b.managedHardeningProfiles(b.next.Sections)
	if !previousManaged || !ok || len(b.hardeningFlags) > api.MaxOpsPerApply {
		b.failf("hardening edits exceed the managed runtime operation")
		return
	}
	b.push(groupServerUpdate, api.Op{Kind: api.OpHardeningSet, Hardening: &api.HardeningEdit{Profiles: profiles, Flags: b.hardeningFlags}})
}
