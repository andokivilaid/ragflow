//go:build integration

package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	componentpkg "ragflow/internal/ingestion/component"
	"ragflow/internal/ingestion/component/schema"
)

// TestPipelineRun_TemplateInsuranceWording runs the built-in template on a small
// PDF: file, parser and clause chunker. It stops before the indexer, which needs
// the dictionaries of the tokenizer.
func TestPipelineRun_TemplateInsuranceWording(t *testing.T) {
	ingestion := filepath.Join(repoRootFromPipelineTest(t), "internal", "ingestion")
	template, err := os.ReadFile(filepath.Join(ingestion, "pipeline", "template", "ingestion_pipeline_insurance_wording.json"))
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(filepath.Join(ingestion, "component", "chunker", "testdata", "wording", "wording.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	docID := seedTemplateDocumentBytes(t, withRealTemplateDeps(t), "wording.pdf", "test-bucket", "fixtures/wording.pdf", file)
	pipe, err := NewPipelineFromDSL(withoutIndexer(t, template), "template-insurance-wording")
	if err != nil {
		t.Fatal(err)
	}
	ctx := componentpkg.WithDocumentMetadata(t.Context(), func(context.Context, string) (map[string]any, error) {
		return map[string]any{"insurer": "Example", "title": "Boat conditions"}, nil
	})
	out, err := pipe.Run(ctx, map[string]any{"doc_id": docID, "kb_id": "test-kb"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload := terminalPayloadFromRunOutput(t, out, "InsuranceWordingChunker:ClearClausesStand")
	chunks, ok := schema.ChunkCarrierToMaps(payload["chunks"])
	if !ok || len(chunks) != 4 {
		t.Fatalf("chunks = %T/%v, want 4", payload["chunks"], payload["chunks"])
	}
	for _, chunk := range chunks {
		text, _ := chunk["text"].(string)
		mom, _ := chunk["mom"].(string)
		if !strings.HasPrefix(text, "Example: Boat conditions > ") || !strings.HasPrefix(mom, "Example: Boat conditions") {
			t.Errorf("text %q, parent %q", text, mom)
		}
	}
}

func withoutIndexer(t *testing.T, template []byte) []byte {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(template, &root); err != nil {
		t.Fatal(err)
	}
	components := root["dsl"].(map[string]any)["components"].(map[string]any)
	delete(components, "Extractor:AutoExtractDefault")
	delete(components, "Tokenizer:FrankWeeksListen")
	components["InsuranceWordingChunker:ClearClausesStand"].(map[string]any)["downstream"] = []any{}
	out, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
