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
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const today = "2026-12-30"

// edition is one act edition of the fake service. The act has the sections "body".
type edition struct {
	id, group int64
	short     string
	from, to  string
	body      string
}

func section(number, text string) string {
	return fmt.Sprintf("<paragrahv><paragrahvNr>%[1]s</paragrahvNr><kuvatavNr>§ %[1]s.</kuvatavNr><paragrahvPealkiri>Pealkiri %[1]s</paragrahvPealkiri>"+
		"<loige><loigeNr>1</loigeNr><kuvatavNr>(1)</kuvatavNr><sisuTekst><tavatekst>%[2]s</tavatekst></sisuTekst></loige></paragrahv>", number, text)
}

func (e edition) xml() string {
	end := ""
	if e.to != "" {
		end = "<kehtivuseLopp>" + e.to + "</kehtivuseLopp>"
	}
	return fmt.Sprintf("<oigusakt><metaandmed><valjaandja>Riigikogu</valjaandja><dokumentLiik>seadus</dokumentLiik><lyhend>%s</lyhend>"+
		"<kehtivus><kehtivuseAlgus>%s</kehtivuseAlgus>%s</kehtivus></metaandmed><aktinimi><nimi><pealkiri>Seadus %d</pealkiri></nimi></aktinimi><sisu>%s</sisu></oigusakt>",
		e.short, e.from, end, e.group, e.body)
}

// fakeService answers like Riigi Teataja.
type fakeService struct {
	editions []edition
	requests []string
	// pages can change one page of the list, for example to repeat an entry.
	pages func(entries []edition, page, size int) []edition
}

func (s *fakeService) fetch(_ context.Context, rawURL string) ([]byte, error) {
	s.requests = append(s.requests, rawURL)
	address, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	query := address.Query()
	switch {
	case strings.HasSuffix(address.Path, "/otsi"):
		var found []edition
		for _, e := range s.editions {
			if on := query.Get("kehtiv"); on == "" || (e.from != "" && e.from <= on && (e.to == "" || on <= e.to)) {
				found = append(found, e)
			}
		}
		number, _ := strconv.Atoi(query.Get("leht"))
		size, _ := strconv.Atoi(query.Get("limiit"))
		page := found[min((number-1)*size, len(found)):min(number*size, len(found))]
		if s.pages != nil {
			page = s.pages(found, number, size)
		}
		acts := []map[string]any{}
		for _, e := range page {
			acts = append(acts, map[string]any{"globaalID": e.id, "terviktekstID": e.group, "lyhend": e.short, "muudetud": 1700000000000,
				"kehtivus": map[string]any{"algus": e.from, "lopp": e.to}})
		}
		return json.Marshal(map[string]any{"aktid": acts, "metaandmed": map[string]any{"kokku": len(found)}})
	case strings.HasSuffix(address.Path, "/koikLiigitused"):
		return []byte(`[{"nimi":"Haldusõigus","globaalneKood":"SÜSTJAOT¤1","alamad":[]}]`), nil
	}
	for _, e := range s.editions {
		switch {
		case strings.HasSuffix(address.Path, fmt.Sprintf("/akt/%d/xml", e.id)):
			return []byte(e.xml()), nil
		case strings.HasSuffix(address.Path, fmt.Sprintf("/akt/%d", e.id)):
			return fmt.Appendf(nil, `{"grupiId":%d,"liigitused":["SÜSTJAOT¤1"],"tolkeSeosId":0,"aktiParameetrid":{}}`, e.group), nil
		}
	}
	return nil, &StatusError{Code: 404}
}

func testReader(t *testing.T, service *fakeService) Reader {
	t.Helper()
	client := NewClient(service.fetch)
	client.retryDelay = time.Microsecond
	reader, err := NewReader(TypeLaw, client)
	if err != nil {
		t.Fatal(err)
	}
	return reader
}

func sourceIDs(items []Item) []string {
	var ids []string
	for _, item := range items {
		ids = append(ids, item.SourceID)
	}
	return ids
}

func testService() *fakeService {
	one := section("1", "Esimene.")
	return &fakeService{editions: []edition{
		{id: 100, group: 1, short: "AS", from: "2020-01-01", to: "2024-12-31", body: one},
		{id: 101, group: 1, short: "AS", from: "2025-01-01", to: "2026-12-31", body: one + section("2", "Vana.") + section("3", "Kaob.")},
		{id: 102, group: 1, short: "AS", from: "2027-01-01", body: one + section("2", "Uus.")},
		{id: 103, group: 1, short: "AS", from: "2028-01-01", body: one + section("2", "Uus.") + section("4", "Lisatud.")},
		{id: 104, group: 1, short: "AS", body: one + section("2", "Vana.") + section("3", "Muudetud.")}, // starts with an event
		{id: 200, group: 2, short: "BS", from: "2027-06-01", body: one},                                 // new act
		{id: 300, group: 3, short: "CS", from: "2020-01-01", body: one},
	}}
}

