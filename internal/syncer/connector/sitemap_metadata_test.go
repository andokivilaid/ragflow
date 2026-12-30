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
	"reflect"
	"strings"
	"testing"
)

const sitemapFAQPage = `<!DOCTYPE html><html lang="et-EE"><head>
<title>Mis on omavastutus? | Abikeskus</title>
<meta name="description" content="Lühike, selge vastus; komadega.">
<meta property="og:title" content="og title"><meta property="og:site_name" content="Kindlustusest">
<meta property="og:type" content="article">
<link rel="canonical" href="/abi/omavastutus/">
<script type="application/ld+json">{"@type":"Organization","name":"Org"}</script>
<script type="application/ld+json">not json</script>
<script type="application/ld+json">{"@context":"https://schema.org","@type":"FAQPage","mainEntity":[{"@type":"Question","name":"Q"}]}</script>
<script type="application/ld+json">{"@type":"BreadcrumbList","itemListElement":[
 {"@type":"ListItem","position":1,"name":"Avaleht","item":"https://example.com/"},
 {"@type":"ListItem","position":2,"name":"Abikeskus","item":"https://example.com/abi/"},
 {"@type":"ListItem","position":3,"name":"CPM / Masinakindlustus","item":"https://example.com/abi/#cpm"},
 {"@type":"ListItem","position":4,"name":"Mis on omavastutus?","item":"https://example.com/abi/omavastutus/"}]}</script>
</head><body><h1> Mis on
 omavastutus? </h1></body></html>`

func TestSitemapPageMetadataFAQ(t *testing.T) {
	got := sitemapPageMetadata([]byte(sitemapFAQPage), "https://example.com/abi/omavastutus/")
	want := map[string]any{
		"title":       "Mis on omavastutus?",
		"description": "Lühike, selge vastus; komadega.",
		"site_name":   "Kindlustusest",
		"language":    "et",
		"page_type":   "faq",
		"breadcrumb":  "Abikeskus > CPM / Masinakindlustus > Mis on omavastutus?",
		"section":     "Abikeskus",
		"category":    "CPM / Masinakindlustus",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("metadata = %#v\nwant %#v", got, want)
	}
}

