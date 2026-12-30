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

#include "estonian_morphology.h"

#include "vabamorf/embedded_lexicon.h"
#include "vabamorf/lib/etana/etmrf.h"

#include <algorithm>
#include <cctype>
#include <cstring>
#include <memory>
#include <mutex>
#include <shared_mutex>
#include <stdexcept>
#include <string_view>
#include <unordered_map>
#include <unordered_set>
#include <utility>

namespace estonian {
namespace {

// The most frequent base form of ambiguous word forms, sorted by word.
// vabamorf/README.md describes how the table is made.
struct LemmaChoice {
    const char *word;
    const char *lemma;
};
const LemmaChoice kLemmaChoices[] = {
#include "estonian_lemma_choices.inc"
};

// Base forms that lose against another base form of the same word form, sorted.
// For word forms that kLemmaChoices does not have: kahi, kahju for "kahjudest".
struct LemmaPreference {
    const char *rejected;
    const char *preferred;
};
const LemmaPreference kLemmaPreferences[] = {
#include "estonian_lemma_preferences.inc"
};

constexpr std::size_t kCacheLimit = 1 << 18;

std::wstring ToWide(const std::string &utf8) {
    std::wstring wide;
    wide.reserve(utf8.size());
    for (std::size_t i = 0; i < utf8.size();) {
        const unsigned char lead = utf8[i];
        const int length = lead < 0x80 ? 1 : lead >= 0xF0 ? 4 : lead >= 0xE0 ? 3 : 2;
        if (i + length > utf8.size()) {
            break;
        }
        unsigned code = length == 1 ? lead : lead & (0xFF >> (length + 1));
        for (int k = 1; k < length; ++k) {
            code = (code << 6) | (static_cast<unsigned char>(utf8[i + k]) & 0x3F);
        }
        wide.push_back(code > 0xFFFF ? L'\uFFFD' : static_cast<wchar_t>(code));
        i += length;
    }
    return wide;
}

std::string ToUTF8(const std::wstring &wide) {
    std::string utf8;
    for (const wchar_t c : wide) {
        const unsigned code = static_cast<unsigned>(c);
        if (code < 0x80) {
            utf8.push_back(static_cast<char>(code));
        } else if (code < 0x800) {
            utf8.push_back(static_cast<char>(0xC0 | (code >> 6)));
            utf8.push_back(static_cast<char>(0x80 | (code & 0x3F)));
        } else {
            utf8.push_back(static_cast<char>(0xE0 | (code >> 12)));
            utf8.push_back(static_cast<char>(0x80 | ((code >> 6) & 0x3F)));
            utf8.push_back(static_cast<char>(0x80 | (code & 0x3F)));
        }
    }
    return utf8;
}

// The letters that Estonian words use, foreign names included: ASCII, Latin-1
// and Latin Extended-A. The explicit ranges keep the result independent of the
// process locale.
bool IsLower(wchar_t c) { return (c >= L'a' && c <= L'z') || (c >= 0xDF && c <= 0xFF && c != 0xF7) || (c >= 0x100 && c <= 0x17F); }

wchar_t Upper(wchar_t c) {
    if ((c >= L'a' && c <= L'z') || (c >= 0xE0 && c <= 0xFE && c != 0xF7)) {
        return c - 0x20;
    }
    if (c == 0x161 || c == 0x17E) { // š, ž
        return c - 1;
    }
    return c;
}

wchar_t Lower(wchar_t c) {
    if ((c >= L'A' && c <= L'Z') || (c >= 0xC0 && c <= 0xDE && c != 0xD7)) {
        return c + 0x20;
    }
    if (c == 0x160 || c == 0x17D) { // Š, Ž
        return c + 1;
    }
    return c;
}

bool EndsWith(const std::wstring &text, const wchar_t *suffix) {
    const std::size_t length = std::wcslen(suffix);
    return text.size() >= length && text.compare(text.size() - length, length, suffix) == 0;
}

std::wstring Without(std::wstring text, wchar_t mark) {
    text.erase(std::remove(text.begin(), text.end(), mark), text.end());
    return text;
}

const char *FindChoice(const std::string &word) {
    const auto it = std::lower_bound(std::begin(kLemmaChoices), std::end(kLemmaChoices), word,
                                     [](const LemmaChoice &choice, const std::string &key) { return key.compare(choice.word) > 0; });
    return it != std::end(kLemmaChoices) && word == it->word ? it->lemma : nullptr;
}

bool IsPreferred(const std::string &preferred, const std::string &rejected) {
    const auto key = std::make_pair(std::string_view(rejected), std::string_view(preferred));
    const auto it = std::lower_bound(std::begin(kLemmaPreferences), std::end(kLemmaPreferences), key,
                                     [](const LemmaPreference &row, const auto &k) {
                                         return std::make_pair(std::string_view(row.rejected), std::string_view(row.preferred)) < k;
                                     });
    return it != std::end(kLemmaPreferences) && key.first == it->rejected && key.second == it->preferred;
}

struct Analysis {
    std::wstring root; // '_' between the parts of a compound, '=' before some suffixes
    wchar_t pos;       // S noun, A adjective, C comparative, V verb, D adverb, ...
    std::wstring form; // "sg g", "tud", ...
};

enum class Guess { kNo, kYes };

// Not safe for concurrent use: Vabamorf keeps its input queue in the object.
class Analyzer {
public:
    Analyzer() {
        FSCInit();
        try {
            morf_ = std::make_unique<ETMRFAS>(0, CFSFileName(ragflow::vabamorf::kEmbeddedLexiconName), CFSFileName(""));
        } catch (...) {
            // Vabamorf throws types that do not derive from std::exception.
            throw std::runtime_error("cannot open the embedded Estonian lexicon");
        }
    }

