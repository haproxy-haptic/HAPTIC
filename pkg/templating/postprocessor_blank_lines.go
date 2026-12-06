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

package templating

import "strings"

// CollapseBlankLinesProcessor replaces each run of empty or whitespace-only
// (space, tab) lines after a line break with one empty line. Its output equals
// replacing the regular expression `\n([ \t]*\n)+` with "\n\n", in one pass.
type CollapseBlankLinesProcessor struct{}

func (*CollapseBlankLinesProcessor) postProcessCacheable() bool {
	return true
}

func (*CollapseBlankLinesProcessor) postProcessTotal() bool {
	return true
}

// Process collapses runs of blank lines in input.
func (*CollapseBlankLinesProcessor) Process(input string) (string, error) {
	var builder strings.Builder
	builder.Grow(len(input))
	for start := 0; start < len(input); {
		newline := strings.IndexByte(input[start:], '\n')
		if newline < 0 {
			builder.WriteString(input[start:])
			break
		}
		lineEnd := start + newline
		builder.WriteString(input[start : lineEnd+1])
		start = lineEnd + 1
		if next := blankLineRunEnd(input, start); next > start {
			builder.WriteByte('\n')
			start = next
		}
	}
	return builder.String(), nil
}

// blankLineRunEnd returns the offset after the blank lines that begin at start,
// or start when the line there is not blank or has no line break.
func blankLineRunEnd(input string, start int) int {
	end := start
	for offset := end; offset < len(input); offset++ {
		switch input[offset] {
		case ' ', '\t':
		case '\n':
			end = offset + 1
		default:
			return end
		}
	}
	return end
}
