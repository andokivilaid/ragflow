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
	"cmp"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// sectionMark comes before each section. EstonianLawChunker makes the
	// parent chunk (given to the language model) from the section, and one child chunk
	// (used for search) from each line.
	sectionMark = "====="
	// maxLine is the maximum number of characters in a line. The embedding model reads
	// 8,192 tokens, and Estonian legal text has about 3 characters per token.
	maxLine = 6000
	// noEnd is the end date for filters. A filter does not find a document with an
	// empty field, so valid_to_filter always has a value.
	noEnd = "9999-12-31"
)

// render returns the text of the act: one block for each section (§) and one line
// for each subsection (lõige). Each line has its own citation and headings:
//
//	=====
//	LKindlS § 53 lg 1 | 3. jagu Tagasinõuded | Tagasinõue ... vastu | Kindlustusandjal on ...
//	LKindlS § 53 lg 2 | 3. jagu Tagasinõuded | Tagasinõue ... vastu | Kindlustusandjal on ...
func (a *act) render() (string, error) {
	blocks, err := a.blocks()
	if err != nil {
		return "", err
	}
	var out strings.Builder
	for _, current := range blocks {
		out.WriteString(sectionMark + "\n" + a.markUpcoming(current.text) + "\n")
	}
	return out.String(), nil
}

// markUpcoming adds the start date to each line of an upcoming edition. An agent sees
// the text of a chunk, but not always the metadata of its document.
func (a *act) markUpcoming(text string) string {
	if !a.upcoming {
		return text
	}
	mark := "[Ei kehti veel]"
	if a.validFrom != "" {
		mark = "[Kehtib alates " + estonianDate(a.validFrom) + "]"
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		citation, rest, _ := strings.Cut(line, " | ")
		lines[i] = citation + " | " + mark + " | " + rest
	}
	return strings.Join(lines, "\n")
}

// estonianDate changes YYYY-MM-DD to DD.MM.YYYY.
func estonianDate(date string) string {
	return date[8:] + "." + date[5:7] + "." + date[:4]
}

// renderChanges returns only the sections that are not the same in the previous
// edition. A section that the act does not have any more gets one line that says so.
func (a *act) renderChanges(previous *act) (string, error) {
	blocks, err := a.blocks()
	if err != nil {
		return "", err
	}
	before, err := previous.blocks()
	if err != nil {
		return "", err
	}
	old, present := map[string]bool{}, map[string]bool{}
	for _, section := range before {
		old[section.text] = true
	}
	var out strings.Builder
	for _, section := range blocks {
		present[section.citation] = true
		if !old[section.text] {
			out.WriteString(sectionMark + "\n" + a.markUpcoming(section.text) + "\n")
		}
	}
	for _, section := range before {
		if present[section.citation] {
			continue
		}
		present[section.citation] = true
		out.WriteString(sectionMark + "\n" + a.markUpcoming(section.title+" | [Märkus: selles redaktsioonis seda sätet ei ole]") + "\n")
	}
	return out.String(), nil
}

// block is the text of one section: one line for each subsection.
type block struct {
	citation string
	title    string // citation and headings
	text     string
}

func (a *act) blocks() ([]block, error) {
	var out []block
	for _, section := range a.units {
		if section.parent != nil {
			continue
		}
		lines := sectionLines(section)
		if len(lines) == 0 {
			continue
		}
		text := strings.Join(lines, "\n")
		if strings.Contains(text, sectionMark) {
			return nil, fmt.Errorf("the text of %s contains the section mark %q", section.citation, sectionMark)
		}
		out = append(out, block{citation: section.citation, title: linePrefix(section, section), text: text})
	}
	return out, nil
}

// linePrefix returns the citation of a unit with the headings of its section.
func linePrefix(section, current *unit) string {
	prefix := []string{oneLine(current.citation)}
	context := []string{section.heading}
	if count := len(section.path); count > 0 {
		context = []string{section.path[count-1], section.heading}
	}
	for _, part := range context {
		if part = oneLine(part); part != "" {
			prefix = append(prefix, part)
		}
	}
	return strings.Join(prefix, " | ")
}

func sectionLines(section *unit) []string {
	var lines []string
	for _, current := range append([]*unit{section}, section.children...) {
		var points []*unit
		if current != section {
			for _, point := range current.children {
				if point.status == statusPresent {
					points = append(points, point)
				}
			}
		}
		var parts []string
		addPart := func(text string) {
			if text != "" {
				parts = append(parts, text)
			}
		}
		if current.status == statusPresent {
			addPart(oneLine(current.text))
		}
		for _, point := range points {
			addPart(pointText(point))
		}
		if len(parts) == 0 {
			continue
		}
		parts = append(parts, remarks(current, nil)...)
		for _, point := range points {
			parts = append(parts, remarks(point, current)...)
		}
		lines = append(lines, pack(linePrefix(section, current), parts)...)
	}
	return lines
}

func pointText(point *unit) string {
	if point.number == "" {
		return oneLine(point.text)
	}
	return point.number + ") " + oneLine(point.text)
}

