package chunker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"gorm.io/gorm"

	"ragflow/internal/agent/runtime"
	"ragflow/internal/common"
	"ragflow/internal/ingestion/component"
	"ragflow/internal/ingestion/component/chunker/wording"
	"ragflow/internal/ingestion/component/globals"
	"ragflow/internal/ingestion/component/schema"
)

// ComponentNameInsuranceWordingChunker is the chunker for insurance conditions
// ("wordings"). One search chunk is one clause. The language model gets the
// section around it.
const ComponentNameInsuranceWordingChunker = "InsuranceWordingChunker"

// minWordingText is the shortest text that a readable PDF has. A shorter text
// means that the pages are pictures.
const minWordingText = 200

func init() {
	registerCustomChunker(ComponentNameInsuranceWordingChunker, newInsuranceWordingChunker)
}

type insuranceWordingChunker struct {
	options wording.Options
}

func newInsuranceWordingChunker(params map[string]any) (runtime.Component, error) {
	options := wording.DefaultOptions()
	for name, value := range map[string]*int{
		"max_clause_chars":  &options.MaxClause,
		"part_chars":        &options.Part,
		"max_section_chars": &options.MaxSection,
	} {
		given, exists := params[name]
		if !exists || given == nil {
			continue
		}
		number, ok := schema.NumericFromAny(given)
		if !ok || number < 200 || number != math.Trunc(number) {
			return nil, fmt.Errorf("InsuranceWordingChunker: %s must be a whole number of 200 or more, not %v", name, given)
		}
		*value = int(number)
	}
	if options.Part > options.MaxClause || options.MaxClause > options.MaxSection {
		return nil, errors.New("InsuranceWordingChunker: part_chars must not be more than max_clause_chars, and max_clause_chars not more than max_section_chars")
	}
	return &insuranceWordingChunker{options: options}, nil
}

func (c *insuranceWordingChunker) Inputs() map[string]string  { return ChunkerInputs }
func (c *insuranceWordingChunker) Outputs() map[string]string { return ChunkerOutputs }

