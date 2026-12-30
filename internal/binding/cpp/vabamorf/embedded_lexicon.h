// RAGFlow addition, not part of upstream Vabamorf.
//
// Vabamorf reads its lexicon (et.dct) from a named file. RAGFlow compiles the
// lexicon into the tokenizer library instead, so that the Estonian analyzer can
// never be missing or differ between two installations: an index and a query
// match only when both were analyzed with the same lexicon.
#pragma once

#include <cstdio>

namespace ragflow {
namespace vabamorf {

// File name that selects the lexicon compiled into this library.
constexpr char kEmbeddedLexiconName[] = ":embedded:et.dct";

// Opens the compiled-in lexicon for reading when name is kEmbeddedLexiconName,
// otherwise returns nullptr. The caller closes the stream.
std::FILE *OpenEmbeddedLexicon(const char *name);

} // namespace vabamorf
} // namespace ragflow
