// Copyright(C) 2026 InfiniFlow, Inc. All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

#pragma once

#include <string>
#include <utility>
#include <vector>

// Estonian word analysis for the search index, based on the Vabamorf
// morphological analyzer (vabamorf/README.md).
//
// Estonian has 14 cases, stem changes ("võlg" -> "võla") and free compounding,
// so a suffix stemmer is not sufficient. Both functions depend only on their
// argument: the same word gives the same result in a document and in a query.
// They are safe to call from several threads.
namespace estonian {

// Returns the base form of one lower-case word: "kindlustusele" ->
// "kindlustus", "makstakse" -> "maksma". Regular derivations are reduced to the
// word that they come from: "maksmine" -> "maksma", "tahtlikult" -> "tahtlik".
// A token that contains a character that is not a letter is returned unchanged.
std::string Lemma(const std::string &word);

// Appends the base forms of the parts of a compound: "sõidukijuht" ->
// {"sõiduk", "juht"}. The argument is a result of Lemma. A word that is not a
// compound is appended unchanged.
void CompoundParts(const std::string &lemma, std::vector<std::string> &parts);

// Prepares text for the split into words: joins a letter and a combining mark
// ("o" + U+0303 -> "õ", usual in text from PDF files), removes soft hyphens,
// and removes the case ending after an abbreviation or a number: "AS-i" -> "AS",
// "§-des" -> "§", "PPA-le" -> "PPA". Byte offsets change.
std::string NormalizeText(const std::string &text);

// Joins a superscript number to the number before it: {"6", "¹"} -> {"6¹"}.
// Estonian laws number an inserted section in this way, and § 6¹ is not § 6.
// positions, if not null, holds the start and end offset of each token.
void AttachSuperscripts(std::vector<std::string> &tokens, std::vector<std::pair<unsigned, unsigned>> *positions);

} // namespace estonian
