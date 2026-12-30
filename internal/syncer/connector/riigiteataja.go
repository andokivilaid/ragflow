// Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package connector

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"ragflow/internal/common"
	"ragflow/internal/syncer/connector/riigiteataja"
	"ragflow/internal/utility"
)

const (
	riigiTeatajaBatchSize    = 8
	riigiTeatajaWorkers      = 4 // keep the load on the public service low
	riigiTeatajaMaxFileSize  = 128 * 1024 * 1024
	riigiTeatajaFetchTimeout = 90 * time.Second
	riigiTeatajaUserAgent    = "RAGFlow-RiigiTeatajaConnector/1.0"
	// riigiTeatajaOverlap reads the changes of the last days again. Thus a document that
	// the service could not give is tried again, and no change at a window limit is lost.
	riigiTeatajaOverlap = 7 * 24 * time.Hour
	// riigiTeatajaMaxFailures in a row stop the sync: the service does not work.
	riigiTeatajaMaxFailures = 10
)

// RiigiTeatajaConnector reads Estonian legislation from Riigi Teataja
// (https://www.riigiteataja.ee). It uses only the public API, for the first load
// and for the updates.
//
// The documents have no fingerprint on purpose. The document store then compares
// the text: a change of only the metadata updates the metadata and makes no new
// chunks or embeddings.
type RiigiTeatajaConnector struct {
	types   []string
	options riigiteataja.ListOptions
	readers []riigiteataja.Reader
	now     func() time.Time
}

// NewRiigiTeatajaConnector creates a Riigi Teataja connector.
func NewRiigiTeatajaConnector(config map[string]any) (*RiigiTeatajaConnector, error) {
	return newRiigiTeatajaConnector(config, riigiTeatajaFetch)
}

func newRiigiTeatajaConnector(config map[string]any, fetch riigiteataja.Fetch) (*RiigiTeatajaConnector, error) {
	types := coerceDiscordStringList(config["document_types"])
	if len(types) == 0 {
		types = []string{riigiteataja.TypeLaw}
	}
	slices.Sort(types)
	connector := &RiigiTeatajaConnector{
		types: slices.Compact(types),
		options: riigiteataja.ListOptions{
			Only:     coerceDiscordStringList(config["acts"]),
			Upcoming: cmp.Or(stringConfig(config["upcoming"]), riigiteataja.UpcomingChanges),

			LawsWithAbbreviation: utility.ConfigBool(config, "laws_with_abbreviation"),
		},
		now: time.Now,
	}
	switch connector.options.Upcoming {
	case riigiteataja.UpcomingNone, riigiteataja.UpcomingChanges, riigiteataja.UpcomingFull:
	default:
		return nil, &ConnectorValidationError{Message: fmt.Sprintf("unknown value %q for the upcoming versions", connector.options.Upcoming)}
	}
	client := riigiteataja.NewClient(fetch)
	for _, name := range connector.types {
		reader, err := riigiteataja.NewReader(name, client)
		if err != nil {
			return nil, &ConnectorValidationError{Message: err.Error()}
		}
		connector.readers = append(connector.readers, reader)
	}
	return connector, nil
}

