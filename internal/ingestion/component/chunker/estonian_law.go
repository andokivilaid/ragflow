//	Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
//
//	Licensed under the Apache License, Version 2.0 (the "License");
//	you may not use this file except in compliance with the License.
//	You may obtain a copy of the License at
//
//	    http://www.apache.org/licenses/LICENSE-2.0
//
//	Unless required by applicable law or agreed to in writing, software
//	distributed under the License is distributed on an "AS IS" BASIS,
//	WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
//	See the License for the specific language governing permissions and
//	limitations under the License.
//
// EstonianLawChunker makes the chunks of Estonian legislation. The search uses one
// subsection (lõige), and the language model gets the complete section (§).
//
// The input is the text that the Riigi Teataja data source writes:
//
//	=====
//	LKindlS § 53 lg 1 | 3. jagu Tagasinõuded | Tagasinõue ... vastu | Kindlustusandjal on ...
//	LKindlS § 53 lg 2 | 3. jagu Tagasinõuded | Tagasinõue ... vastu | Kindlustusandjal on ...
//
// A line with "=====" starts a section, and each line after it is one subsection with
// its citation and headings. The chunker changes no character of a line: a superscript
// is part of the provision number (§ 6¹ is not § 61).
package chunker

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"

	"ragflow/internal/agent/runtime"
	"ragflow/internal/ingestion/component/schema"
)

// ComponentNameEstonianLawChunker is the name of the chunker in a pipeline.
const ComponentNameEstonianLawChunker = "EstonianLawChunker"

const (
	estonianLawSectionMark = "====="
	// estonianLawMaxParent is the maximum number of characters in a parent chunk. Only
	// a few sections are longer, for example the text of a treaty that has no sections.
	// The chunker divides these between two lines.
	estonianLawMaxParent = 30000
)

// EstonianLawChunkerComponent has no settings.
type EstonianLawChunkerComponent struct{}

// NewEstonianLawChunker creates the chunker.
func NewEstonianLawChunker(map[string]any) (runtime.Component, error) {
	return &EstonianLawChunkerComponent{}, nil
}

// Inputs describes the input.
func (c *EstonianLawChunkerComponent) Inputs() map[string]string { return ChunkerInputs }

// Outputs describes the output.
func (c *EstonianLawChunkerComponent) Outputs() map[string]string { return ChunkerOutputs }

// Invoke makes one chunk for each subsection, with the section as its parent.
func (c *EstonianLawChunkerComponent) Invoke(ctx context.Context, _ *gorm.DB, inputs map[string]any) (map[string]any, error) {
	if inputs == nil {
		return emptyOutputs(), nil
	}
	upstream, err := decodeChunkerFromUpstream(inputs)
	if err != nil {
		return inputErrorOutput(err), nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var text strings.Builder
	for _, item := range schema.PickChunks(upstream.Chunks, upstream.JSONResult) {
		text.WriteString(itemTextOrFallback(item))
		text.WriteString("\n")
	}
	chunks, err := estonianLawChunks(text.String())
	if err != nil {
		return nil, err
	}
	return chunkOutputs(chunks), nil
}

func estonianLawChunks(text string) ([]schema.ChunkDoc, error) {
	var chunks []schema.ChunkDoc
	var section []string
	length, started := 0, false
	flush := func() {
		parent := strings.Join(section, "\n")
		for _, line := range section {
			chunk := schema.ChunkDoc{DocType: "text", Mom: parent}
			setChunkText(&chunk, line)
			chunks = append(chunks, chunk)
		}
		section, length = nil, 0
	}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case line == estonianLawSectionMark:
			flush()
			started = true
		case !started:
			// Without the marks the citations are missing, and the answers cannot name the provision.
			return nil, fmt.Errorf("%s: the text does not start with a line %q; "+
				"use this chunker only for documents of the Riigi Teataja data source",
				ComponentNameEstonianLawChunker, estonianLawSectionMark)
		default:
			size := utf8.RuneCountInString(line) + 1
			if length > 0 && length+size > estonianLawMaxParent {
				flush()
			}
			section = append(section, line)
			length += size
		}
	}
	flush()
	return chunks, nil
}

func init() {
	registerCustomChunker(ComponentNameEstonianLawChunker, NewEstonianLawChunker)
}
