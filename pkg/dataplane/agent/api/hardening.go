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

package api

import "regexp"

var hardeningName = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)
var hardeningOption = regexp.MustCompile(`^(reject|delete)-[a-z0-9-]+$`)

func IsBuiltinHardeningProfile(name string) bool {
	return name == "trusted" || name == "untrusted" || name == "basic-web"
}

func ValidHardeningProfile(name string) bool {
	return hardeningName.MatchString(name) && !IsBuiltinHardeningProfile(name) && name != "auto"
}

func ValidHardeningOption(name string) bool { return hardeningOption.MatchString(name) }

type HardeningEdit struct {
	Profiles []string        `json:"profiles"`
	Flags    []HardeningFlag `json:"flags"`
}

type HardeningFlag struct {
	Profile string `json:"profile"`
	Option  string `json:"option"`
	Value   string `json:"value"`
}
