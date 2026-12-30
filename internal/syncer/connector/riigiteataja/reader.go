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
//
// Package riigiteataja reads Riigi Teataja, the official gazette of Estonia, and
// prepares its documents for RAGFlow.
//
// A Reader reads one document type. All acts (laws, regulations, orders and
// decisions of the Riigikogu) have the same list and the same XML, so one reader
// is sufficient for them. Another source, such as the court decisions, needs a
// reader of its own; add it to documentTypes.
package riigiteataja

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Document types. The web form stores these values.
const (
	TypeLaw               = "law"
	TypeRegulation        = "regulation"
	TypeOrder             = "order"
	TypeRiigikoguDecision = "riigikogu_decision"
	TypeCourtDecision     = "court_decision"
)

// ErrTypeBlocked reports a document type that the source must not read yet.
var ErrTypeBlocked = errors.New("document type is not available")

type documentType struct {
	reader func(*Client) Reader
	// blocked is the reason why the type has no reader yet.
	blocked string
}

var documentTypes = map[string]documentType{
	TypeLaw:               {reader: actReader(kindLaw)},
	TypeRegulation:        {reader: actReader("määrus")}, // state and municipality
	TypeOrder:             {reader: actReader("korraldus")},
	TypeRiigikoguDecision: {reader: actReader("otsus")},
	TypeCourtDecision: {blocked: "robots.txt of Riigi Teataja does not permit automatic reading of the court decisions. " +
		"Get the permission of the publisher first"},
}

// Reader reads one document type.
type Reader interface {
	// List returns each document that is in the source on a date (YYYY-MM-DD). The
	// list is complete, or List returns an error. It does not download the documents.
	List(ctx context.Context, date string, options ListOptions) ([]Item, error)
	// Read downloads one document and prepares its text and metadata.
	Read(ctx context.Context, item Item, date string) (*Document, error)
	// Check does one small request, for the connection test.
	Check(ctx context.Context) error
}

// ListOptions limits or extends the list.
type ListOptions struct {
	// Only has abbreviations or group IDs. Empty: all documents.
	Only []string
	// LawsWithAbbreviation leaves out the laws without an official abbreviation. Most of
	// them only approve a treaty. It has no effect on other types or if Only has a value.
	LawsWithAbbreviation bool
	// Upcoming tells what to read of the published editions that start after the date.
	Upcoming string
}

// Values of ListOptions.Upcoming. The web form stores them.
const (
	UpcomingNone = "none"
	// UpcomingChanges reads only the sections that differ from the edition before.
	// About 98 % of the text of the upcoming editions is a copy.
	UpcomingChanges = "changes"
	UpcomingFull    = "full"
)

// Item is one document in the list.
type Item struct {
	// SourceID stays the same when an amendment gives a new edition of the act, so
	// the new edition replaces the old one in the dataset.
	SourceID string
	// ChangedAt is the last change in the source, or the start of the edition if it is later.
	ChangedAt time.Time

	entry listEntry
	// previous is the edition to compare with. 0: read the full text.
	previous int64
}

// Document is one document, ready for EstonianLawChunker.
type Document struct {
	Name     string
	Text     string
	Metadata map[string]any
}

// NewReader returns the reader for a document type.
func NewReader(name string, client *Client) (Reader, error) {
	kind, ok := documentTypes[name]
	switch {
	case !ok:
		return nil, fmt.Errorf("unknown document type %q", name)
	case kind.reader == nil:
		return nil, fmt.Errorf("%w: %s: %s", ErrTypeBlocked, name, kind.blocked)
	}
	return kind.reader(client), nil
}

// Location is the time zone of the validity dates.
var Location = func() *time.Location {
	location, err := time.LoadLocation("Europe/Tallinn")
	if err != nil { // no time zone database on this computer
		return time.FixedZone("EET", 2*60*60)
	}
	return location
}()

// kindLaw is the value of "dokument" for laws in the act list.
const kindLaw = "seadus"

type acts struct {
	client *Client
	kind   string // the value of "dokument" in the act list

	mu    sync.Mutex
	names map[string]string // classification, read one time
}

func actReader(kind string) func(*Client) Reader {
	return func(client *Client) Reader { return &acts{client: client, kind: kind} }
}

func (r *acts) Check(ctx context.Context) error {
	_, total, err := r.client.page(ctx, r.kind, time.Now().In(Location).Format(time.DateOnly), 1, 1)
	if err == nil && total == 0 {
		err = fmt.Errorf("riigi teataja: the list of %q is empty", r.kind)
	}
	return err
}