    std::vector<Analysis> Analyze(const std::wstring &word, Guess guess) {
        std::vector<Analysis> result;
        try {
            morf_->Clr();
            morf_->SetMaxTasand();
            MRF_FLAGS_BASE_TYPE flags = MF_DFLT_MORFA & ~MF_V0TAKOKKU;
            if (guess == Guess::kYes) {
                flags = (flags | MF_OLETA) & ~MF_PIKADVALED;
            }
            morf_->SetFlags(flags);
            morf_->Set1(FSXSTRING(word.c_str()));
            LYLI item;
            if (!morf_->Flush(item)) {
                return result;
            }
            item.ptr.pMrfAnal->StrctKomadLahku();
            for (int i = 0; i < item.ptr.pMrfAnal->idxLast; ++i) {
                const MRFTUL &tul = *(*item.ptr.pMrfAnal)[i];
                std::wstring root(static_cast<const wchar_t *>(tul.tyvi));
                std::transform(root.begin(), root.end(), root.begin(), Lower);
                root = Without(root, L'+'); // kindla+ks_määra
                std::wstring form(static_cast<const wchar_t *>(tul.vormid));
                while (!form.empty() && (form.back() == L',' || form.back() == L' ')) {
                    form.pop_back();
                }
                if (!root.empty()) {
                    result.push_back({std::move(root), tul.sl[0], std::move(form)});
                }
            }
        } catch (...) {
            // A word that Vabamorf cannot process has no analysis.
            result.clear();
        }
        return result;
    }

    // Lexicon analyses of a lower-case word, as a common word and otherwise as a name.
    std::vector<Analysis> Known(const std::wstring &word) {
        std::vector<Analysis> result = Analyze(word, Guess::kNo);
        if (result.empty()) {
            std::wstring name = word;
            name[0] = Upper(name[0]);
            if (name != word) {
                result = Analyze(name, Guess::kNo);
            }
        }
        return result;
    }