func riigiTeatajaFetch(ctx context.Context, rawURL string) ([]byte, error) {
	response, err := connectorRequest(ctx, connectorRequestOptions{
		Method:  http.MethodGet,
		RawURL:  rawURL,
		Headers: map[string]string{"User-Agent": riigiTeatajaUserAgent},
		Timeout: riigiTeatajaFetchTimeout,
	})
	if err != nil {
		return nil, connectorUnsafeErr(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, &riigiteataja.StatusError{Code: response.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, riigiTeatajaMaxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(body) > riigiTeatajaMaxFileSize {
		return nil, fmt.Errorf("the file is larger than %d bytes", riigiTeatajaMaxFileSize)
	}
	return body, nil
}

// Validate checks the settings. The constructor did that, so there is no request.
func (c *RiigiTeatajaConnector) Validate(context.Context) error {
	if c == nil || len(c.readers) == 0 {
		return &ConnectorValidationError{Message: "Riigi Teataja connector has no document type"}
	}
	return nil
}

// ValidateConnectorSetting checks that the service answers for each document type.
func (c *RiigiTeatajaConnector) ValidateConnectorSetting(ctx context.Context, _ map[string]any) error {
	if err := c.Validate(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, connectorSettingValidationTimeout)
	defer cancel()
	for _, reader := range c.readers {
		if err := reader.Check(ctx); err != nil {
			return err
		}
	}
	return nil
}

// riigiTeatajaItem is one listed document with the reader that can read it.
type riigiTeatajaItem struct {
	riigiteataja.Item
	reader riigiteataja.Reader
}

// list returns the complete list for a date, in a stable order.
func (c *RiigiTeatajaConnector) list(ctx context.Context, date string) ([]riigiTeatajaItem, error) {
	var items []riigiTeatajaItem
	for _, reader := range c.readers {
		listed, err := reader.List(ctx, date, c.options)
		if err != nil {
			return nil, err
		}
		for _, item := range listed {
			items = append(items, riigiTeatajaItem{Item: item, reader: reader})
		}
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("riigi teataja: no document agrees with the settings (abbreviations or group IDs: %q)", c.options.Only)
	}
	slices.SortFunc(items, func(a, b riigiTeatajaItem) int { return strings.Compare(a.SourceID, b.SourceID) })
	return items, nil
}

// OpenSync opens one sync session.
//
// An incremental sync reads the documents that changed, that started, or that the
// dataset does not have. The first sync of each month reads all documents again,
// because a single provision can start or end inside an edition and the act list
// does not show that. Documents with the same text get no new chunks.
func (c *RiigiTeatajaConnector) OpenSync(ctx context.Context, request SyncRequest) (SyncSession, error) {
	date := request.WindowEnd.In(riigiteataja.Location)
	items, err := c.list(ctx, date.Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	if start := request.WindowStart; !request.FromBeginning && start != nil {
		sameMonth := start.In(riigiteataja.Location).Format("2006-01") == date.Format("2006-01")
		if sameMonth {
			from := start.Add(-riigiTeatajaOverlap)
			items = slices.DeleteFunc(items, func(item riigiTeatajaItem) bool {
				return !item.ChangedAt.After(from) && isStoredDocument(request, item.SourceID)
			})
		}
	}
	if resume := request.Resume; resume != nil {
		// The items are in the order of the source ID, so the anchor itself is not necessary.
		items = slices.DeleteFunc(items, func(item riigiTeatajaItem) bool { return item.SourceID <= resume.SourceID })
	}
	return &riigiTeatajaSyncSession{items: items, date: date.Format(time.DateOnly)}, nil
}

// isStoredDocument tells if the dataset has a complete copy of the document. The
// IDs are the same as in service.DocumentIDResolver.
func isStoredDocument(request SyncRequest, sourceID string) bool {
	key := request.ConnectorID + ":" + sourceID
	return request.Fingerprints[contentFingerprint([]byte(request.KBID+":"+key))] != "" ||
		request.Fingerprints[contentFingerprint([]byte(key))] != ""
}

// OpenPrune opens a complete snapshot. The prune step then deletes the acts that
// are not in force any more. An incomplete list is an error and deletes nothing.
func (c *RiigiTeatajaConnector) OpenPrune(ctx context.Context, _ PruneRequest) (PruneSession, error) {
	items, err := c.list(ctx, c.now().In(riigiteataja.Location).Format(time.DateOnly))
	if err != nil {
		return nil, err
	}
	documents := make([]SlimDocument, 0, len(items))
	for _, item := range items {
		documents = append(documents, SlimDocument{SourceID: item.SourceID})
	}
	return &riigiTeatajaPruneSession{documents: documents}, nil
}

type riigiTeatajaSyncSession struct {
	items    []riigiTeatajaItem
	date     string
	failures int // in a row
	read     bool
	lastErr  error
}

// NextBatch downloads and prepares the next documents.
//
// A document that fails does not stop the others: the log shows it, and the next
// syncs try it again. The sync fails if the service gives no document at all.
func (s *riigiTeatajaSyncSession) NextBatch(ctx context.Context) (SyncBatch, error) {
	for len(s.items) > 0 {
		batch := s.items[:min(riigiTeatajaBatchSize, len(s.items))]
		s.items = s.items[len(batch):]

		documents := make([]*riigiteataja.Document, len(batch))
		errs := make([]error, len(batch))
		limit := make(chan struct{}, riigiTeatajaWorkers)
		var group sync.WaitGroup
		for i, item := range batch {
			group.Go(func() {
				limit <- struct{}{}
				defer func() { <-limit }()
				documents[i], errs[i] = item.reader.Read(ctx, item.Item, s.date)
			})
		}
		group.Wait()
		if err := ctx.Err(); err != nil {
			return SyncBatch{}, err
		}

		var out []SourceDocument
		for i, item := range batch {
			if err := errs[i]; err != nil {
				common.Warn("riigi teataja: document skipped", zap.String("source_id", item.SourceID), zap.Error(err))
				s.failures++
				s.lastErr = err
				if s.failures >= riigiTeatajaMaxFailures {
					return SyncBatch{}, fmt.Errorf("riigi teataja: %d documents in a row failed: %w", s.failures, err)
				}
				continue
			}
			s.failures, s.read = 0, true
			if documents[i].Text == "" {
				common.Warn("riigi teataja: document has no text", zap.String("source_id", item.SourceID))
				continue
			}
			blob := []byte(documents[i].Text)
			out = append(out, SourceDocument{
				SourceID:           item.SourceID,
				SemanticIdentifier: documents[i].Name,
				Extension:          ".txt",
				Blob:               blob,
				UpdatedAt:          item.ChangedAt,
				SizeBytes:          int64(len(blob)),
				Metadata:           documents[i].Metadata,
			})
		}
		if len(out) > 0 {
			last := batch[len(batch)-1]
			return SyncBatch{Documents: out, Checkpoint: &SyncCheckpoint{Cursor: last.SourceID, SourceID: last.SourceID, UpdatedAt: &last.ChangedAt}}, nil
		}
	}
	if !s.read && s.lastErr != nil {
		return SyncBatch{}, errors.Join(errors.New("riigi teataja: no document could be read"), s.lastErr)
	}
	return SyncBatch{}, io.EOF
}

// Close closes the sync session.
func (s *riigiTeatajaSyncSession) Close() error { return nil }

type riigiTeatajaPruneSession struct{ documents []SlimDocument }

// NextBatch returns the complete snapshot, then io.EOF.
func (s *riigiTeatajaPruneSession) NextBatch(context.Context) (PruneBatch, error) {
	if len(s.documents) == 0 {
		return PruneBatch{}, io.EOF
	}
	batch := PruneBatch{Documents: s.documents}
	s.documents = nil
	return batch, nil
}

// Close closes the prune session.
func (s *riigiTeatajaPruneSession) Close() error { return nil }
