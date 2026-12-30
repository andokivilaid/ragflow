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
package riigiteataja

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

const (
	site = "https://www.riigiteataja.ee"
	// maxPageSize is the maximum that the act list accepts.
	maxPageSize   = 500
	fetchAttempts = 3
)

// Fetch downloads one URL. It returns a *StatusError for an HTTP error status.
type Fetch func(ctx context.Context, rawURL string) ([]byte, error)

// StatusError is an HTTP error status of the service.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("HTTP %d", e.Code) }

// Client reads the public API of Riigi Teataja.
type Client struct {
	fetch      Fetch
	retryDelay time.Duration
}

// NewClient creates a client that downloads through fetch.
func NewClient(fetch Fetch) *Client {
	return &Client{fetch: fetch, retryDelay: time.Second}
}

// listEntry is one act edition in the act list.
type listEntry struct {
	ID           int64  `json:"globaalID"`     // one edition of an act
	GroupID      int64  `json:"terviktekstID"` // the same for all editions of an act
	Abbreviation string `json:"lyhend"`
	ModifiedMS   int64  `json:"muudetud"`
	Validity     struct {
		From string `json:"algus"`
		To   string `json:"lopp"`
	} `json:"kehtivus"`
}

// startsAfter tells if the edition starts after a date, or with a future event.
func (e listEntry) startsAfter(date string) bool {
	if e.Validity.From != "" {
		return e.Validity.From > date
	}
	return e.Validity.To == ""
}

func (c *Client) get(ctx context.Context, rawURL string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < fetchAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(c.retryDelay << (attempt - 1)):
			}
		}
		body, err := c.fetch(ctx, rawURL)
		if err == nil {
			return body, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		lastErr = err
		var status *StatusError
		if errors.As(err, &status) && status.Code != 429 && status.Code < 500 {
			break
		}
	}
	return nil, fmt.Errorf("riigi teataja: %s: %w", rawURL, lastErr)
}

func (c *Client) getJSON(ctx context.Context, rawURL string, out any) error {
	body, err := c.get(ctx, rawURL)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("riigi teataja: unexpected answer from %s: %w", rawURL, err)
	}
	return nil
}

// page reads one page of the act list and returns the total number of entries.
//
// The service needs all three validity parameters. With only "kehtiv" it also
// returns editions that are not in force on the date.
func (c *Client) page(ctx context.Context, kind, validOn string, number, size int) ([]listEntry, int, error) {
	query := url.Values{
		"leht":           {strconv.Itoa(number)},
		"limiit":         {strconv.Itoa(size)},
		"dokument":       {kind},
		"kehtivKehtetus": {"false"},
		"mitteJoustunud": {"false"},
	}
	if validOn != "" {
		query.Set("kehtiv", validOn)
	}
	var answer struct {
		Acts []listEntry `json:"aktid"`
		Meta *struct {
			Total int `json:"kokku"`
		} `json:"metaandmed"`
	}
	rawURL := site + "/api/oigusakt_otsing/1/otsi?" + query.Encode()
	if err := c.getJSON(ctx, rawURL, &answer); err != nil {
		return nil, 0, err
	}
	if answer.Meta == nil {
		return nil, 0, fmt.Errorf("riigi teataja: the answer is not an act list: %s", rawURL)
	}
	return answer.Acts, answer.Meta.Total, nil
}

// list returns all entries of one kind that are in force on a date, or all
// editions if validOn is empty.
//
// The order of a long list is not stable: some entries come on two pages and
// others on none. Another page size moves the page limits, so the list is read
// again until it is complete. An incomplete list is an error, because the prune
// step deletes each document that the list does not have.
func (c *Client) list(ctx context.Context, kind, validOn string) ([]listEntry, error) {
	seen := map[int64]struct{}{}
	var entries []listEntry
	total := 0
	for size := maxPageSize; size > maxPageSize-60; size -= 10 {
		for number, read := 1, 0; ; number++ {
			acts, count, err := c.page(ctx, kind, validOn, number, size)
			if err != nil {
				return nil, err
			}
			total = count
			for _, act := range acts {
				if _, ok := seen[act.ID]; !ok {
					seen[act.ID] = struct{}{}
					entries = append(entries, act)
				}
			}
			read += len(acts)
			if read >= total || len(acts) == 0 {
				break
			}
		}
		if len(entries) >= total {
			break
		}
	}
	if total == 0 || len(entries) < total {
		return nil, fmt.Errorf("riigi teataja: the list of %q has only %d of %d entries", kind, len(entries), total)
	}
	return entries, nil
}

func (c *Client) actXML(ctx context.Context, id int64) ([]byte, error) {
	return c.get(ctx, fmt.Sprintf("%s/public-api/api/v1/akt/%d/xml", site, id))
}

// actPage has the fields of the act page that the XML does not have. The web
// site uses this address, but the documentation of the service does not name it.
type actPage struct {
	GroupID       json.Number `json:"grupiId"`
	Classes       []string    `json:"liigitused"`
	TranslationID json.Number `json:"tolkeSeosId"`
	Parameters    struct {
		PublishedOn string `json:"avaldamiseKuupaev"`
	} `json:"aktiParameetrid"`
}

func (c *Client) actPage(ctx context.Context, id int64) (*actPage, error) {
	rawURL := fmt.Sprintf("%s/public-api/api/v1/akt/%d", site, id)
	var page actPage
	if err := c.getJSON(ctx, rawURL, &page); err != nil {
		return nil, err
	}
	if page.GroupID == "" {
		return nil, fmt.Errorf("riigi teataja: the answer is not an act page: %s", rawURL)
	}
	return &page, nil
}

type classNode struct {
	Name     string      `json:"nimi"`
	Code     string      `json:"globaalneKood"`
	Children []classNode `json:"alamad"`
}

// classNames returns the name of each class of the act pages, by its full code.
func (c *Client) classNames(ctx context.Context) (map[string]string, error) {
	var tree []classNode
	if err := c.getJSON(ctx, site+"/public-api/api/v1/avalik/koikLiigitused", &tree); err != nil {
		return nil, err
	}
	names := map[string]string{}
	var walk func(nodes []classNode)
	walk = func(nodes []classNode) {
		for _, node := range nodes {
			names[node.Code] = oneLine(node.Name)
			walk(node.Children)
		}
	}
	walk(tree)
	if len(names) == 0 {
		return nil, errors.New("riigi teataja: the classification is empty")
	}
	return names, nil
}
