# Chunks for insurance conditions

The chunk method **Insurance conditions** (`insurance_wording`) is for policy wordings in PDF files. It is our own
addition to RAGFlow. `../custom.go` tells how to add another one.

## What one chunk is

One search chunk is one **clause**: the smallest text with its own printed number, for example 6.3 or 6.3.1. List items
without a number stay in their clause. A text without numbers gives one chunk for each paragraph.

```text
LHV: Kaskokindlustuse tingimused, alates 2025-01-16 > 6 Välistused

LHV ei hüvita kahjunõudeid, mis on tingitud järgmistest sündmustest:

6.3 kahju, mis on tekkinud ...
```

1. The insurer, the title and the start date, then the headings above the clause.
2. The sentences above that introduce the clause. Without them, an exclusion can look like something that is insured.
3. The clause with its number, exactly as printed.

**To change this text, change only the function `ChunkText` in `chunks.go`**, then parse the documents again.

The language model gets the section around the clause (`SectionText`), as the parent of the chunk.

## Settings

| Parameter | Default | Meaning |
| --- | --- | --- |
| `max_clause_chars` | 1500 | A longer clause is divided. Each part repeats the introduction of its list, or the first table row. |
| `part_chars` | 900 | The size of these parts. |
| `max_section_chars` | 8000 | The longest section for the language model. |

They are in the template `ingestion_pipeline_insurance_wording.json` and in the `parser_config` of a dataset.

## Metadata

Set these metadata fields **before** you parse the document. After a change, parse it again.

| Field | Example |
| --- | --- |
| `insurer` | `LHV` |
| `title` | `Kaskokindlustuse tingimused`. Without it, the file name is the title. |
| `valid_from` | `2025-01-16` |
| `valid_from_source` | `document`, `file_name` or `ekml`. With `ekml`, the chunk shows "(EKML)" after the date, because the insurer can have an earlier start date. |
| `language` | `et`, `en` or `ru` (for the word before the date) |
| `parts` | For a file with more than one set of conditions: `[{"title": "Kodu", "first_page": 1}, {"title": "Reis", "first_page": 9}]` |

A field that is not there is left out. The program does not guess it.

## Files

- `../insurance_wording.go`: the component. It reads the PDF from the storage itself, because the positions and the fonts
  of the letters are necessary. The method of the PDF parser in the dataset settings has no effect on the chunks.
- `layout.go`: lines in reading order, columns, tables, page headers, table of contents.
- `clauses.go`: the tree of headings and clauses.
- `chunks.go`: the chunks and their text.

## Limits

- Only PDF files with text. A scanned file gives an error that it needs OCR.
- A PDF whose author does not permit the extraction of text gives an error.
- Some insurers leave out numbers or print the same number two times. The number stays as printed.
