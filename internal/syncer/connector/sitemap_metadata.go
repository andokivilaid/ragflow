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
	"bytes"
	"encoding/json"
	"html"
	"net/url"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// maxSitemapMetadataRunes bounds one metadata value taken from a page.
const maxSitemapMetadataRunes = 1000

// sitemapPageTypes maps schema.org types to the page_type value. The order is
// the priority: a product page that also carries an FAQ block is a service or
// product page, not an FAQ page.
var sitemapPageTypes = []struct{ schemaType, pageType string }{
	{"DefinedTerm", "glossary"},
	{"BlogPosting", "article"},
	{"NewsArticle", "article"},
	{"TechArticle", "article"},
	{"Article", "article"},
	{"JobPosting", "job"},
	{"Event", "event"},
	{"Product", "product"},
	{"Service", "service"},
	{"ProfilePage", "profile"},
	{"AboutPage", "about"},
	{"ContactPage", "contact"},
	{"HowTo", "how_to"},
	{"QAPage", "faq"},
	{"FAQPage", "faq"},
	{"CollectionPage", "collection"},
}

// sitemapPageMetadata reads descriptive metadata from the markup of one HTML
// page: the <html lang>, <meta>, <link rel=canonical>, <h1> and <title> tags,
// and schema.org JSON-LD blocks. Nothing is guessed: a key is present only when
// the page states its value.
func sitemapPageMetadata(body []byte, pageURL string) map[string]any {
	metadata := map[string]any{}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return metadata
	}
	set := func(key string, candidates ...string) {
		for _, candidate := range candidates {
			if value := cleanSitemapMetadataValue(candidate); value != "" {
				metadata[key] = value
				return
			}
		}
	}

	meta := sitemapMetaTags(doc)
	nodes := sitemapJSONLDNodes(doc)
	var article map[string]any
	for _, node := range nodes {
		if pageType := sitemapNodePageType(node); pageType == "article" {
			article = node
			break
		}
	}

	set("title", doc.Find("h1").First().Text(), jsonLDString(article["headline"]), meta["og:title"], doc.Find("title").First().Text())
	set("description", meta["description"], meta["og:description"], jsonLDString(article["description"]))
	set("site_name", meta["og:site_name"])
	set("language", sitemapLanguage(doc.Find("html").First().AttrOr("lang", "")),
		sitemapLanguage(jsonLDString(article["inLanguage"])), sitemapLanguage(meta["og:locale"]))
	set("page_type", sitemapPageType(nodes, pageURL))
	set("published_at", sitemapDate(jsonLDString(article["datePublished"])), sitemapDate(meta["article:published_time"]))
	set("modified_at", sitemapDate(jsonLDString(article["dateModified"])), sitemapDate(meta["article:modified_time"]))

	if canonical := sitemapCanonicalURL(doc, pageURL); canonical != "" && canonical != pageURL {
		metadata["canonical_url"] = canonical
	}

	for _, node := range nodes {
		if hasSchemaType(node, "DefinedTerm") {
			set("term", jsonLDString(node["name"]))
			break
		}
	}

	if crumbs := sitemapBreadcrumb(nodes, pageURL); len(crumbs) > 0 {
		set("breadcrumb", strings.Join(crumbs, " > "))
		set("section", crumbs[0])
		// The category is the nearest parent. A page directly below the home
		// page has no other parent, so it is its own category.
		if len(crumbs) > 1 {
			set("category", crumbs[len(crumbs)-2])
		} else {
			set("category", crumbs[0])
		}
	}

	if authors := jsonLDNames(article["author"]); len(authors) > 0 {
		metadata["author"] = authors
	} else if author := cleanSitemapMetadataValue(meta["author"]); author != "" {
		metadata["author"] = []string{author}
	}
	keywords := jsonLDKeywords(article["keywords"])
	if len(keywords) == 0 {
		keywords = splitSitemapKeywords(meta["keywords"])
	}
	if len(keywords) > 0 {
		metadata["keywords"] = keywords
	}
	return metadata
}

// sitemapMetaTags returns the first non-empty content of each named <meta> tag.
func sitemapMetaTags(doc *goquery.Document) map[string]string {
	tags := map[string]string{}
	doc.Find("meta[content]").Each(func(_ int, tag *goquery.Selection) {
		name := strings.ToLower(strings.TrimSpace(tag.AttrOr("name", tag.AttrOr("property", ""))))
		content := strings.TrimSpace(tag.AttrOr("content", ""))
		if name == "" || content == "" {
			return
		}
		if _, exists := tags[name]; !exists {
			tags[name] = content
		}
	})
	return tags
}

// sitemapJSONLDNodes returns the top-level schema.org objects of a page,
// including those listed in @graph. Nested objects are not returned: the
// author of an article must not make the page a profile page.
func sitemapJSONLDNodes(doc *goquery.Document) []map[string]any {
	var nodes []map[string]any
	var collect func(value any)
	collect = func(value any) {
		switch typed := value.(type) {
		case []any:
			for _, item := range typed {
				collect(item)
			}
		case map[string]any:
			if graph, ok := typed["@graph"]; ok {
				collect(graph)
			}
			if _, ok := typed["@type"]; ok {
				nodes = append(nodes, typed)
			}
		}
	}
	doc.Find("script").Each(func(_ int, script *goquery.Selection) {
		mediaType, _, _ := strings.Cut(script.AttrOr("type", ""), ";")
		if !strings.EqualFold(strings.TrimSpace(mediaType), "application/ld+json") {
			return
		}
		var value any
		if err := json.Unmarshal([]byte(script.Text()), &value); err != nil {
			return
		}
		collect(value)
	})
	return nodes
}

