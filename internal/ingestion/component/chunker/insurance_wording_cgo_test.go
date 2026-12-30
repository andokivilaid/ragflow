//go:build cgo

package chunker

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"ragflow/internal/agent/runtime"
	"ragflow/internal/ingestion/component"
	"ragflow/internal/storage"
)

// invokeWordingChunker runs the registered component on one stored file.
func invokeWordingChunker(t *testing.T, ctx context.Context, file []byte) ([]map[string]any, error) {
	t.Helper()
	store := storage.NewMemoryStorage()
	previous := component.SetStorageFactoryOverride
	component.SetStorageFactoryOverride = func() storage.Storage { return store }
	t.Cleanup(func() { component.SetStorageFactoryOverride = previous })
	if err := store.Put(ctx, "kb", "boat.pdf", file); err != nil {
		t.Fatal(err)
	}
	factory, _, _, ok := runtime.DefaultRegistry.Lookup(ComponentNameInsuranceWordingChunker)
	if !ok {
		t.Fatal("the chunker is not registered")
	}
	chunker, err := factory(ComponentNameInsuranceWordingChunker, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := chunker.Invoke(ctx, nil, map[string]any{"name": "boat.pdf", "file_type": "pdf", "bucket": "kb", "path": "boat.pdf"})
	if err != nil {
		return nil, err
	}
	return outputChunks(t, out), nil
}

func wordingFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/wording/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestInsuranceWordingChunkerReadsPDF(t *testing.T) {
	ctx := component.WithDocumentMetadata(withIngestionGlobals(t, "kb", "doc-1"),
		func(_ context.Context, docID string) (map[string]any, error) {
			if docID != "doc-1" {
				t.Errorf("metadata of %q", docID)
			}
			return map[string]any{"insurer": "Example", "title": "Boat conditions", "valid_from": "2025-01-16", "language": "en"}, nil
		})
	chunks, err := invokeWordingChunker(t, ctx, wordingFile(t, "wording.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 4 {
		t.Fatalf("%d chunks, want 4: %v", len(chunks), chunks)
	}
	last := chunks[3]
	want := "Example: Boat conditions, from 2025-01-16 > 2 Exclusions\n\n" +
		"2.1 The insurer does not pay for damage that was caused by:\n\n2.1.2 a race or the training for a race."
	if last["text"] != want {
		t.Errorf("text:\n%v\nwant:\n%s", last["text"], want)
	}
	if mom, _ := last["mom"].(string); !strings.Contains(mom, "2.1.1 ice in the harbour;") {
		t.Errorf("the parent has no other clause: %q", mom)
	}
	if last["positions"] == nil {
		t.Error("the chunk has no position on the page")
	}
	ids := map[any]bool{}
	for _, chunk := range chunks {
		ids[chunk["id"]] = true
	}
	if len(ids) != 4 {
		t.Errorf("%d different IDs, want 4", len(ids))
	}
}

func TestInsuranceWordingChunkerErrors(t *testing.T) {
	ctx := withIngestionGlobals(t, "kb", "doc-1")
	for name, test := range map[string]struct {
		ctx  context.Context
		file []byte
		want string
	}{
		"copy not permitted": {ctx, wordingFile(t, "nocopy.pdf"), "does not permit the extraction"},
		"not a PDF":          {ctx, []byte("PK\x03\x04"), "reads only PDF files"},
		"no text":            {ctx, newMultiPagePDFFixture(t, 1), "needs OCR"},
		"no metadata access": {
			component.WithDocumentMetadata(ctx, func(context.Context, string) (map[string]any, error) {
				return nil, errors.New("engine is down")
			}),
			wordingFile(t, "wording.pdf"), "engine is down",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := invokeWordingChunker(t, test.ctx, test.file); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("error %v, want %q", err, test.want)
			}
		})
	}
}
