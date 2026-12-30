// This file is not part of upstream RAGFlow. It is the one place where our own
// chunkers join the built-in ones. A custom chunker:
//
//  1. lives in its own file in this package (large logic goes in a subpackage
//     without cgo, so that it can be tested alone);
//  2. calls registerCustomChunker from its init;
//  3. has a template internal/ingestion/pipeline/template/ingestion_pipeline_<id>.json,
//     which makes it a built-in choice of a dataset.
//
// To give the search piece and its parent different texts, set ChunkDoc.Text
// (the piece) and ChunkDoc.Mom (the parent) directly. The indexing step makes
// one parent row for each different Mom text.
package chunker

import (
	"ragflow/internal/agent/runtime"
	"ragflow/internal/common"
)

// customChunkers holds the constructors by component name. It is written only
// by package init functions and is read-only after that.
var customChunkers = map[string]func(params map[string]any) (runtime.Component, error){}

// registerCustomChunker adds a chunker of our own under a component name.
func registerCustomChunker(name string, build func(params map[string]any) (runtime.Component, error)) {
	if _, exists := customChunkers[name]; exists {
		panic("chunker: custom component registered twice: " + name)
	}
	customChunkers[name] = build
	common.RegisterComponentName(name)
	MustRegisterChunker(name)
}
