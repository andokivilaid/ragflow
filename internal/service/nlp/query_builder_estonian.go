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
	"unicode"
	"unicode/utf8"

	"ragflow/internal/engine/types"
	"ragflow/internal/tokenizer"
)

// Weights relative to a word of the question.
const (
	estonianCompoundPhraseBoost = 0.5
	estonianCompoundPartBoost   = 0.2
	// Estonian word order is free, so adjacent words say little. A pair with a
	// number is a citation: "lg 2", "võs 218".
	estonianPairBoost       = 0.1
	estonianNumberPairBoost = 2.0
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
	// The analyzer gets the text as it is, as at indexing: it needs the hyphen
	// and the capitals of "AS-i" to remove the case ending.
	tok := tokenizer.New(language)
	tokenized, err := tok.Tokenize(txt)
	if err != nil {
		tokenized = rePunct.ReplaceAllString(strings.ToLower(txt), " ")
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

	// The engine weighs words by how rare they are. TermWeightDealer.Weights
	// has no Estonian words and would weigh them by their length.
	q := make([]string, 0, 2*len(tks))
	for _, t := range tks {
		term := qb.SubSpecialChar(t)
		if term == "" {
			continue
		}
		clause := term
		if parts := estonianCompoundParts(tok, t); len(parts) > 0 {
			clause += fmt.Sprintf(` "%s"~2^%.1f`, strings.Join(parts, " "), estonianCompoundPhraseBoost)
			for _, part := range parts {
				clause += fmt.Sprintf(" %s^%.1f", part, estonianCompoundPartBoost)
			}
		}
		q = append(q, "("+clause+")")
	}
	for i := 1; i < len(tks); i++ {
		left, right := qb.SubSpecialChar(tks[i-1]), qb.SubSpecialChar(tks[i])
		if left != "" && right != "" {
			boost := estonianPairBoost
			if startsWithDigit(tks[i-1]) || startsWithDigit(tks[i]) {
				boost = estonianNumberPairBoost
			}
			q = append(q, fmt.Sprintf(`"%s %s"^%.1f`, left, right, boost))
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

func startsWithDigit(word string) bool {
	first, _ := utf8.DecodeRuneInString(word)
	return unicode.IsDigit(first)
}

// estonianHighlightWords adds the words of the texts whose base form is a
// keyword: the keyword "kohus" is "kohtu" or "kohtule" in a text.
func estonianHighlightWords(keywords []string, texts []string, language string) []string {
	wanted := make(map[string]struct{}, len(keywords))
	for _, k := range keywords {
		wanted[k] = struct{}{}
	}
	tok := tokenizer.New(language)
	seen := make(map[string]struct{})
	for _, text := range texts {
		for word := range strings.FieldsFuncSeq(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) }) {
			if _, ok := seen[word]; ok {
				continue
			}
			seen[word] = struct{}{}
			base, err := tok.Tokenize(word)
			if err != nil || base == word {
				continue
			}
			if _, ok := wanted[base]; ok {
				keywords = append(keywords, word)
			}
		}
	}
	return keywords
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