func TestListUpcoming(t *testing.T) {
	for _, test := range []struct {
		options ListOptions
		want    []string
	}{
		{ListOptions{Upcoming: UpcomingNone}, []string{"act:1", "act:3"}},
		{ListOptions{Upcoming: UpcomingFull}, []string{"act:1", "act:3", "edition:102", "edition:103", "edition:104", "edition:200"}},
		{ListOptions{Upcoming: UpcomingChanges, Only: []string{"as"}}, []string{"act:1", "edition:102", "edition:103", "edition:104"}},
		{ListOptions{Upcoming: UpcomingNone, Only: []string{"3"}}, []string{"act:3"}},
		// The laws 4 and 5 have no abbreviation. The rule does not apply to "Only".
		{ListOptions{Upcoming: UpcomingChanges, LawsWithAbbreviation: true}, []string{"act:1", "act:3", "edition:102", "edition:103", "edition:104", "edition:200"}},
		{ListOptions{Upcoming: UpcomingNone, LawsWithAbbreviation: true, Only: []string{"4"}}, []string{"act:4"}},
	} {
		service := testService()
		if test.options.LawsWithAbbreviation {
			service.editions = append(service.editions, edition{id: 400, group: 4, from: "2020-01-01"}, edition{id: 500, group: 5, from: "2027-03-01"})
		}
		items, err := testReader(t, service).List(t.Context(), today, test.options)
		if err != nil {
			t.Fatal(err)
		}
		if got := sourceIDs(items); !slices.Equal(got, test.want) {
			t.Errorf("%+v: got %v, want %v", test.options, got, test.want)
		}
	}
}