func (r *acts) List(ctx context.Context, date string, options ListOptions) ([]Item, error) {
	entries, err := r.client.list(ctx, r.kind, date)
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(entries))
	for _, entry := range entries {
		items = append(items, newItem(fmt.Sprintf("act:%d", entry.GroupID), entry))
	}
	if options.Upcoming == UpcomingChanges || options.Upcoming == UpcomingFull {
		all, err := r.client.list(ctx, r.kind, "")
		if err != nil {
			return nil, err
		}
		for _, entry := range all {
			if !entry.startsAfter(date) {
				continue
			}
			item := newItem(fmt.Sprintf("edition:%d", entry.ID), entry)
			if options.Upcoming == UpcomingChanges {
				item.previous = previousEdition(entry, entries, all)
			}
			items = append(items, item)
		}
	}
	if len(options.Only) > 0 {
		items = slices.DeleteFunc(items, func(item Item) bool {
			return !slices.ContainsFunc(options.Only, func(name string) bool {
				return strings.EqualFold(name, item.entry.Abbreviation) || name == strconv.FormatInt(item.entry.GroupID, 10)
			})
		})
	} else if options.LawsWithAbbreviation && r.kind == kindLaw {
		groups := map[int64]bool{} // an edition can have the abbreviation when another one does not
		for _, item := range items {
			groups[item.entry.GroupID] = groups[item.entry.GroupID] || strings.TrimSpace(item.entry.Abbreviation) != ""
		}
		items = slices.DeleteFunc(items, func(item Item) bool { return !groups[item.entry.GroupID] })
	}
	// The order must be stable, because a sync that stops continues after a source ID.
	slices.SortFunc(items, func(a, b Item) int { return cmp.Compare(a.SourceID, b.SourceID) })
	return items, nil
}

// previousEdition returns the ID of the edition before an upcoming edition, or 0 for a
// new act. An edition without a start date is compared with the edition now in force.
func previousEdition(entry listEntry, current, all []listEntry) int64 {
	var previous listEntry
	for _, other := range current {
		if other.GroupID == entry.GroupID {
			previous = other
		}
	}
	for _, other := range all {
		if previous.ID != 0 && other.GroupID == entry.GroupID && other.Validity.From > previous.Validity.From && other.Validity.From < entry.Validity.From {
			previous = other
		}
	}
	return previous.ID
}

func newItem(sourceID string, entry listEntry) Item {
	changed := time.UnixMilli(entry.ModifiedMS).UTC()
	if start, err := time.ParseInLocation(time.DateOnly, entry.Validity.From, Location); err == nil && start.After(changed) {
		changed = start.UTC()
	}
	return Item{SourceID: sourceID, ChangedAt: changed, entry: entry}
}

func (r *acts) Read(ctx context.Context, item Item, date string) (*Document, error) {
	names, err := r.classNames(ctx)
	if err != nil {
		return nil, err
	}
	id := item.entry.ID
	result, err := r.act(ctx, id, item, date)
	if err != nil {
		return nil, err
	}
	page, err := r.client.actPage(ctx, id)
	if err != nil {
		return nil, err
	}
	result.addPage(page, names)
	metadata := result.metadata()
	var text string
	if item.previous == 0 {
		text, err = result.render()
	} else {
		var previous *act
		if previous, err = r.act(ctx, item.previous, item, date); err != nil {
			return nil, err
		}
		metadata["changes_only"] = "yes"
		text, err = result.renderChanges(previous)
	}
	if err != nil {
		return nil, fmt.Errorf("riigi teataja: act %d: %w", id, err)
	}
	return &Document{Name: result.name(), Text: text, Metadata: metadata}, nil
}

// act downloads and parses one edition of the act of an item.
func (r *acts) act(ctx context.Context, id int64, item Item, date string) (*act, error) {
	data, err := r.client.actXML(ctx, id)
	if err != nil {
		return nil, err
	}
	result, err := parseAct(data, strconv.FormatInt(id, 10), strconv.FormatInt(item.entry.GroupID, 10), date)
	if err != nil {
		return nil, fmt.Errorf("riigi teataja: act %d: %w", id, err)
	}
	return result, nil
}

func (r *acts) classNames(ctx context.Context) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.names == nil {
		names, err := r.client.classNames(ctx)
		if err != nil {
			return nil, err
		}
		r.names = names
	}
	return r.names, nil
}
