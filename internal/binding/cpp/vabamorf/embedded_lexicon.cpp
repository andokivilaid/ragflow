// RAGFlow addition, not part of upstream Vabamorf. See embedded_lexicon.h.
#include "embedded_lexicon.h"

#include <cstring>

#ifndef VABAMORF_LEXICON_PATH
#error "VABAMORF_LEXICON_PATH must name et.dct (set in CMakeLists.txt)"
#endif

#if defined(__APPLE__)
#define LEXICON_SECTION ".const_data\n"
#define LEXICON_PREFIX "_"
#define LEXICON_RESTORE ".text\n"
#elif defined(_WIN32)
#define LEXICON_SECTION ".section .rdata,\"dr\"\n"
#define LEXICON_PREFIX ""
#define LEXICON_RESTORE ".text\n"
#else
#define LEXICON_SECTION ".pushsection .rodata\n"
#define LEXICON_PREFIX ""
#define LEXICON_RESTORE ".popsection\n"
#endif

__asm__(LEXICON_SECTION
        ".globl " LEXICON_PREFIX "ragflow_vabamorf_lexicon_begin\n"
        ".globl " LEXICON_PREFIX "ragflow_vabamorf_lexicon_end\n"
        ".balign 16\n"
        LEXICON_PREFIX "ragflow_vabamorf_lexicon_begin:\n"
        ".incbin \"" VABAMORF_LEXICON_PATH "\"\n"
        LEXICON_PREFIX "ragflow_vabamorf_lexicon_end:\n"
        ".byte 0\n"
        LEXICON_RESTORE);

extern "C" const char ragflow_vabamorf_lexicon_begin[];
extern "C" const char ragflow_vabamorf_lexicon_end[];

namespace ragflow {
namespace vabamorf {

std::FILE *OpenEmbeddedLexicon(const char *name) {
    if (name == nullptr || std::strcmp(name, kEmbeddedLexiconName) != 0) {
        return nullptr;
    }
    const std::size_t size = static_cast<std::size_t>(ragflow_vabamorf_lexicon_end - ragflow_vabamorf_lexicon_begin);
#if defined(_WIN32)
    // MinGW has no fmemopen, so the bytes go through an anonymous temporary file.
    std::FILE *file = std::tmpfile();
    if (file != nullptr && std::fwrite(ragflow_vabamorf_lexicon_begin, 1, size, file) != size) {
        std::fclose(file);
        return nullptr;
    }
    if (file != nullptr) {
        std::rewind(file);
    }
    return file;
#else
    // Opened read-only, so the const_cast never leads to a write.
    return fmemopen(const_cast<char *>(ragflow_vabamorf_lexicon_begin), size, "rb");
#endif
}

} // namespace vabamorf
} // namespace ragflow
