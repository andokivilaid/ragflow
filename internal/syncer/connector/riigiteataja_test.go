//
//  Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
//
//  Licensed under the Apache License, Version 2.0 (the "License");
//  you may not use this file except in compliance with the License.
//  You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
//  Unless required by applicable law or agreed to in writing, software
//  distributed under the License is distributed on an "AS IS" BASIS,
//  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
//  See the License for the specific language governing permissions and
//  limitations under the License.
//

package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ragflow/internal/syncer/connector/riigiteataja"
)

// riigiTeatajaFake serves acts that are in force. The key is the group ID and the edition ID.
type riigiTeatajaFake struct {
	mu       sync.Mutex
	modified map[int]time.Time
	broken   map[int]bool
	read     []int
}

var riigiTeatajaActPath = regexp.MustCompile(`/akt/(\d+)(/xml)?$`)

func (f *riigiTeatajaFake) fetch(_ context.Context, rawURL string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Contains(rawURL, "/otsi?") {
		acts := []map[string]any{}
		for id, modified := range f.modified {
			acts = append(acts, map[string]any{"globaalID": id, "terviktekstID": id, "lyhend": fmt.Sprintf("S%d", id),
				"muudetud": modified.UnixMilli(), "kehtivus": map[string]any{"algus": "2020-01-01"}})
		}
		return json.Marshal(map[string]any{"aktid": acts, "metaandmed": map[string]any{"kokku": len(acts)}})
	}
	if strings.HasSuffix(rawURL, "/koikLiigitused") {
		return []byte(`[{"nimi":"A","globaalneKood":"0¤1"}]`), nil
	}
	match := riigiTeatajaActPath.FindStringSubmatch(rawURL)
	id, _ := strconv.Atoi(match[1])
	if f.broken[id] {
		return nil, &riigiteataja.StatusError{Code: 404}
	}
	if match[2] == "" {
		return fmt.Appendf(nil, `{"grupiId":%d,"tolkeSeosId":0}`, id), nil
	}
	f.read = append(f.read, id)
	return fmt.Appendf(nil, "<oigusakt><metaandmed><lyhend>S%d</lyhend><kehtivus><kehtivuseAlgus>2020-01-01</kehtivuseAlgus></kehtivus></metaandmed>"+
		"<aktinimi><nimi><pealkiri>Seadus</pealkiri></nimi></aktinimi><sisu><paragrahv><paragrahvNr>1</paragrahvNr><kuvatavNr>§ 1.</kuvatavNr>"+
		"<sisuTekst><tavatekst>Tekst.</tavatekst></sisuTekst></paragrahv></sisu></oigusakt>", id), nil
}

func riigiTeatajaTest(t *testing.T, count int) (*RiigiTeatajaConnector, *riigiTeatajaFake) {
	t.Helper()
	fake := &riigiTeatajaFake{modified: map[int]time.Time{}, broken: map[int]bool{}}
	for i := range count {
		fake.modified[101+i] = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	connector, err := newRiigiTeatajaConnector(map[string]any{"upcoming": "none"}, fake.fetch)
	if err != nil {
		t.Fatal(err)
	}
	return connector, fake
}

func riigiTeatajaSync(t *testing.T, connector *RiigiTeatajaConnector, request SyncRequest) ([]SourceDocument, []SyncCheckpoint, error) {
	t.Helper()
	session, err := connector.OpenSync(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	var documents []SourceDocument
	var checkpoints []SyncCheckpoint
	for {
		batch, err := session.NextBatch(t.Context())
		if errors.Is(err, io.EOF) {
			return documents, checkpoints, nil
		}
		if err != nil {
			return documents, checkpoints, err
		}
		documents = append(documents, batch.Documents...)
		checkpoints = append(checkpoints, *batch.Checkpoint)
	}
}

func riigiTeatajaIDs(documents []SourceDocument) []string {
	var ids []string
	for _, document := range documents {
		ids = append(ids, document.SourceID)
	}
	return ids
}

func TestRiigiTeatajaFirstSync(t *testing.T) {
	connector, _ := riigiTeatajaTest(t, 10)
	documents, _, err := riigiTeatajaSync(t, connector, SyncRequest{FromBeginning: true, WindowEnd: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)})
	if err != nil || len(documents) != 10 {
		t.Fatalf("got %d documents, error %v", len(documents), err)
	}
	first := documents[0]
	if first.SourceID != "act:101" || first.Extension != ".txt" || string(first.Blob) != "=====\nS101 § 1 | Tekst.\n" {
		t.Errorf("got %+v, text %q", first, first.Blob)
	}
	// With a fingerprint, the runner does not write changed metadata of an equal text.
	if first.Fingerprint != "" {
		t.Errorf("fingerprint = %q, want none", first.Fingerprint)
	}
	if first.Metadata["rt_id"] != "101" {
		t.Errorf("metadata = %v", first.Metadata)
	}
}

func TestRiigiTeatajaNextSyncReadsOnlyChanges(t *testing.T) {
	connector, fake := riigiTeatajaTest(t, 5)
	start := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	fake.modified[103] = start.Add(time.Hour)
	request := SyncRequest{ConnectorID: "c", KBID: "k", WindowStart: &start, WindowEnd: start.AddDate(0, 0, 1), Fingerprints: map[string]string{}}
	for _, id := range []int{101, 102, 103, 104} { // the dataset does not have 105
		request.Fingerprints[contentFingerprint(fmt.Appendf(nil, "k:c:act:%d", id))] = "x"
	}
	documents, _, err := riigiTeatajaSync(t, connector, request)
	if got := riigiTeatajaIDs(documents); err != nil || !slices.Equal(got, []string{"act:103", "act:105"}) {
		t.Errorf("got %v, error %v", got, err)
	}

	// The first sync of a month reads all acts.
	request.WindowEnd = time.Date(2026, 7, 1, 1, 0, 0, 0, time.UTC)
	documents, _, err = riigiTeatajaSync(t, connector, request)
	if err != nil || len(documents) != 5 {
		t.Errorf("got %d documents, error %v", len(documents), err)
	}
}

func TestRiigiTeatajaResume(t *testing.T) {
	connector, _ := riigiTeatajaTest(t, 20)
	request := SyncRequest{FromBeginning: true, WindowEnd: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)}
	all, checkpoints, err := riigiTeatajaSync(t, connector, request)
	if err != nil {
		t.Fatal(err)
	}
	request.Resume = &checkpoints[0]
	rest, _, err := riigiTeatajaSync(t, connector, request)
	if err != nil || !slices.Equal(riigiTeatajaIDs(rest), riigiTeatajaIDs(all)[riigiTeatajaBatchSize:]) {
		t.Errorf("got %v, error %v", riigiTeatajaIDs(rest), err)
	}
}