func TestSitemapPageMetadataArticleGraph(t *testing.T) {
	page := `<html><head><link rel="canonical" href="https://example.com/blog/a/">
<script type="application/ld+json; charset=utf-8">{"@graph":[{"@type":["BlogPosting"],"headline":"Claude&#x27;i lugu","inLanguage":"et-EE",
"datePublished":"2026-11-20T00:30:00+02:00","dateModified":"2026-11-21","keywords":"AI, agendid",
"author":[{"@type":"Person","name":"Mari Maasikas"},{"@id":"#org"}]}]}</script></head><body><p>x</p></body></html>`
	got := sitemapPageMetadata([]byte(page), "https://example.com/blog/a/?ref=1")
	want := map[string]any{
		"title":         "Claude'i lugu",
		"language":      "et",
		"page_type":     "article",
		"published_at":  "2026-11-20", // not moved to 19 November by a UTC conversion
		"modified_at":   "2026-11-21",
		"canonical_url": "https://example.com/blog/a/",
		"author":        []string{"Mari Maasikas"},
		"keywords":      []string{"AI", "agendid"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("metadata = %#v\nwant %#v", got, want)
	}
}

func TestSitemapPageMetadataOmitsMissingValues(t *testing.T) {
	got := sitemapPageMetadata([]byte(`<html><head><meta name="description" content="  "></head><body><p>Text</p></body></html>`), "https://example.com/x")
	if len(got) != 0 {
		t.Fatalf("metadata = %#v, want none", got)
	}
}

func TestSitemapPageType(t *testing.T) {
	node := func(types ...any) map[string]any { return map[string]any{"@type": types} }
	cases := []struct {
		name  string
		url   string
		nodes []map[string]any
		want  string
	}{
		{"service with faq", "https://example.com/casco/", []map[string]any{node("FAQPage"), node("Service")}, "service"},
		{"glossary", "https://example.com/term/", []map[string]any{node("https://schema.org/DefinedTerm")}, "glossary"},
		{"home", "https://example.com/", []map[string]any{node("FAQPage")}, "home"},
		{"unknown", "https://example.com/x/", []map[string]any{node("Organization")}, ""},
	}
	for _, tc := range cases {
		if got := sitemapPageType(tc.nodes, tc.url); got != tc.want {
			t.Errorf("%s: page type = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestSitemapBreadcrumbTopLevelPage(t *testing.T) {
	page := `<script type="application/ld+json">[{"@type":"BreadcrumbList","itemListElement":[
{"name":"Avaleht","item":{"@id":"/"}},{"item":{"@id":"/kasko/","name":"Kaskokindlustus"}}]}]</script>`
	got := sitemapPageMetadata([]byte(page), "https://example.com/kasko/")
	if got["section"] != "Kaskokindlustus" || got["category"] != "Kaskokindlustus" || got["breadcrumb"] != "Kaskokindlustus" {
		t.Fatalf("metadata = %#v", got)
	}
}

func TestSitemapDate(t *testing.T) {
	for value, want := range map[string]string{
		"2026-12-15T15:27:55Z": "2026-12-15", " 2026-01-02 ": "2026-01-02",
		"2026-13-01": "", "15.12.2026": "", "": "",
	} {
		if got := sitemapDate(value); got != want {
			t.Errorf("sitemapDate(%q) = %q, want %q", value, got, want)
		}
	}
}

func TestCleanSitemapMetadataValueBoundsLength(t *testing.T) {
	if got := cleanSitemapMetadataValue(strings.Repeat("õ", 2000)); got != strings.Repeat("õ", maxSitemapMetadataRunes) {
		t.Fatalf("length = %d runes", len([]rune(got)))
	}
}

// TestSitemapConnectorDocumentMetadata verifies the values that come from the
// sitemap entry, and that metadata does not change the content fingerprint.
func TestSitemapConnectorDocumentMetadata(t *testing.T) {
	fixture := defaultSitemapFixture()
	connector := newSitemapTestConnector(t, map[string]any{}, fixture)
	documents := func() map[string]SourceDocument {
		session, err := connector.OpenSync(t.Context(), SyncRequest{FromBeginning: true})
		if err != nil {
			t.Fatalf("OpenSync failed: %v", err)
		}
		_, list := drainSitemapSession(t, session)
		byURL := map[string]SourceDocument{}
		for _, doc := range list {
			byURL[doc.Metadata["url"].(string)] = doc
		}
		return byURL
	}
	before := documents()
	old, undated, pdf := before["https://example.com/old"], before["https://example.com/undated"], before["https://example.com/brochure.pdf"]
	if old.Metadata["title"] != "Old page" || old.Metadata["modified_at"] != "2026-01-01" || !old.RefreshMetadata {
		t.Fatalf("old = %#v", old)
	}
	if _, ok := undated.Metadata["modified_at"]; ok {
		t.Fatalf("undated page got a modification date: %v", undated.Metadata)
	}
	if pdf.Metadata["page_type"] != "pdf" || pdf.Metadata["modified_at"] != "2026-01-02" {
		t.Fatalf("pdf = %v", pdf.Metadata)
	}

	page := fixture["https://example.com/old"]
	page[1] = strings.Replace(page[1], "<head>", `<head><meta name="description" content="New">`, 1)
	fixture["https://example.com/old"] = page
	after := documents()["https://example.com/old"]
	if after.Metadata["description"] != "New" || after.Fingerprint != old.Fingerprint {
		t.Fatalf("after = %v, fingerprint %q -> %q", after.Metadata, old.Fingerprint, after.Fingerprint)
	}
}