// remarks returns what a reader must know about the validity of a unit that is in force.
func remarks(current, parent *unit) []string {
	label := "Märkus"
	if parent != nil && current.number != "" {
		label = fmt.Sprintf("Märkus punkti %s kohta", current.number)
	}
	var notes []string
	if end := current.endsOn; end != "" && (parent == nil || parent.endsOn != end) {
		notes = append(notes, "kehtib kuni "+estonianDate(end))
	}
	if current.startEvent != "" && (parent == nil || parent.startEvent == "") {
		notes = append(notes, strings.Trim(current.startEvent, " -,;"))
	}
	for _, note := range current.courtNotes {
		notes = append(notes, strings.Trim(note, " -–,;"))
	}
	for i, note := range notes {
		notes[i] = fmt.Sprintf("[%s: %s]", label, oneLine(note))
	}
	return notes
}

// pack joins the parts into one line. If the line is too long, it starts a new
// line with the same prefix.
func pack(prefix string, parts []string) []string {
	var lines []string
	line, length := "", 0
	flush := func() {
		if line != "" {
			lines = append(lines, prefix+" | "+line)
			line, length = "", 0
		}
	}
	prefixLength := utf8.RuneCountInString(prefix)
	for _, text := range parts {
		for _, part := range splitLong(text) {
			partLength := utf8.RuneCountInString(part)
			if prefixLength+length+partLength > maxLine {
				flush()
			}
			if line != "" {
				line += " "
				length++
			}
			line += part
			length += partLength
		}
	}
	flush()
	return lines
}

// splitLong divides a text that is too long at a sentence end, or at a space if there is none.
func splitLong(text string) []string {
	var pieces []string
	for utf8.RuneCountInString(text) > maxLine {
		head := string([]rune(text)[:maxLine])
		cut := max(strings.LastIndex(head, ". "), strings.LastIndex(head, "; "))
		if cut <= 0 {
			cut = strings.LastIndex(head, " ")
		}
		if cut <= 0 {
			break
		}
		pieces = append(pieces, trim(text[:cut+1]))
		text = trim(text[cut+1:])
	}
	return append(pieces, text)
}

var fileNameRE = regexp.MustCompile(`[\\/:*?"<>|\s\p{Z}]+`)

// name returns the document name. RAGFlow mixes the name into each embedding, so
// it is the title of the act.
func (a *act) name() string {
	title := []rune(trim(fileNameRE.ReplaceAllString(a.title, " ")))
	if len(title) > 80 {
		title = title[:80]
	}
	return fmt.Sprintf("%s (%s)", trim(string(title)), a.id)
}

// metadata returns the document metadata for filters. A field without a value is
// left out. RAGFlow keeps metadata for a document, not for a single section.
func (a *act) metadata() map[string]any {
	validFrom := a.validFrom
	if !a.validFromExact {
		validFrom = ""
	}
	edition := "current"
	if a.upcoming {
		edition = "upcoming"
	}
	fields := map[string]any{}
	for key, value := range map[string]string{
		"title":             a.title,
		"abbreviation":      a.abbreviation,
		"rt_id":             a.id,
		"group_id":          a.groupID,
		"act_type":          a.kind,
		"edition":           edition,
		"issuer":            a.issuer,
		"url":               a.url(),
		"valid_from":        validFrom,
		"valid_to":          a.validTo,
		"valid_to_filter":   cmp.Or(a.validTo, noEnd),
		"checked_on":        a.checkedOn,
		"adopted_on":        a.adoptedOn,
		"first_in_force_on": a.firstInForceOn,
		"publication":       a.publication,
		"published_on":      a.publishedOn,
		"last_amended_on":   a.lastAmendedOn,
		"last_amended_by":   strings.Join(a.lastAmendedBy, "; "),
		"translation_id":    a.translationID,
	} {
		if value != "" {
			fields[key] = value
		}
	}
	var notInForce, withEndDate, withCourtNote []string
	for _, current := range a.units {
		switch current.status {
		case statusFuture, statusEnded:
			notInForce = append(notInForce, current.citation)
		case statusPresent:
			if current.endsOn != "" {
				withEndDate = append(withEndDate, current.citation+": "+current.endsOn)
			}
			if len(current.courtNotes) > 0 {
				withCourtNote = append(withCourtNote, current.citation)
			}
		}
	}
	for key, values := range map[string][]string{
		"fields_of_law":              a.fieldsOfLaw,
		"eurovoc":                    a.eurovoc,
		"keywords":                   a.keywords,
		"eu_acts":                    a.euActs,
		"provisions_not_in_force":    notInForce,
		"provisions_with_end_date":   withEndDate,
		"provisions_with_court_note": withCourtNote,
	} {
		if len(values) > 0 {
			fields[key] = listValue(values)
		}
	}
	return fields
}

var listSeparatorRE = regexp.MustCompile(`[\s\p{Z}]*[、,，;；|]+`)

// listValue prepares a list. RAGFlow divides each list value at a comma, a
// semicolon or "|", so " /" replaces these.
func listValue(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, listSeparatorRE.ReplaceAllString(value, " /"))
	}
	return unique(out)
}
