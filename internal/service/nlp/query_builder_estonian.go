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

package nlp

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"ragflow/internal/engine/types"
	"ragflow/internal/tokenizer"
)

// Weights of the parts of a compound, relative to the compound itself.
const (
	estonianCompoundPhraseBoost = 0.5
	estonianCompoundPartBoost   = 0.2
)

// estonianStopWords holds base forms: question words, conjunctions, pronouns,
// "ei" (not), "olema" (to be) and the modal verbs of a question ("Kas ma võin
// ...", "Millal peab ..."). Words that carry a condition, such as "ilma" (without)
// or "kuni" (until), are not in the list.
var estonianStopWords = func() map[string]struct{} {
	words := strings.Fields(`
		kas kes mis kus kust kuhu millal kuidas miks mitu milline missugune kumb palju
		ja ning või ega ehk et kui nagu kuid aga vaid siis sest ka veel juba nii
		mina sina tema meie teie nemad see too ise oma
		ei olema võima saama pidama tohtima palun`)
	set := make(map[string]struct{}, len(words))
	for _, w := range words {
		set[w] = struct{}{}
	}
	return set
}()

func isEstonian(language string) bool {
	return strings.EqualFold(strings.TrimSpace(language), "estonian")
}

// questionEstonian builds the full-text query for a dataset in Estonian. The
// English branch of Question removes words that Estonian also has ("on", "as")
// and adds English synonyms; the Chinese branch takes short questions and
// questions with many non-ASCII letters, which are usual in Estonian.
func (qb *QueryBuilder) questionEstonian(txt string, language string) (*types.MatchTextExpr, []string) {
	cleaned := strings.TrimSpace(rePunct.ReplaceAllString(strings.ToLower(txt), " "))
	tok := tokenizer.New(language)
	tokenized, err := tok.Tokenize(cleaned)
	if err != nil {
		tokenized = cleaned
	}

	all := make([]string, 0)
	for _, t := range strings.Fields(tokenized) {
		if t = reLeadSign.ReplaceAllString(reCleanQuote.ReplaceAllString(t, ""), ""); t != "" {
			all = append(all, t)
		}
	}
	tks := make([]string, 0, len(all))
	for _, t := range all {
		if _, stop := estonianStopWords[t]; !stop {
			tks = append(tks, t)
		}
	}
	if len(tks) == 0 {
		tks = all
	}
	if len(tks) > 256 {
		tks = tks[:256]
	}
	if len(tks) == 0 {
		return nil, tks
	}

	weights := qb.termWeight.Weights(tks, false, language)
	q := make([]string, 0, 2*len(weights))
	for _, tw := range weights {
		term := qb.SubSpecialChar(tw.Term)
		if term == "" {
			continue
		}
		clause := fmt.Sprintf("%s^%.4f", term, tw.Weight)
		if parts := estonianCompoundParts(tok, tw.Term); len(parts) > 0 {
			clause += fmt.Sprintf(` "%s"~2^%.4f`, strings.Join(parts, " "), tw.Weight*estonianCompoundPhraseBoost)
			for _, part := range parts {
				clause += fmt.Sprintf(" %s^%.4f", part, tw.Weight*estonianCompoundPartBoost)
			}
		}
		q = append(q, "("+clause+")")
	}
	// Adjacent words: "53 lg", "lepingu ülesütlemine".
	for i := 1; i < len(weights); i++ {
		left, right := qb.SubSpecialChar(weights[i-1].Term), qb.SubSpecialChar(weights[i].Term)
		if left != "" && right != "" {
			q = append(q, fmt.Sprintf(`"%s %s"^%.4f`, left, right, max(weights[i-1].Weight, weights[i].Weight)*2))
		}
	}
	if len(q) == 0 {
		return nil, tks
	}
	return &types.MatchTextExpr{
		Fields:       qb.queryFields,
		MatchingText: strings.Join(q, " "),
		TopN:         100,
		ExtraOptions: map[string]interface{}{"original_query": txt},
	}, tks
}

// estonianCompoundParts returns the base forms of the parts of a compound, or
// nil for a word that is not a compound.
func estonianCompoundParts(tok tokenizer.Tokenizer, term string) []string {
	fine, err := tok.FineGrainedTokenize(term)
	if err != nil {
		return nil
	}
	parts := strings.Fields(fine)
	if len(parts) < 2 {
		return nil
	}
	kept := parts[:0]
	for _, part := range parts {
		if utf8.RuneCountInString(part) > 1 {
			kept = append(kept, part)
		}
	}
	return kept
}

// withCompoundParts puts the parts of each Estonian compound after it, so that
// "kindlustusmakse" is similar to "kindlustuse makse". Tokens of a dataset in
// another language are returned unchanged.
func withCompoundParts(tks []string, language string) []string {
	if !isEstonian(language) {
		return tks
	}
	tok := tokenizer.New(language)
	out := make([]string, 0, len(tks)*3/2)
	for _, t := range tks {
		out = append(out, t)
		out = append(out, estonianCompoundParts(tok, t)...)
	}
	return out
}