func hasSchemaType(node map[string]any, schemaType string) bool {
	matches := func(value any) bool {
		text, _ := value.(string)
		text = strings.TrimPrefix(strings.TrimPrefix(text, "https://schema.org/"), "http://schema.org/")
		return text == schemaType
	}
	if list, ok := node["@type"].([]any); ok {
		for _, item := range list {
			if matches(item) {
				return true
			}
		}
		return false
	}
	return matches(node["@type"])
}

func sitemapNodePageType(node map[string]any) string {
	for _, entry := range sitemapPageTypes {
		if hasSchemaType(node, entry.schemaType) {
			return entry.pageType
		}
	}
	return ""
}

// sitemapPageType returns the kind of page, or "" when the page does not say.
func sitemapPageType(nodes []map[string]any, pageURL string) string {
	if parsed, err := url.Parse(pageURL); err == nil && strings.Trim(parsed.Path, "/") == "" && parsed.RawQuery == "" {
		return "home"
	}
	for _, entry := range sitemapPageTypes {
		for _, node := range nodes {
			if hasSchemaType(node, entry.schemaType) {
				return entry.pageType
			}
		}
	}
	return ""
}

// sitemapBreadcrumb returns the names of the first BreadcrumbList, without the
// link to the home page.
func sitemapBreadcrumb(nodes []map[string]any, pageURL string) []string {
	for _, node := range nodes {
		if !hasSchemaType(node, "BreadcrumbList") {
			continue
		}
		items, _ := node["itemListElement"].([]any)
		crumbs := make([]string, 0, len(items))
		for _, item := range items {
			element, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, link := jsonLDString(element["name"]), jsonLDString(element["item"])
			if target, ok := element["item"].(map[string]any); ok {
				link = jsonLDString(target["@id"])
				if name == "" {
					name = jsonLDString(target["name"])
				}
			}
			name = cleanSitemapMetadataValue(name)
			if name == "" || isSitemapHomeURL(link, pageURL) {
				continue
			}
			crumbs = append(crumbs, name)
		}
		return crumbs
	}
	return nil
}

func isSitemapHomeURL(link, pageURL string) bool {
	if link == "" {
		return false
	}
	base, err := url.Parse(pageURL)
	if err != nil {
		return false
	}
	target, err := base.Parse(link)
	return err == nil && strings.EqualFold(target.Host, base.Host) &&
		strings.Trim(target.Path, "/") == "" && target.RawQuery == "" && target.Fragment == ""
}

func sitemapCanonicalURL(doc *goquery.Document, pageURL string) string {
	href := strings.TrimSpace(doc.Find(`link[rel="canonical"]`).First().AttrOr("href", ""))
	if href == "" {
		return ""
	}
	base, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	resolved, err := base.Parse(href)
	if err != nil || (resolved.Scheme != "http" && resolved.Scheme != "https") {
		return ""
	}
	return resolved.String()
}

// sitemapLanguage reduces a language tag such as "et-EE" or "et_EE" to "et", so
// that one filter value matches every page in that language.
func sitemapLanguage(tag string) string {
	primary, _, _ := strings.Cut(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-"), "-")
	return strings.ToLower(primary)
}

// sitemapDate returns the calendar date (YYYY-MM-DD) of a W3C date or date-time
// exactly as the source wrote it. It is not moved to UTC, because that can
// change the day.
func sitemapDate(value string) string {
	value = strings.TrimSpace(value)
	if len(value) < len(time.DateOnly) {
		return ""
	}
	date := value[:len(time.DateOnly)]
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return ""
	}
	return date
}

func jsonLDString(value any) string {
	text, _ := value.(string)
	return text
}

// jsonLDNames returns the names in a string, an object with a name, or a list.
func jsonLDNames(value any) []string {
	switch typed := value.(type) {
	case string:
		if name := cleanSitemapMetadataValue(typed); name != "" {
			return []string{name}
		}
	case map[string]any:
		return jsonLDNames(jsonLDString(typed["name"]))
	case []any:
		var names []string
		for _, item := range typed {
			names = append(names, jsonLDNames(item)...)
		}
		return names
	}
	return nil
}

func jsonLDKeywords(value any) []string {
	if text, ok := value.(string); ok {
		return splitSitemapKeywords(text)
	}
	return jsonLDNames(value)
}

func splitSitemapKeywords(value string) []string {
	var keywords []string
	for _, part := range strings.Split(value, ",") {
		if keyword := cleanSitemapMetadataValue(part); keyword != "" {
			keywords = append(keywords, keyword)
		}
	}
	return keywords
}

// cleanSitemapMetadataValue decodes HTML entities (JSON-LD text often carries
// them), collapses whitespace and bounds the length.
func cleanSitemapMetadataValue(value string) string {
	value = strings.Join(strings.Fields(html.UnescapeString(value)), " ")
	if runes := []rune(value); len(runes) > maxSitemapMetadataRunes {
		value = strings.TrimSpace(string(runes[:maxSitemapMetadataRunes]))
	}
	return value
}
