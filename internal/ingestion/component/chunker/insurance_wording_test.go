package chunker

import (
	"reflect"
	"strings"
	"testing"

	"ragflow/internal/ingestion/component/chunker/wording"
)

func TestInsuranceWordingRecord(t *testing.T) {
	parts := []wording.Part{{Title: "Kodu", FirstPage: 1}, {Title: "Reis", FirstPage: 5}}
	for name, test := range map[string]struct {
		metadata map[string]any
		want     wording.Record
	}{
		"no metadata": {nil, wording.Record{Title: "Paat 2025"}},
		"all fields": {
			map[string]any{
				"title": " Paadikindlustus ", "insurer": "Näidis", "valid_from": "2025-01-16", "language": []any{"en", "et"},
				"parts": []any{
					map[string]any{"title": "Reis", "first_page": 5, "code": "R"},
					map[string]any{"title": "Kodu", "first_page": 1},
				},
			},
			wording.Record{Title: "Paadikindlustus", Insurer: "Näidis", ValidFrom: "2025-01-16", Language: "en", Parts: parts},
		},
		"date from EKML": {
			map[string]any{"valid_from": "2025-01-16", "valid_from_source": "ekml"},
			wording.Record{Title: "Paat 2025", ValidFrom: "2025-01-16", FromEKML: true},
		},
		"parts as text": {
			map[string]any{"parts": `[{"title":"Kodu","first_page":1},{"title":"Reis","first_page":5}]`},
			wording.Record{Title: "Paat 2025", Parts: parts},
		},
		"parts as a list of texts": {
			map[string]any{"parts": []any{`{"title":"Kodu","first_page":1}`, `{"title":"Reis","first_page":5}`, "x"}},
			wording.Record{Title: "Paat 2025", Parts: parts},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := wordingRecord(test.metadata, "Paat 2025.pdf"); !reflect.DeepEqual(got, test.want) {
				t.Errorf("got %+v, want %+v", got, test.want)
			}
		})
	}
}

func TestInsuranceWordingChunkerParams(t *testing.T) {
	component, err := newInsuranceWordingChunker(map[string]any{"max_clause_chars": float64(1000), "part_chars": 500})
	if err != nil {
		t.Fatal(err)
	}
	want := wording.DefaultOptions()
	want.MaxClause, want.Part = 1000, 500
	if got := component.(*insuranceWordingChunker).options; got != want {
		t.Errorf("options %+v, want %+v", got, want)
	}
	for _, params := range []map[string]any{
		{"max_clause_chars": 10}, {"part_chars": "many"}, {"part_chars": 2000}, {"max_section_chars": 1000},
	} {
		if _, err := newInsuranceWordingChunker(params); err == nil || !strings.Contains(err.Error(), "InsuranceWordingChunker") {
			t.Errorf("params %v: error %v", params, err)
		}
	}
}
