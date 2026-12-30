package component

import "context"

// LoadDocumentMetadata returns the metadata of a document, as the user or its
// source set it.
type LoadDocumentMetadata func(ctx context.Context, docID string) (map[string]any, error)

type documentMetadataContextKey struct{}

// WithDocumentMetadata gives the components of one ingestion run access to the
// metadata of documents. The metadata is in the document engine, which only the
// service layer can read.
func WithDocumentMetadata(ctx context.Context, load LoadDocumentMetadata) context.Context {
	return context.WithValue(ctx, documentMetadataContextKey{}, load)
}

// DocumentMetadata returns the metadata of a document. It is empty when the run
// has no access to it, for example in a preview.
func DocumentMetadata(ctx context.Context, docID string) (map[string]any, error) {
	load, _ := ctx.Value(documentMetadataContextKey{}).(LoadDocumentMetadata)
	if load == nil || docID == "" {
		return nil, nil
	}
	return load(ctx, docID)
}