    // The base form of one analysis, '_' kept.
    std::wstring BaseForm(const Analysis &analysis, const std::wstring &word) {
        std::wstring root = analysis.root;
        if (analysis.pos == L'V' && analysis.form == L"neg" && root == word) {
            return root; // ei
        }
        if (analysis.pos == L'V') {
            return Without(root, L'=') + L"ma";
        }
        // Participles that the lexicon derives from a verb: kahjusta=tu(d).
        for (const wchar_t *suffix : {L"=tud", L"=tu", L"=dud", L"=du", L"=nud", L"=nu"}) {
            if (EndsWith(root, suffix)) {
                // The stem can differ from the verb: arvesse_võe=tu -> arvesse_võtma
                const std::wstring part = LastPart(root);
                const std::wstring participle = Without(part, L'=') + (part.back() == L'd' ? L"" : L"d");
                for (const Analysis &a : Analyze(participle, Guess::kNo)) {
                    if (IsParticiple(a)) {
                        return root.substr(0, root.size() - part.size()) + Without(a.root, L'=') + L"ma";
                    }
                }
                root.resize(root.size() - std::wcslen(suffix));
                return Without(root, L'=') + L"ma";
            }
        }
        root = Without(root, L'=');
        // The other ones have an adjective and a noun: kindlustatud, kindlustatu.
        if (analysis.pos == L'A' && (EndsWith(root, L"tud") || EndsWith(root, L"dud") || EndsWith(root, L"nud"))) {
            root.pop_back();
            return root;
        }
        // kohaldatava, heaks_kiitmata -> kohaldama, heaks_kiitma
        if ((analysis.pos == L'A' || analysis.pos == L'S') && (EndsWith(root, L"v") || EndsWith(root, L"mata"))) {
            const std::wstring part = LastPart(root);
            for (const Analysis &a : Analyze(part, Guess::kNo)) {
                if (IsParticiple(a)) {
                    return root.substr(0, root.size() - part.size()) + Without(a.root, L'=') + L"ma";
                }
            }
        }
        // maksmine -> maksma
        if (analysis.pos == L'S' && root.size() > 5 && EndsWith(root, L"mine")) {
            const std::wstring verb = root.substr(0, root.size() - 4) + L"ma";
            for (const Analysis &a : Analyze(LastPart(verb), Guess::kNo)) {
                if (a.pos == L'V' && a.form == L"ma") {
                    return verb;
                }
            }
        }
        // tahtlikult -> tahtlik. Short ones have a meaning of their own: ainult.
        if (analysis.pos == L'D' && word.size() > 6 && EndsWith(word, L"lt")) {
            for (const Analysis &a : Analyze(word.substr(0, word.size() - 2), Guess::kNo)) {
                if (a.pos == L'A' && a.form == L"sg g") {
                    return BaseForm(a, word.substr(0, word.size() - 2));
                }
            }
        }
        return root;
    }

    std::wstring Lemma(const std::wstring &word) {
        std::wstring lemma = VerbLemma(word);
        // käesolev and olemasolev are adjectives, not forms of a verb.
        if (lemma.size() > 5 && EndsWith(lemma, L"olema") && word.compare(0, lemma.size() - 1, lemma.substr(0, lemma.size() - 2) + L"v") == 0) {
            lemma.replace(lemma.size() - 2, 2, L"v");
        }
        return lemma;
    }

