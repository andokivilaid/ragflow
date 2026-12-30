# Vabamorf

The morphological analyzer of Estonian that RAGFlow uses for datasets in the
language "Estonian". `../estonian_morphology.cpp` is the only user.

- Source: https://github.com/Filosoft/vabamorf, commit
  `2d17173effa3ee6f26a8059e34ce692f47a853d4`, directories `lib/etana` and
  `lib/fsc` (without `fsjni`), and `dct/binary/et.dct`.
- Copyright Filosoft. License: LGPL, see `LICENSE`. This applies to the files in
  `lib/` and to `et.dct`. RAGFlow links the library statically, so a person who
  distributes a binary must obey the LGPL conditions for static linking. The
  full source and the build files in this repository make a relink possible.

## Changes to the upstream files

- `lib/etana/post-fsc.h`: `CPFSFile::Open` first looks for a lexicon that is
  embedded in the program (`embedded_lexicon.cpp`). Thus the program needs no
  additional resource file.

White space at line ends and at file ends was also corrected.

The build sets `FSNONEW`. Without it, `fsmemory.cpp` replaces the global
`operator new` and `operator delete` of the full program.

## Tables for ambiguous word forms

Many word forms have more than one base form: "kahju" is a form of "kahju"
(damage) and of "kahi". RAGFlow analyzes a word without its context, because the
same word must give the same token in a document and in a query. Two generated
tables select the base form:

- `../estonian_lemma_choices.inc`: word form, base form.
- `../estonian_lemma_preferences.inc`: rejected base form, preferred base form,
  for word forms that are not in the first table.

They come from the text of the 1,003 Estonian laws that were in force on 30
December 2026 (3.6 million words, Riigi Teataja). EstNLTK 1.7.5, which includes
the statistical disambiguator of Vabamorf, analyzed each sentence. The tables
hold the most frequent result where the rules in `estonian_morphology.cpp` alone
give a different one. Both tables are sorted by the UTF-8 bytes of the key.
