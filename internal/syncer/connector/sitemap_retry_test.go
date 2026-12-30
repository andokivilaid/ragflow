//
// Copyright 2026 The InfiniFlow Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
//

package connector

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newSitemapRetryServer serves the statuses in order, and then 200. It returns
// the connector, the URL, and the waits and requests that were made.
func newSitemapRetryServer(t *testing.T, retryAfter string, statuses ...int) (*SitemapConnector, string, *[]time.Duration, *int) {
	t.Helper()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests <= len(statuses) {
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.WriteHeader(statuses[requests-1])
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(server.Close)

	restoreSafe, restoreSleep := sitemapAssertURLSafe, sitemapSleep
	t.Cleanup(func() { sitemapAssertURLSafe, sitemapSleep = restoreSafe, restoreSleep })
	sitemapAssertURLSafe = func(string) (string, string, error) { return "127.0.0.1", "127.0.0.1", nil }
	waits := []time.Duration{}
	sitemapSleep = func(ctx context.Context, wait time.Duration) error {
		waits = append(waits, wait)
		return ctx.Err()
	}

	connector, err := NewSitemapConnector(map[string]any{"sitemap_url": server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return connector, server.URL, &waits, &requests
}

// TestSitemapFetchRetries verifies which answers are requested again, and that
// the wait is the one the website asks for.
func TestSitemapFetchRetries(t *testing.T) {
	limit := http.StatusTooManyRequests
	cases := []struct {
		name       string
		retryAfter string
		statuses   []int
		wantWaits  []time.Duration
		wantStatus int
	}{
		{"limit with Retry-After", "44", []int{limit}, []time.Duration{45 * time.Second}, 0},
		{"limit without Retry-After", "", []int{limit, limit}, []time.Duration{15 * time.Second, 30 * time.Second}, 0},
		{"limit that does not end", "1", []int{limit, limit, limit, limit, limit, limit, limit}, []time.Duration{2 * time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second, 2 * time.Second}, limit},
		{"too long wait", "3600", []int{limit}, nil, limit},
		{"server error", "", []int{502, 500}, []time.Duration{2 * time.Second, 4 * time.Second}, 0},
		{"server error that does not end", "", []int{500, 500, 500, 500}, []time.Duration{2 * time.Second, 4 * time.Second}, 500},
		{"blocked", "", []int{403}, nil, 403},
		{"missing", "", []int{404}, nil, 404},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			connector, rawURL, waits, requests := newSitemapRetryServer(t, tc.retryAfter, tc.statuses...)
			body, _, err := connector.fetchRemote(t.Context(), rawURL)
			if got := sitemapHTTPStatus(err); got != tc.wantStatus || (err == nil) != (string(body) == "ok") {
				t.Fatalf("body = %q, err = %v, want status %d", body, err, tc.wantStatus)
			}
			if len(*waits) != len(tc.wantWaits) || *requests != len(tc.wantWaits)+1 {
				t.Fatalf("waits = %v, requests = %d, want waits %v", *waits, *requests, tc.wantWaits)
			}
			for i, want := range tc.wantWaits {
				if (*waits)[i] != want {
					t.Fatalf("waits = %v, want %v", *waits, tc.wantWaits)
				}
			}
		})
	}
}

func TestParseSitemapRetryAfter(t *testing.T) {
	now := mustTime(t, "2026-12-30T21:00:00Z")
	for value, want := range map[string]time.Duration{
		"":                              0,
		"soon":                          0,
		"-5":                            0,
		"0":                             time.Second,
		"43":                            44 * time.Second,
		"Wed, 30 Dec 2026 21:01:00 GMT": 61 * time.Second,
		"Wed, 30 Dec 2026 20:00:00 GMT": time.Second,
	} {
		if got := parseSitemapRetryAfter(value, now); got != want {
			t.Errorf("parseSitemapRetryAfter(%q) = %v, want %v", value, got, want)
		}
	}
}

// failSitemapURLs makes the fixture answer with the given errors.
func failSitemapURLs(connector *SitemapConnector, failures map[string]error) {
	next := connector.fetch
	connector.fetch = func(ctx context.Context, rawURL string) ([]byte, string, error) {
		if err := failures[rawURL]; err != nil {
			return nil, "", err
		}
		return next(ctx, rawURL)
	}
}

// TestSitemapSyncStopsAtRequestLimit verifies that a website that keeps refusing
// requests fails the sync, instead of a sync that looks complete.
func TestSitemapSyncStopsAtRequestLimit(t *testing.T) {
	connector := newSitemapTestConnector(t, map[string]any{}, defaultSitemapFixture())
	failSitemapURLs(connector, map[string]error{"https://example.com/new": &sitemapHTTPError{status: 429}})
	session, err := connector.OpenSync(t.Context(), SyncRequest{FromBeginning: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = session.NextBatch(t.Context()); !isSitemapRateLimited(err) {
		t.Fatalf("NextBatch error = %v, want a request limit error", err)
	}
}

// TestSitemapSyncReportsFailures verifies that skipped pages and PDFs are counted.
func TestSitemapSyncReportsFailures(t *testing.T) {
	connector := newSitemapTestConnector(t, map[string]any{"follow_pdf_links": true}, defaultSitemapFixture())
	failSitemapURLs(connector, map[string]error{
		"https://example.com/old":            &sitemapHTTPError{status: 500},
		"https://example.com/docs/guide.pdf": &sitemapHTTPError{status: 404},
	})
	session, err := connector.OpenSync(t.Context(), SyncRequest{FromBeginning: true})
	if err != nil {
		t.Fatal(err)
	}
	drainSitemapSession(t, session)
	count, messages := session.(FetchFailureReporter).FetchFailures()
	if count != 2 || len(messages) != 2 || !strings.Contains(messages[1], "guide.pdf: remote URL returned HTTP 404") {
		t.Fatalf("failures = %d %v", count, messages)
	}
}

// TestSitemapSyncCanceledIsNotComplete verifies that a canceled fetch does not
// end the session as if all pages were read.
func TestSitemapSyncCanceledIsNotComplete(t *testing.T) {
	connector := newSitemapTestConnector(t, map[string]any{"url_filter": "/new$"}, defaultSitemapFixture())
	session, err := connector.OpenSync(t.Context(), SyncRequest{FromBeginning: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	connector.fetch = func(context.Context, string) ([]byte, string, error) {
		cancel()
		return nil, "", context.Canceled
	}
	if _, err := session.NextBatch(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, io.EOF) {
		t.Fatalf("NextBatch error = %v, want canceled", err)
	}
}

// TestSitemapPruneNeedsEveryPage verifies that PDFs are not reported as deleted
// when a page that can link to them was not readable.
func TestSitemapPruneNeedsEveryPage(t *testing.T) {
	for _, tc := range []struct {
		status  int
		wantErr bool
	}{{429, true}, {503, true}, {403, true}, {404, false}, {410, false}} {
		connector := newSitemapTestConnector(t, map[string]any{"follow_pdf_links": true}, defaultSitemapFixture())
		failSitemapURLs(connector, map[string]error{"https://example.com/new": &sitemapHTTPError{status: tc.status}})
		if _, err := connector.OpenPrune(t.Context(), PruneRequest{}); (err != nil) != tc.wantErr {
			t.Errorf("status %d: OpenPrune error = %v, want error %v", tc.status, err, tc.wantErr)
		}
	}
}

// TestExtractPDFLinksBaseHref verifies that relative links use <base href>.
func TestExtractPDFLinksBaseHref(t *testing.T) {
	const link = `<a href="media/terms.pdf">Terms</a>`
	for _, tc := range []struct{ head, want string }{
		{"", "https://www.example.com/en/business/media/terms.pdf"},
		{`<base href="https://www.example.com">`, "https://www.example.com/media/terms.pdf"},
		{`<base href="/docs/">`, "https://www.example.com/docs/media/terms.pdf"},
		{`<base target="_blank"><base href="/a/"><base href="/b/">`, "https://www.example.com/a/media/terms.pdf"},
	} {
		got := extractPDFLinks([]byte("<html><head>"+tc.head+"</head><body>"+link+"</body></html>"), "https://www.example.com/en/business/liability")
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("head %q: links = %v, want %s", tc.head, got, tc.want)
		}
	}
}

// TestSitemapIncrementalSyncFindsChanges covers what the date of a page does not
// show: a PDF replaced at the same address, and a page that was not readable.
func TestSitemapIncrementalSyncFindsChanges(t *testing.T) {
	start := mustTime(t, "2026-02-01T00:00:00Z")
	request := SyncRequest{
		WindowStart: &start,
		WindowEnd:   mustTime(t, "2026-02-02T00:00:00Z"),
		IsStored:    func(sourceID string) bool { return sourceID != expectedSitemapSourceID("https://example.com/old") },
	}
	for _, tc := range []struct {
		name   string
		config map[string]any
		want   []string
	}{
		{"page not stored", map[string]any{"url_filter": "/(old|new)$"}, []string{"https://example.com/old"}},
		{"follow PDF links", map[string]any{"url_filter": "/new$", "follow_pdf_links": true}, []string{"https://example.com/new", "https://example.com/docs/guide.pdf", "https://example.com/docs/manual.pdf?download=1#page=2"}},
	} {
		connector := newSitemapTestConnector(t, tc.config, defaultSitemapFixture())
		session, err := connector.OpenSync(t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		_, documents := drainSitemapSession(t, session)
		if got := sitemapDocIDs(documents); strings.Join(got, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s: documents = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestSitemapIncrementalSyncSameDayDate verifies that a page edited later on the
// day of the previous sync is read, although its date has no time.
func TestSitemapIncrementalSyncSameDayDate(t *testing.T) {
	connector := newSitemapTestConnector(t, map[string]any{"url_filter": "/old$"}, defaultSitemapFixture())
	for start, want := range map[string]int{"2026-01-01T09:00:00Z": 1, "2026-01-02T12:00:00Z": 0} {
		windowStart := mustTime(t, start)
		session, err := connector.OpenSync(t.Context(), SyncRequest{WindowStart: &windowStart, WindowEnd: mustTime(t, "2026-01-05T00:00:00Z")})
		if err != nil {
			t.Fatal(err)
		}
		if _, documents := drainSitemapSession(t, session); len(documents) != want {
			t.Errorf("window start %s: %d documents, want %d", start, len(documents), want)
		}
	}
}