    // The base form, with an adjective such as käesolev as a form of its verb.
    std::wstring VerbLemma(const std::wstring &word) {
        std::vector<Analysis> analyses = Known(word);
        if (analyses.empty()) {
            // Abbreviations such as "elts" would lose a part that looks like an ending.
            if (word.size() <= 4) {
                return word;
            }
            analyses = Analyze(word, Guess::kYes);
        }
        // kättesaama: the lexicon can have only the noun, kätte_saamine.
        if (word.size() > 4 && EndsWith(word, L"ma") && !CompoundRoot(word.substr(0, word.size() - 2) + L"mine", word).empty()) {
            return word;
        }
        // kohaldatav, sätestatud and tuvastamata are a form of the verb and also an
        // adjective or a noun.
        for (const Analysis &a : analyses) {
            if (IsParticiple(a)) {
                return Without(BaseForm(a, word), L'_');
            }
        }
        // teatama is the base form of "to inform", not a form of teadma, "to know".
        for (const Analysis &a : analyses) {
            if (a.pos == L'V' && a.form == L"ma") {
                return Without(BaseForm(a, word), L'_');
            }
        }
        std::wstring best;
        int best_rank = 0;
        for (const Analysis &a : analyses) {
            // The last part of a compound has the same base form as the word alone.
            const int rank = AgreesWithLastPart(a, word) ? -1 : Rank(a.pos);
            const std::wstring base = BaseForm(a, word);
            if (best.empty() || rank < best_rank || (rank == best_rank && Before(base, best))) {
                best = base;
                best_rank = rank;
            }
        }
        // heitkogus: the lexicon has only the form of heit_kogu, but "kogus" alone is a base form.
        if (best_rank > 0 && EndsInBaseForm(word)) {
            return word;
        }
        // A word that is a base form itself stays.
        if (best_rank >= 0 && Without(best, L'_') != word) {
            for (const Analysis &a : analyses) {
                const std::wstring base = BaseForm(a, word);
                if (IsPreferredBase(base, best)) {
                    best = base;
                    break;
                }
            }
        }
        best = Without(best, L'_');
        return best.empty() ? word : best;
    }

    // The base form of a part that is not the last one. Such a part is more
    // often a noun than a verb form: pea_tükk, tule_kahju.
    std::wstring FirstPartLemma(const std::wstring &part) {
        if (part == L"välis") {
            return L"välis"; // välis_riik
        }
        if (part == L"andme") {
            return L"andmed"; // andme_kogu
        }
        const std::wstring lemma = LemmaOrChoice(part);
        if (!EndsWith(lemma, L"ma") || EndsWith(part, L"mine")) {
            return lemma;
        }
        // Rare nouns: asu_koht, laske_moon and lange_vari have the verb.
        if (part == L"asu" || lemma == L"laskma" || part == L"lange") {
            return lemma;
        }
        std::wstring best;
        for (const Analysis &a : Analyze(part, Guess::kNo)) {
            if (a.pos == L'S' && (a.form == L"sg n" || a.form == L"sg g")) {
                const std::wstring base = Without(BaseForm(a, part), L'_');
                if (best.empty() || Before(base, best)) {
                    best = base;
                }
            }
        }
        return best.empty() ? lemma : best;
    }

    // The base forms of the parts of a compound; empty for other words.
    std::vector<std::wstring> Parts(const std::wstring &lemma) {
        if (EndsWith(lemma, L"olev")) {
            return {}; // käesolev has no relation to käsi
        }
        std::wstring root = CompoundRoot(lemma, lemma);
        if (root.empty() && lemma.size() > 4 && EndsWith(lemma, L"ma")) {
            // Lemma maps a noun such as tagasi_maksmine to a verb that is
            // possibly not a word of the lexicon itself.
            root = CompoundRoot(lemma.substr(0, lemma.size() - 2) + L"mine", lemma);
        }
        // These are single words for a reader; their parts match wrong words.
        for (const wchar_t *word : {L"ette_võt", L"üles_an", L"eda_"}) {
            for (std::size_t at = root.find(word); at != std::wstring::npos; at = root.find(word)) {
                root.erase(root.find(L'_', at), 1);
            }
        }
        if (root.find(L'_') == std::wstring::npos) {
            return {};
        }
        std::vector<std::wstring> parts;
        for (std::size_t start = 0; start < root.size();) {
            const std::size_t end = std::min(root.find(L'_', start), root.size());
            if (end > start) {
                parts.push_back(root.substr(start, end - start));
            }
            start = end + 1;
        }
        // juhtimis_õigus
        for (std::wstring &part : parts) {
            if (part.size() > 4 && EndsWith(part, L"mis")) {
                part.replace(part.size() - 3, 3, L"mine");
            }
        }
        for (std::size_t i = 0; i + 1 < parts.size(); ++i) {
            parts[i] = FirstPartLemma(parts[i]);
        }
        return parts;
    }

private:
    static std::wstring LastPart(const std::wstring &root) {
        const std::size_t boundary = root.rfind(L'_');
        return boundary == std::wstring::npos ? root : root.substr(boundary + 1);
    }