func TestRiigiTeatajaFailures(t *testing.T) {
	connector, fake := riigiTeatajaTest(t, 12)
	request := SyncRequest{FromBeginning: true, WindowEnd: time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)}
	fake.broken[104] = true
	documents, _, err := riigiTeatajaSync(t, connector, request)
	if err != nil || len(documents) != 11 {
		t.Errorf("one bad document must not stop the sync: got %d documents, error %v", len(documents), err)
	}
	for id := range fake.modified {
		fake.broken[id] = true
	}
	if _, _, err := riigiTeatajaSync(t, connector, request); err == nil {
		t.Error("the sync must fail if the service does not work")
	}
	connector, fake = riigiTeatajaTest(t, 2)
	fake.broken[101], fake.broken[102] = true, true
	if _, _, err := riigiTeatajaSync(t, connector, request); err == nil {
		t.Error("the sync must fail if no document can be read")
	}
}

func TestRiigiTeatajaPrune(t *testing.T) {
	connector, fake := riigiTeatajaTest(t, 3)
	session, err := connector.OpenPrune(t.Context(), PruneRequest{})
	if err != nil {
		t.Fatal(err)
	}
	batch, err := session.NextBatch(t.Context())
	if err != nil || len(batch.Documents) != 3 {
		t.Errorf("got %v, error %v", batch, err)
	}
	if _, err := session.NextBatch(t.Context()); !errors.Is(err, io.EOF) {
		t.Errorf("got %v", err)
	}
	clear(fake.modified)
	if _, err := connector.OpenPrune(t.Context(), PruneRequest{}); err == nil {
		t.Error("an empty list must be an error, because prune would delete all documents")
	}
}

func TestRiigiTeatajaConfig(t *testing.T) {
	registry := NewRegistry()
	RegisterBuiltIns(registry)
	opened, err := registry.OpenFromConfig("riigi_teataja", map[string]any{"document_types": []any{"regulation", "law"}, "acts": []any{"VÕS"}})
	if err != nil {
		t.Fatal(err)
	}
	connector, ok := opened.(*RiigiTeatajaConnector)
	if !ok || !slices.Equal(connector.types, []string{"law", "regulation"}) || !slices.Equal(connector.options.Only, []string{"VÕS"}) ||
		connector.options.Upcoming != riigiteataja.UpcomingChanges {
		t.Errorf("got %+v", opened)
	}
	for _, config := range []map[string]any{{"document_types": []any{"court_decision"}}, {"document_types": []any{"x"}}, {"upcoming": "x"}} {
		if _, err := NewRiigiTeatajaConnector(config); err == nil {
			t.Errorf("%v: want an error", config)
		}
	}
}
