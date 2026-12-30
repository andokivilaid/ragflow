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
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// months has the start of the month names, because the endings change:
// "detsembrini", "detsembril".
var months = []string{
	"jaanuar", "veebruar", "märts", "aprill", "mai", "juuni",
	"juuli", "august", "septemb", "oktoob", "novemb", "detsemb",
}

var (
	// Only "kehtib/kehtis kuni": "lõiget 5 kohaldatakse kuni ..." is about another provision.
	endDateRE = regexp.MustCompile(`(?i)kehti[bs] kuni (?:(\d\d?)\.(\d\d?)\.(\d{4})|(\d{4})\. a(?:asta)?\.? (\d\d?)\. (` +
		strings.Join(months, "|") + `))`)
	// "§ 18 kehtib kuni ..." on the last subsection of § 18 is about all of § 18.
	endScopeRE = regexp.MustCompile(`(?i)§ (\S+)(?: lg (\S+))? kehti[bs] kuni`)
	courtRE    = regexp.MustCompile(`(?i)riigikoh(?:us|tu)`)
	// "2009/103/EÜ", or "(EL) 2016/97" and "(EÜ) nr 864/2007". The long names come
	// first, because Go takes the first alternative that matches.
	euActRE = regexp.MustCompile(`\d{2,4}/\d+/` + euBody + `|\(` + euBody + `(?:, ` + euBody + `)*\) (?:nr )?\d+/\d+`)
)

const euBody = `(?:EÜMÜ|Euratom|ESTÜ|EMÜ|EÜ|EL|JSK|JHA)`

// wordBefore tells if a letter, a digit or "_" is directly before a position.
// The \b of Go knows only ASCII letters, so it is wrong next to "Ü".
func wordBefore(text string, position int) bool {
	char, _ := utf8.DecodeLastRuneInString(text[:position])
	return isWord(char)
}

func wordAfter(text string, position int) bool {
	char, _ := utf8.DecodeRuneInString(text[position:])
	return isWord(char)
}

func isWord(char rune) bool {
	return char != utf8.RuneError && (char == '_' || unicode.IsLetter(char) || unicode.IsDigit(char))
}

// endDate returns the last day of validity that an amendment note gives, or "".
func endDate(note string) string {
	for _, match := range endDateRE.FindAllStringSubmatchIndex(note, -1) {
		if wordBefore(note, match[0]) {
			continue
		}
		group := func(number int) string {
			if match[2*number] < 0 {
				return ""
			}
			return note[match[2*number]:match[2*number+1]]
		}
		if group(1) != "" {
			return isoDate(group(3), group(2), group(1))
		}
		month := slices.Index(months, strings.ToLower(group(6))) + 1
		return isoDate(group(4), strconv.Itoa(month), group(5))
	}
	return ""
}

func isoDate(year, month, day string) string {
	return fmt.Sprintf("%s-%02s-%02s", year, month, day)
}

// endScope returns the kind of the unit that ends, if the note names a section or a subsection.
func endScope(note string) string {
	match := endScopeRE.FindStringSubmatch(note)
	switch {
	case match == nil:
		return ""
	case match[2] != "":
		return kindSubsection
	default:
		return kindSection
	}
}

// namesCourt tells if a note names the Supreme Court: void or unconstitutional.
func namesCourt(note string) bool {
	return slices.ContainsFunc(courtRE.FindAllStringIndex(note, -1), func(match []int) bool {
		return !wordAfter(note, match[1])
	})
}

// euActs returns the numbers of the EU acts that the notes name, as printed.
func euActs(notes []string) []string {
	text := collapse(strings.Join(notes, " "))
	var found []string
	for position := 0; position < len(text); {
		match := euActRE.FindStringIndex(text[position:])
		if match == nil {
			break
		}
		start, end := position+match[0], position+match[1]
		// The form in brackets has its own limits.
		if text[start] != '(' && (wordBefore(text, start) || wordAfter(text, end)) {
			position = start + 1
			continue
		}
		found = append(found, text[start:end])
		position = end
	}
	return unique(found)
}

// localDate returns the date in Estonia. The JSON of the service gives midnight in
// Estonia as UTC, thus the evening before. The hour is 21 or 22, and it is 21 also
// in the summer of 2001, when Estonia had no summer time. Thus a time zone
// conversion gives a wrong day for some acts, and three hours more is always correct.
func localDate(timestamp string) string {
	moment, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return ""
	}
	return moment.UTC().Add(3 * time.Hour).Format(time.DateOnly)
}

// addPage adds the fields that the XML does not have. An unknown code stays visible as a code.
func (a *act) addPage(page *actPage, names map[string]string) {
	path := func(code string) []string {
		parts := strings.Split(code, "¤")
		var labels []string
		for i := 1; i < len(parts); i++ {
			name, ok := names[strings.Join(parts[:i+1], "¤")]
			if !ok {
				name = parts[i]
			}
			labels = append(labels, name)
		}
		return labels
	}
	for _, code := range slices.Sorted(slices.Values(page.Classes)) {
		labels := path(code)
		switch {
		case strings.HasPrefix(code, "SÜSTJAOT¤"):
			a.fieldsOfLaw = append(a.fieldsOfLaw, strings.Join(labels, " > "))
		case strings.HasPrefix(code, "0¤"):
			a.eurovoc = append(a.eurovoc, labels[len(labels)-1])
		}
	}
	if id := page.TranslationID.String(); id != "0" {
		a.translationID = id
	}
	if a.publishedOn == "" { // some old files have only the year and the number of the issue
		a.publishedOn = localDate(page.Parameters.PublishedOn)
	}
}