    static bool IsParticiple(const Analysis &a) {
        return a.pos == L'V' && (a.form == L"tud" || a.form == L"nud" || a.form == L"v" || a.form == L"tav" || a.form == L"mata");
    }

    // Compares only the last parts of two compounds that differ only there.
    static bool IsPreferredBase(const std::wstring &base, const std::wstring &rejected) {
        const std::size_t boundary = rejected.rfind(L'_');
        const std::size_t start = boundary != std::wstring::npos && base.compare(0, boundary + 1, rejected, 0, boundary + 1) == 0 ? boundary + 1 : 0;
        return IsPreferred(ToUTF8(base.substr(start)), ToUTF8(rejected.substr(start)));
    }

    // The last part of a compound as it is in the text, or "" if there is none.
    static std::wstring LastPartOfWord(const std::wstring &base, const std::wstring &word) {
        const std::size_t boundary = base.rfind(L'_');
        if (boundary == std::wstring::npos) {
            return L"";
        }
        const std::size_t prefix = Without(base.substr(0, boundary), L'_').size();
        return prefix + 2 < word.size() ? word.substr(prefix) : L"";
    }

    std::wstring LemmaOrChoice(const std::wstring &word) {
        const char *choice = FindChoice(ToUTF8(word));
        return choice != nullptr ? ToWide(choice) : Lemma(word);
    }

    // Reports if the last part of a compound, as a word alone, has the base form
    // of this analysis: tegutsemis_koht, not tegutsemis_koha.
    bool AgreesWithLastPart(const Analysis &analysis, const std::wstring &word) {
        const std::wstring base = BaseForm(analysis, word);
        const std::wstring last = LastPartOfWord(base, word);
        return !last.empty() && LastPart(base) == LemmaOrChoice(last);
    }

    // Compounds whose last part is a base form that the lexicon reads as a form of
    // another word: heitkogus (amount), not a form of kogu (assembly) as in riigikogus.
    static bool EndsInBaseForm(const std::wstring &word) {
        for (const wchar_t *last : {L"makse", L"juhis", L"joonis"}) {
            if (word.size() > std::wcslen(last) && EndsWith(word, last)) {
                return true;
            }
        }
        if (!EndsWith(word, L"kogus")) {
            return false;
        }
        static const std::unordered_set<std::wstring> kAmounts = {L"heit", L"piir", L"müügi", L"energia", L"aasta", L"künnis", L"turba", L"sõnniku",
                                                                  L"väetise", L"miinimum", L"maksimum", L"jäätme", L"alkoholi", L"kütuse", L"kauba", L"toodangu"};
        return kAmounts.count(word.substr(0, word.size() - 5)) > 0;
    }

    // For words that the table of choices does not have.
    static int Rank(wchar_t pos) {
        switch (pos) {
        case L'J':
        case L'K':
        case L'P':
        case L'N':
        case L'O':
            return 0;
        case L'S':
        case L'H':
            return 1;
        case L'A':
        case L'C':
        case L'U':
        case L'G':
            return 2;
        case L'V':
            return 3;
        default:
            return 4;
        }
    }

    static bool Before(const std::wstring &a, const std::wstring &b) { return a.size() != b.size() ? a.size() < b.size() : a < b; }

