//
//  Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
//
//  Licensed under the Apache License, Version 2.0 (the "License");
//  you may not use this file except in compliance with the License.
//  You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
//  Unless required by applicable law or agreed to in writing, software
//  distributed under the License is distributed on an "AS IS" BASIS,
//  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
//  See the License for the specific language governing permissions and
//  limitations under the License.
//

package chunker

import (
	"strings"
	"testing"

	"ragflow/internal/ingestion/component/schema"
)

func TestEstonianLawChunker(t *testing.T) {
	component, err := newChunkerByName(ComponentNameEstonianLawChunker, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := "=====\nNäS § 6¹ lg 1 | Pädevus | Esimene.\nNäS § 6¹ lg 1² | Pädevus | Teine.\n\n=====\nNäS § 61 | Muu | Kolmas.\n"
	out, err := component.Invoke(t.Context(), nil, map[string]any{"name": "a.txt", "json": []map[string]any{{"text": text, "doc_type_kwd": "text"}}})
	if err != nil {
		t.Fatal(err)
	}
	chunks, ok := schema.ChunkCarrierToMaps(out["chunks"])
	if !ok || len(chunks) != 3 {
		t.Fatalf("got %v", out)
	}
	first := "NäS § 6¹ lg 1 | Pädevus | Esimene.\nNäS § 6¹ lg 1² | Pädevus | Teine."
	for i, want := range [][2]string{
		{"NäS § 6¹ lg 1 | Pädevus | Esimene.", first},
		{"NäS § 6¹ lg 1² | Pädevus | Teine.", first},
		{"NäS § 61 | Muu | Kolmas.", "NäS § 61 | Muu | Kolmas."},
	} {
		if chunks[i]["text"] != want[0] || chunks[i]["mom"] != want[1] {
			t.Errorf("chunk %d: got %q in %q", i, chunks[i]["text"], chunks[i]["mom"])
		}
	}
}

func TestEstonianLawChunkerRefusesOtherText(t *testing.T) {
	if _, err := estonianLawChunks("Tavaline tekst.\n=====\nNäS § 1 | Tekst."); err == nil {
		t.Error("want an error")
	}
	if chunks, err := estonianLawChunks(""); err != nil || len(chunks) != 0 {
		t.Errorf("got %v, error %v", chunks, err)
	}
}

func TestEstonianLawChunkerDividesLongSection(t *testing.T) {
	line := strings.Repeat("õ", 6000)
	chunks, err := estonianLawChunks("=====\n" + strings.Repeat(line+"\n", 9))
	if err != nil || len(chunks) != 9 {
		t.Fatalf("got %d chunks, error %v", len(chunks), err)
	}
	for i, chunk := range chunks {
		if want := []int{4, 4, 4, 4, 4, 4, 4, 4, 1}[i]; strings.Count(chunk.Mom, line) != want {
			t.Errorf("chunk %d: parent has %d lines, want %d", i, strings.Count(chunk.Mom, line), want)
		}
	}
}