// On its start date, an upcoming edition replaces the text of the act.
func TestUpcomingEditionBecomesCurrent(t *testing.T) {
	reader := testReader(t, testService())
	items, err := reader.List(t.Context(), "2027-01-01", ListOptions{Upcoming: UpcomingChanges, Only: []string{"AS"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := sourceIDs(items); !slices.Equal(got, []string{"act:1", "edition:103", "edition:104"}) {
		t.Fatalf("got %v", got)
	}
	document, err := reader.Read(t.Context(), items[0], "2027-01-01")
	if err != nil {
		t.Fatal(err)
	}
	if document.Metadata["rt_id"] != "102" || document.Metadata["edition"] != "current" || !strings.Contains(document.Text, "Uus.") {
		t.Errorf("got %v\n%s", document.Metadata, document.Text)
	}
}

func TestReadOnlyChanges(t *testing.T) {
	reader := testReader(t, testService())
	items, err := reader.List(t.Context(), today, ListOptions{Upcoming: UpcomingChanges})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"act:1": "=====\nAS § 1 lg 1 | Pealkiri 1 | Esimene.\n=====\nAS § 2 lg 1 | Pealkiri 2 | Vana.\n=====\nAS § 3 lg 1 | Pealkiri 3 | Kaob.\n",
		"edition:102": "=====\nAS § 2 lg 1 | [Kehtib alates 01.01.2027] | Pealkiri 2 | Uus.\n" +
			"=====\nAS § 3 | [Kehtib alates 01.01.2027] | Pealkiri 3 | [Märkus: selles redaktsioonis seda sätet ei ole]\n",
		"edition:103": "=====\nAS § 4 lg 1 | [Kehtib alates 01.01.2028] | Pealkiri 4 | Lisatud.\n", // compared with 102
		"edition:104": "=====\nAS § 3 lg 1 | [Ei kehti veel] | Pealkiri 3 | Muudetud.\n",           // compared with the edition in force
		"edition:200": "=====\nBS § 1 lg 1 | [Kehtib alates 01.06.2027] | Pealkiri 1 | Esimene.\n", // a new act has its full text
	}
	for _, item := range items {
		text, ok := want[item.SourceID]
		if !ok {
			continue
		}
		document, err := reader.Read(t.Context(), item, today)
		if err != nil {
			t.Fatal(err)
		}
		if document.Text != text {
			t.Errorf("%s: got\n%s\nwant\n%s", item.SourceID, document.Text, text)
		}
		_, changes := document.Metadata["changes_only"]
		if want := item.previous != 0; changes != want {
			t.Errorf("%s: changes_only = %v, want %v", item.SourceID, changes, want)
		}
	}
}

// The service repeats some entries of a long list and leaves out others.
func TestListIsReadAgainUntilComplete(t *testing.T) {
	service := &fakeService{}
	for i := range int64(600) {
		service.editions = append(service.editions, edition{id: 1000 + i, group: i, from: "2020-01-01"})
	}
	normal := func(entries []edition, page, size int) []edition {
		return slices.Clone(entries[min((page-1)*size, len(entries)):min(page*size, len(entries))])
	}
	service.pages = func(entries []edition, page, size int) []edition {
		out := normal(entries, page, size)
		if size == maxPageSize && page == 2 {
			out[0] = entries[0] // hides entry 500
		}
		return out
	}
	items, err := testReader(t, service).List(t.Context(), today, ListOptions{Upcoming: UpcomingNone})
	if err != nil || len(items) != 600 {
		t.Fatalf("got %d items, error %v", len(items), err)
	}

	service.pages = func(entries []edition, page, size int) []edition {
		return slices.DeleteFunc(normal(entries, page, size), func(e edition) bool { return e.id == 1500 })
	}
	if _, err := testReader(t, service).List(t.Context(), today, ListOptions{Upcoming: UpcomingNone}); err == nil || !strings.Contains(err.Error(), "599 of 600") {
		t.Errorf("an incomplete list must be an error, got %v", err)
	}
}

func TestCourtDecisionsAreBlocked(t *testing.T) {
	if _, err := NewReader(TypeCourtDecision, NewClient(nil)); !errors.Is(err, ErrTypeBlocked) {
		t.Errorf("got %v", err)
	}
	if _, err := NewReader("x", NewClient(nil)); err == nil || errors.Is(err, ErrTypeBlocked) {
		t.Errorf("got %v", err)
	}
}

func TestClientRetries(t *testing.T) {
	for code, want := range map[int]int{404: 1, 429: 3, 503: 3} {
		attempts := 0
		client := NewClient(func(context.Context, string) ([]byte, error) {
			attempts++
			return nil, &StatusError{Code: code}
		})
		client.retryDelay = time.Microsecond
		if _, err := client.actXML(t.Context(), 1); err == nil || attempts != want {
			t.Errorf("HTTP %d: %d attempts, want %d (error %v)", code, attempts, want, err)
		}
	}
}

// The fixture has the special cases of real files, with invented text.
func TestParseAndRenderFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/act.xml")
	if err != nil {
		t.Fatal(err)
	}
	result, err := parseAct(data, "123", "999", today)
	if err != nil {
		t.Fatal(err)
	}
	text, err := result.render()
	if err != nil {
		t.Fatal(err)
	}
	const want = "=====\nNäS | Esimene rida teine rida.\n" +
		"=====\nNäS § 1 | 1. peatükk ÜLDSÄTTED | Nummerdamata esimene.\nNäS § 1 | 1. peatükk ÜLDSÄTTED | Nummerdamata teine.\n" +
		"=====\nNäS § 6¹ lg 1² | 1. peatükk ÜLDSÄTTED | Pädevus | " +
		"Korra § 4³ alusel kehtestab Vabariigi Valitsus määrusega: 1) esimene punkt; 2) punkt ilma id-ta.\n"
	if text != want {
		t.Errorf("got\n%s", text)
	}
	metadata := result.metadata()
	for name, want := range map[string]any{"title": "Näidisseadus", "rt_id": "123", "group_id": "999", "valid_from": "2026-03-01", "edition": "current"} {
		if metadata[name] != want {
			t.Errorf("%s = %v, want %v", name, metadata[name], want)
		}
	}
}

// Orders and decisions have points in place of sections.
func TestOrderWithPoints(t *testing.T) {
	const body = "<preambul><tavatekst>Seaduse alusel:</tavatekst></preambul>" +
		"<punkt><punktNr>1</punktNr><sisuTekst><tavatekst>Anda luba.</tavatekst></sisuTekst></punkt>" +
		"<punkt><punktNr>2</punktNr><sisuTekst><tavatekst>Teha:</tavatekst></sisuTekst>" +
		"<alampunkt><alampunktNr>2.1</alampunktNr><sisuTekst><tavatekst>esimene;</tavatekst></sisuTekst></alampunkt></punkt>"
	result, err := parseAct([]byte(edition{short: "K", from: "2020-01-01", body: body}.xml()), "1", "1", today)
	if err != nil {
		t.Fatal(err)
	}
	text, err := result.render()
	if want := "=====\nK | Seaduse alusel:\n=====\nK p 1 | Anda luba.\n=====\nK p 2 | Teha:\nK p 2.1 | esimene;\n"; err != nil || text != want {
		t.Errorf("got\n%s\nerror %v", text, err)
	}
	if _, err := parseAct([]byte(edition{from: "2020-01-01", body: "<uus>Tekst</uus>"}.xml()), "1", "1", today); err == nil {
		t.Error("an unknown element with text must be an error")
	}
}

func TestSuperscriptIsNotLost(t *testing.T) {
	if got := raised("1"); got != "¹" {
		t.Errorf("got %q", got)
	}
}

func TestTextWithSectionMarkIsAnError(t *testing.T) {
	service := &fakeService{editions: []edition{{id: 1, group: 1, from: "2020-01-01", body: section("1", "a ===== b")}}}
	reader := testReader(t, service)
	items, err := reader.List(t.Context(), today, ListOptions{Upcoming: UpcomingNone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Read(t.Context(), items[0], today); err == nil {
		t.Error("want an error")
	}
}