    // The root with '_' whose base form is the lemma, or "" if word is no compound.
    std::wstring CompoundRoot(const std::wstring &word, const std::wstring &lemma) {
        for (const Analysis &a : Known(word)) {
            if (a.root.find(L'_') == std::wstring::npos) {
                continue;
            }
            const std::wstring base = BaseForm(a, word);
            if (Without(base, L'_') == lemma) {
                return base;
            }
        }
        return L"";
    }

    std::unique_ptr<ETMRFAS> morf_;
};

struct Shared {
    std::mutex analyzer_mutex;
    Analyzer analyzer;
    std::shared_mutex cache_mutex;
    std::unordered_map<std::string, std::string> lemmas;
    std::unordered_map<std::string, std::vector<std::string>> parts;
};

Shared &GetShared() {
    // Never destroyed: pooled analyzers can still run while the process exits.
    static Shared *shared = new Shared();
    return *shared;
}

template <class Map>
bool FindCached(const Map &cache, const std::string &key, typename Map::mapped_type &value) {
    std::shared_lock<std::shared_mutex> lock(GetShared().cache_mutex);
    const auto it = cache.find(key);
    if (it == cache.end()) {
        return false;
    }
    value = it->second;
    return true;
}

template <class Map>
void StoreCached(Map &cache, const std::string &key, const typename Map::mapped_type &value) {
    std::unique_lock<std::shared_mutex> lock(GetShared().cache_mutex);
    if (cache.size() >= kCacheLimit) {
        cache.clear();
    }
    cache.emplace(key, value);
}

} // namespace

std::string Lemma(const std::string &word) {
    const std::wstring wide = ToWide(word);
    if (wide.empty() || !std::all_of(wide.begin(), wide.end(), IsLower)) {
        return word;
    }
    if (const char *choice = FindChoice(word)) {
        return choice;
    }
    Shared &shared = GetShared();
    std::string lemma;
    if (FindCached(shared.lemmas, word, lemma)) {
        return lemma;
    }
    {
        std::lock_guard<std::mutex> lock(shared.analyzer_mutex);
        lemma = ToUTF8(shared.analyzer.Lemma(wide));
    }
    StoreCached(shared.lemmas, word, lemma);
    return lemma;
}

void CompoundParts(const std::string &lemma, std::vector<std::string> &parts) {
    const std::wstring wide = ToWide(lemma);
    if (wide.empty() || !std::all_of(wide.begin(), wide.end(), IsLower)) {
        parts.push_back(lemma);
        return;
    }
    Shared &shared = GetShared();
    std::vector<std::string> found;
    if (!FindCached(shared.parts, lemma, found)) {
        std::vector<std::wstring> roots;
        {
            std::lock_guard<std::mutex> lock(shared.analyzer_mutex);
            roots = shared.analyzer.Parts(wide);
        }
        for (const std::wstring &root : roots) {
            found.push_back(ToUTF8(root));
        }
        if (found.empty()) {
            found.push_back(lemma);
        }
        StoreCached(shared.parts, lemma, found);
    }
    parts.insert(parts.end(), found.begin(), found.end());
}

std::string NormalizeText(const std::string &text) {
    static const std::unordered_set<std::wstring> kEndings = {
        L"i", L"d", L"s", L"t", L"l", L"le", L"lt", L"st", L"sse", L"ks", L"ni", L"na", L"ta", L"ga", L"te", L"tes", L"test",
        L"tele", L"tel", L"telt", L"tega", L"teks", L"de", L"des", L"dest", L"dele", L"del", L"delt", L"dega", L"deks", L"id",
        L"is", L"it", L"ist", L"il", L"ile", L"ilt", L"iks", L"iga", L"ina", L"ita", L"ini", L"isse", L"ide", L"ides", L"idest",
        L"idele", L"idel", L"idelt", L"idega", L"ideks", L"nda", L"ndat", L"ndas", L"ndast", L"ndal", L"ndale", L"ndaks", L"ndaga"};
    const auto is_letter = [](wchar_t c) { return IsLower(c) || IsLower(Lower(c)); };
    const auto is_hyphen = [](wchar_t c) { return c == L'-' || c == 0x2010 || c == 0x2011; };

    std::wstring wide;
    for (const wchar_t c : ToWide(text)) {
        wchar_t composed = 0;
        if (!wide.empty()) {
            const wchar_t base = wide.back();
            if (c == 0x303 && (base == L'o' || base == L'O')) {
                composed = base == L'o' ? 0xF5 : 0xD5;
            } else if (c == 0x308) {
                switch (base) {
                case L'a': composed = 0xE4; break;
                case L'A': composed = 0xC4; break;
                case L'o': composed = 0xF6; break;
                case L'O': composed = 0xD6; break;
                case L'u': composed = 0xFC; break;
                case L'U': composed = 0xDC; break;
                default: break;
                }
            } else if (c == 0x30C) {
                switch (base) {
                case L's': composed = 0x161; break;
                case L'S': composed = 0x160; break;
                case L'z': composed = 0x17E; break;
                case L'Z': composed = 0x17D; break;
                default: break;
                }
            }
        }
        if (composed != 0) {
            wide.back() = composed;
        } else if (c != 0xAD) {
            wide.push_back(c);
        }
    }

    std::wstring result;
    result.reserve(wide.size());
    for (std::size_t i = 0; i < wide.size();) {
        if (is_hyphen(wide[i]) && !result.empty()) {
            const wchar_t before = result.back();
            std::size_t start = result.size();
            while (start > 0 && is_letter(result[start - 1])) {
                --start;
            }
            // An abbreviation has a capital at the end (KindlTS) or is short (lg, p).
            const std::size_t letters = result.size() - start;
            const bool number = (before >= L'0' && before <= L'9') || before == 0xA7 || before == L'%' || before == 0xB9 || before == 0xB2 ||
                                before == 0xB3 || (before >= 0x2070 && before <= 0x2079);
            if (number || (letters > 0 && (Lower(before) != before || letters <= 2))) {
                std::size_t end = i + 1;
                while (end < wide.size() && is_letter(wide[end])) {
                    ++end;
                }
                const bool whole_word = end == wide.size() || !(is_hyphen(wide[end]) || (wide[end] >= L'0' && wide[end] <= L'9'));
                if (whole_word && kEndings.count(wide.substr(i + 1, end - i - 1)) > 0) {
                    i = end;
                    continue;
                }
            }
        }
        result.push_back(wide[i++]);
    }
    return ToUTF8(result);
}

void AttachSuperscripts(std::vector<std::string> &tokens, std::vector<std::pair<unsigned, unsigned>> *positions) {
    std::size_t kept = 0;
    for (std::size_t i = 0; i < tokens.size(); ++i) {
        const std::wstring wide = ToWide(tokens[i]);
        const bool superscript = !wide.empty() && std::all_of(wide.begin(), wide.end(), [](wchar_t c) {
            return c == 0xB9 || c == 0xB2 || c == 0xB3 || c == 0x2070 || (c >= 0x2074 && c <= 0x2079);
        });
        const bool adjacent = positions == nullptr || (kept > 0 && (*positions)[kept - 1].second == (*positions)[i].first);
        if (superscript && adjacent && kept > 0 && std::isdigit(static_cast<unsigned char>(tokens[kept - 1].front()))) {
            tokens[kept - 1] += tokens[i];
            if (positions != nullptr) {
                (*positions)[kept - 1].second = (*positions)[i].second;
            }
            continue;
        }
        if (kept != i) {
            tokens[kept] = std::move(tokens[i]);
            if (positions != nullptr) {
                (*positions)[kept] = (*positions)[i];
            }
        }
        ++kept;
    }
    tokens.resize(kept);
    if (positions != nullptr) {
        positions->resize(kept);
    }
}

} // namespace estonian
