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

//go:build manual

package nlp

import (
	"slices"
	"strings"
	"testing"
	"time"

	"ragflow/internal/tokenizer"
)

func initEstonianTest(t *testing.T) *QueryBuilder {
	t.Helper()
	if err := tokenizer.Init(&tokenizer.PoolConfig{MinSize: 1, MaxSize: 1, IdleTimeout: 5 * time.Second, AcquireTimeout: 5 * time.Second}); err != nil {
		t.Fatalf("Failed to initialize pool: %v", err)
	}
	t.Cleanup(tokenizer.Close)
	return NewQueryBuilder()
}

func TestQueryBuilder_Question_Estonian(t *testing.T) {
	qb := initEstonianTest(t)
	tests := []struct {
		name     string
		question string
		keywords []string
		contains []string
	}{
		{
			name:     "question words go, words that English also has stay",
			question: "Millal on kindlustusandjal tagasinõue?",
			keywords: []string{"kindlustusandja", "tagasinõue"},
			contains: []string{`"kindlustus andja"~2`, `"kindlustusandja tagasinõue"`},
		},
		{
			name:     "short question",
			question: "Lepingu ülesütlemine",
			keywords: []string{"leping", "ülesütlema"},
			contains: []string{`"leping ülesütlema"`},
		},
		{
			name:     "section number, one-digit subsection included",
			question: "Mida ütleb § 53 lg 4?",
			keywords: []string{"ütlema", "53", "lg", "4"},
			contains: []string{`"53 lg"`, `"lg 4"`},
		},
		{
			name:     "superscript",
			question: "§ 6¹ lg 2",
			keywords: []string{"6¹", "lg", "2"},
			contains: []string{`"6¹ lg"`},
		},
		{
			name:     "only question words",
			question: "Mis see on?",
			keywords: []string{"mis", "see", "olema"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expr, keywords := qb.Question(tt.question, "", 0.3, "Estonian")
			if expr == nil {
				t.Fatal("Question returned no expression")
			}
			if !slices.Equal(keywords, tt.keywords) {
				t.Errorf("keywords = %q, want %q", keywords, tt.keywords)
			}
			for _, want := range tt.contains {
				if !strings.Contains(expr.MatchingText, want) {
					t.Errorf("query %q does not contain %q", expr.MatchingText, want)
				}
			}
			if got := expr.ExtraOptions["original_query"]; got != tt.question {
				t.Errorf("original_query = %q, want %q", got, tt.question)
			}
		})
	}

	if expr, keywords := qb.Question(" ?! ", "", 0.3, "Estonian"); expr != nil || len(keywords) != 0 {
		t.Errorf("Question without words = %v, %q, want nothing", expr, keywords)
	}
}

func TestTokenSimilarity_EstonianCompounds(t *testing.T) {
	qb := initEstonianTest(t)
	docs := [][]string{{"kindlustus", "makse", "tasuma"}, {"rahvusvaheline", "transport", "tasuma"}}
	got := TokenSimilarity([]string{"kindlustusmakse"}, docs, qb, "Estonian")
	if got[0] <= got[1] {
		t.Errorf("similarity = %v, want the text with the parts of the compound first", got)
	}
}

func TestTokenSimilarity_EstonianCitation(t *testing.T) {
	qb := initEstonianTest(t)
	query := []string{"53", "lg", "4"}
	docs := [][]string{{"53", "lg", "4"}, {"4", "aasta", "lg", "53"}}
	got := TokenSimilarity(query, docs, qb, "Estonian")
	if got[0] < 1.5*got[1] {
		t.Errorf("similarity = %v, want the citation far before the same numbers in another order", got)
	}
}

func TestEstonianHighlightWords(t *testing.T) {
	initEstonianTest(t)
	got := estonianHighlightWords([]string{"kohus"}, []string{"Hagi esitatakse kohtule. Kohtu otsus on lõplik."}, "Estonian")
	want := []string{"kohus", "kohtule", "kohtu"}
	if !slices.Equal(got, want) {
		t.Errorf("highlight words = %q, want %q", got, want)
	}
}