// Invoke reads the PDF itself: the clause numbers, columns and bold headings
// must not go through the text of a layout model.
func (c *insuranceWordingChunker) Invoke(ctx context.Context, db *gorm.DB, inputs map[string]any) (map[string]any, error) {
	if inputs == nil {
		return emptyOutputs(), nil
	}
	upstream, err := decodeChunkerFromUpstream(inputs)
	if err != nil {
		return inputErrorOutput(err), nil
	}
	name := globals.GlobalOrInput(ctx, inputs, "name", upstream.Name)
	docID := globals.GlobalOrInput(ctx, inputs, "doc_id", upstream.DocID)
	upstream.DocID = docID
	data, err := sourceFile(ctx, db, upstream)
	if err != nil {
		return nil, fmt.Errorf("insurance conditions %q: %w", name, err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return nil, fmt.Errorf("insurance conditions %q: this chunk method reads only PDF files", name)
	}
	pages, err := readWordingPages(data)
	if err != nil {
		return nil, fmt.Errorf("insurance conditions %q: %w", name, err)
	}
	metadata, err := component.DocumentMetadata(ctx, docID)
	if err != nil {
		return nil, fmt.Errorf("insurance conditions %q: cannot read the metadata: %w", name, err)
	}
	chunks := wording.Chunks(wording.Parse(wording.ReadPages(pages)), docID, c.options)
	total := 0
	for _, chunk := range chunks {
		total += len(chunk.Body)
	}
	if total < minWordingText {
		return nil, fmt.Errorf("insurance conditions %q: the PDF has no text that a program can read, so it needs OCR first", name)
	}
	record := wordingRecord(metadata, name)
	record.ID = docID
	return chunkOutputs(wordingChunkDocs(chunks, record)), nil
}

func sourceFile(ctx context.Context, db *gorm.DB, upstream schema.ChunkerFromUpstream) ([]byte, error) {
	if upstream.Bucket != "" && upstream.Path != "" {
		return component.FetchBinary(ctx, upstream.Bucket, upstream.Path)
	}
	if upstream.DocID == "" {
		return nil, errors.New("the source file is not known")
	}
	ref, err := component.ResolveDocumentStorage(ctx, db, upstream.DocID)
	if err != nil {
		return nil, err
	}
	return component.FetchBinary(ctx, ref.Bucket, ref.Path)
}

func wordingChunkDocs(chunks []wording.Chunk, record wording.Record) []schema.ChunkDoc {
	docs := make([]schema.ChunkDoc, len(chunks))
	for i, chunk := range chunks {
		docs[i] = schema.ChunkDoc{
			Text:      wording.ChunkText(chunk, record),
			Mom:       wording.SectionText(*chunk.Section, record),
			DocType:   "text",
			Positions: wordingPositions(chunk),
		}
		// The ID of a chunk is made from its text. A text that is in the file two
		// times must stay two chunks.
		docs[i].ID = common.ChunkID(record.ID, chunk.ID+"\n"+docs[i].Text)
	}
	return docs
}

// wordingPositions returns the rows page, left, right, top, bottom, in points,
// so that the preview shows the clause in the PDF.
func wordingPositions(chunk wording.Chunk) json.RawMessage {
	rows := [][5]float64{}
	for _, area := range chunk.Areas {
		const unit = wording.UnitsPerPoint
		rows = append(rows, [5]float64{
			float64(area.Page), area.X0 / unit, area.X1 / unit, area.Top / unit, area.Bottom / unit,
		})
	}
	if len(rows) == 0 {
		rows = append(rows, [5]float64{float64(chunk.Page)})
	}
	encoded, _ := json.Marshal(rows) // numbers only
	return encoded
}

// wordingRecord reads the metadata fields of a document. A field that is not
// there stays empty, and the file name is then the title.
func wordingRecord(metadata map[string]any, name string) wording.Record {
	record := wording.Record{
		Title:     metadataText(metadata["title"]),
		Insurer:   metadataText(metadata["insurer"]),
		ValidFrom: metadataText(metadata["valid_from"]),
		FromEKML:  metadataText(metadata["valid_from_source"]) == "ekml",
		Language:  metadataText(metadata["language"]),
		Parts:     wordingParts(metadata["parts"]),
	}
	if record.Title == "" {
		record.Title = strings.TrimSuffix(name, filepath.Ext(name))
	}
	return record
}

// metadataText returns the value, or the first value of a list.
func metadataText(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case []string:
		if len(v) > 0 {
			return strings.TrimSpace(v[0])
		}
	case []any:
		if len(v) > 0 {
			return metadataText(v[0])
		}
	}
	return ""
}

// wordingParts reads the sets of conditions in one file: objects with title and
// first_page, or the same as JSON text.
func wordingParts(value any) []wording.Part {
	var encoded []byte
	if text, ok := value.(string); ok {
		encoded = []byte(text)
	} else {
		encoded, _ = json.Marshal(value)
	}
	var raw []json.RawMessage
	if json.Unmarshal(encoded, &raw) != nil {
		return nil
	}
	var parts []wording.Part
	for _, item := range raw {
		// A list of JSON texts is how the metadata editor saves a list.
		var text string
		if json.Unmarshal(item, &text) == nil {
			item = json.RawMessage(text)
		}
		var part struct {
			Title     string `json:"title"`
			FirstPage int    `json:"first_page"`
		}
		if json.Unmarshal(item, &part) == nil && part.Title != "" && part.FirstPage > 0 {
			parts = append(parts, wording.Part{Title: part.Title, FirstPage: part.FirstPage})
		}
	}
	slices.SortStableFunc(parts, func(a, b wording.Part) int { return a.FirstPage - b.FirstPage })
	return parts
}
