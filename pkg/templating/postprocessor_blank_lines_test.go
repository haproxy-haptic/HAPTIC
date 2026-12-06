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

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// blankLineRunRegexp is the expression collapse_blank_lines replaces.
var blankLineRunRegexp = regexp.MustCompile(`\n([ \t]*\n)+`)

func TestCollapseBlankLinesMatchesRegexReplacement(t *testing.T) {
	inputs := []string{
		"",
		"\n",
		"\n\n",
		"\n\n\n",
		"a",
		"a\nb",
		"a\n\nb",
		"a\n\n\n\nb",
		"a\n  \n\t\n \t \nb",
		"a\n  b\n\n  c\n",
		"  \n\nleading whitespace line",
		"\n  \n",
		"trailing\n\n  ",
		"trailing\n \t",
		"carriage\r\n\r\nreturn",
		"a\n\v\nb",
		syntheticRenderedConfig(50),
	}
	processor := &CollapseBlankLinesProcessor{}
	for _, input := range inputs {
		got, err := processor.Process(input)
		require.NoError(t, err)
		assert.Equal(t, blankLineRunRegexp.ReplaceAllString(input, "\n\n"), got, "input %q", input)
	}
}

func FuzzCollapseBlankLinesMatchesRegexReplacement(f *testing.F) {
	for _, seed := range []string{"", "a\n\n b", "\n \t\n\n", "x\n\t\ny\n"} {
		f.Add(seed)
	}
	processor := &CollapseBlankLinesProcessor{}
	f.Fuzz(func(t *testing.T, input string) {
		got, err := processor.Process(input)
		require.NoError(t, err)
		require.Equal(t, blankLineRunRegexp.ReplaceAllString(input, "\n\n"), got)
	})
}

func TestNewPostProcessorBuildsCollapseBlankLines(t *testing.T) {
	processor, err := NewPostProcessor(PostProcessorConfig{Type: PostProcessorTypeCollapseBlankLines})
	require.NoError(t, err)
	require.IsType(t, &CollapseBlankLinesProcessor{}, processor)
	assert.True(t, postProcessorChainCacheable([]PostProcessor{processor}))
	assert.True(t, postProcessorChainBatchable([]PostProcessor{processor}))
}

// BenchmarkCollapseBlankLines compares the regexp template post-processor with
// collapse_blank_lines on a rendered configuration of about 160 KB.
func BenchmarkCollapseBlankLines(b *testing.B) {
	input := syntheticRenderedConfig(2000)
	template, err := NewTemplatePostProcessor(
		`{{- regexp("\\n([ \\t]*\\n)+").ReplaceAll(input, "\n\n") -}}`,
		buildScriggoGlobals(nil, nil, nil),
	)
	require.NoError(b, err)
	processors := map[string]PostProcessor{
		"template_regexp":      template,
		"collapse_blank_lines": &CollapseBlankLinesProcessor{},
	}
	for name, processor := range processors {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			for b.Loop() {
				benchResultString, benchResultErr = processor.Process(input)
			}
		})
	}
}

// syntheticRenderedConfig mimics template output: indented sections separated
// by runs of empty and whitespace-only lines that empty snippets leave behind.
func syntheticRenderedConfig(backends int) string {
	var builder strings.Builder
	builder.WriteString("global\n  daemon\n\n")
	for index := range backends {
		fmt.Fprintf(&builder, "backend app-%04d\n  balance roundrobin\n", index)
		for run := range index % 4 {
			builder.WriteString(strings.Repeat(" ", 2*run) + "\n")
		}
		fmt.Fprintf(&builder, "  server s1 10.0.%d.%d:8080 check\n\t\n\n", index/250, index%250)
	}
	return builder.String()
}
