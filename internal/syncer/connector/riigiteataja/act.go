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
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// defaultStart is the start date of 233 of the 1,003 laws, mostly from the 1990s.
// It is a default of the service, not the date when the act came into force.
const defaultStart = "2002-06-01"

// Unit states on the status date of the act.
const (
	statusPresent  = "present"
	statusFuture   = "future"   // a note gives a later start date
	statusEnded    = "ended"    // a note gives an end date that is in the past
	statusRepealed = "repealed" //
	statusOmitted  = "omitted"  // only "[Käesolevast tekstist välja jäetud.]"
	statusEmpty    = "empty"    // no text and no note that tells why
)

// Unit kinds.
const (
	kindSection    = "section"    // paragrahv, §
	kindSubsection = "subsection" // lõige, lg
	kindPoint      = "point"      // alampunkt, p
	kindText       = "text"       // text without a provision number
)

// amendment is one amendment note (muutmismarge).
type amendment struct {
	note        string
	effective   string
	publication string
}

// unit is the smallest citable part of an act.
type unit struct {
	kind       string
	number     string // as printed, e.g. "6¹". Empty if the source prints no number
	citation   string // printed numbers only, e.g. "KarS § 121 lg 2 p 1"
	heading    string
	path       []string // headings above the section
	text       string   // without the text of the child units
	status     string
	startsOn   string // only with statusFuture
	endsOn     string // last day
	startEvent string // the note, if the start is an event and not a date
	courtNotes []string
	amendments []amendment
	parent     *unit
	children   []*unit
}

// act is one edition (redaktsioon) of an act. Dates are ISO dates, and an empty
// value means that the source does not give one.
type act struct {
	id             string
	groupID        string
	title          string
	abbreviation   string
	kind           string
	issuer         string
	validFrom      string
	validFromExact bool
	validTo        string
	checkedOn      string
	upcoming       bool
	adoptedOn      string
	firstInForceOn string
	publication    string
	publishedOn    string
	lastAmendedOn  string
	lastAmendedBy  []string
	fieldsOfLaw    []string
	eurovoc        []string
	keywords       []string
	euActs         []string
	translationID  string
	units          []*unit // in document order
}

// label is the first part of each citation.
func (a *act) label() string { return cmp.Or(a.abbreviation, a.title) }

func (a *act) url() string { return site + "/akt/" + a.id }

var divisions = map[string]string{ // division element -> its heading element
	"osa":       "osaPealkiri",
	"peatykk":   "peatykkPealkiri",
	"jagu":      "jaguPealkiri",
	"jaotis":    "jaotisPealkiri",
	"alljaotis": "alljaotisPealkiri",
}

var unitElements = map[string]struct{ kind, number, prefix string }{
	"paragrahv": {kindSection, "paragrahvNr", "§"},
	"loige":     {kindSubsection, "loigeNr", "lg"},
	"alampunkt": {kindPoint, "alampunktNr", "p"},
	"punkt":     {kindSection, "punktNr", "p"}, // orders and decisions have points in place of sections
}

// otherElements can be in a division or a unit, and the parser reads them in another
// place or does not need them.
var otherElements = regexp.MustCompile(`^(sisuTekst|preambul|kuvatavNr|muutmismarge|normtehnmarkus|\w+Nr|\w+Pealkiri)$`)

var (
	repealNoteRE = regexp.MustCompile(`(?i)^[^\p{L}\p{N}_]*(kehtetu|välja jäetud)`)
	omittedRE    = regexp.MustCompile(`(?i)^\[\s*(käesolevast tekstist välja jäetud|kehtetu)\s*\.?\s*\]\.?$`)
)

type actParser struct {
	act      *act
	statusOn string // the unit states are for this date
	unknown  string // an element with text that the parser does not know
}

// parseAct reads the XML of one act edition. The IDs come from the act list,
// because some files have an internal UUID or a group ID that the service does
// not know. checkedOn is the date of the act list.
func parseAct(data []byte, id, groupID, checkedOn string) (*act, error) {
	root, err := parseXML(data)
	if err != nil {
		return nil, err
	}
	// A wrong address returns an HTML page with status 200, so check the content.
	if root.name != "oigusakt" {
		return nil, fmt.Errorf("the root element is <%s>, not <oigusakt>", root.name)
	}
	meta := currentMetadata(root)
	validity, adoption, edition := meta.child("kehtivus"), meta.child("vastuvoetud"), meta.child("avaldamismarge")
	amendments := amendmentsOf(root)
	var notes []string
	root.descendants(func(n *node) {
		if n.name == "normtehnmarkusTekst" {
			notes = append(notes, clean(n.allText()))
		}
	})

	result := &act{
		id:             id,
		groupID:        groupID,
		title:          oneLine(clean(root.child("aktinimi").child("nimi").child("pealkiri").allText())),
		abbreviation:   meta.value("lyhend"),
		kind:           meta.value("dokumentLiik"),
		issuer:         meta.value("valjaandja"),
		validFrom:      validity.date("kehtivuseAlgus"),
		validTo:        validity.date("kehtivuseLopp"),
		checkedOn:      checkedOn,
		adoptedOn:      adoption.date("aktikuupaev"),
		firstInForceOn: adoption.date("joustumine"),
		publication:    publicationOf(edition),
		publishedOn:    edition.date("avaldamineKuupaev"),
		euActs:         euActs(notes),
	}
	if result.title == "" {
		return nil, errors.New("the act has no title")
	}
	result.validFromExact = result.validFrom != defaultStart || result.firstInForceOn == result.validFrom
	if result.validFrom != "" {
		result.upcoming = result.validFrom > checkedOn
	} else {
		result.upcoming = result.validTo == ""
	}
	for _, keyword := range meta.all("marksona") {
		if text := clean(keyword.allText()); text != "" {
			result.keywords = append(result.keywords, text)
		}
	}
	// Provisions that start together with an upcoming edition are in force in it.
	parser := &actParser{act: result, statusOn: max(checkedOn, result.validFrom)}
	for _, note := range amendments {
		if note.effective != "" && note.effective <= parser.statusOn {
			result.lastAmendedOn = max(result.lastAmendedOn, note.effective)
		}
	}
	for _, note := range amendments {
		if note.effective != "" && note.effective == result.lastAmendedOn && note.publication != "" {
			result.lastAmendedBy = append(result.lastAmendedBy, note.publication)
		}
	}
	result.lastAmendedBy = unique(result.lastAmendedBy)
	for _, content := range root.all("sisu") {
		parser.walk(content, nil)
	}
	if parser.unknown != "" {
		// An error is better than a document that has lost a part of its text.
		return nil, fmt.Errorf("unknown element <%s> with text", parser.unknown)
	}
	parser.setDates()
	return result, nil
}

func (p *actParser) walk(element *node, path []string) {
	for _, child := range element.children {
		if heading, ok := divisions[child.name]; ok {
			label := trim(clean(child.child("kuvatavNr").allText()) + " " + clean(child.child(heading).allText()))
			p.walk(child, append(slices.Clip(path), label))
			continue
		}
		if _, ok := unitElements[child.name]; ok {
			p.unit(child, path, nil)
			continue
		}
		if child.name == "sisuTekst" || child.name == "preambul" {
			if text := child.ownText(); text != "" {
				p.add(child, &unit{kind: kindText, citation: p.act.label(), path: path, text: text})
			}
			continue
		}
		p.checkKnown(child)
	}
}

func (p *actParser) checkKnown(element *node) {
	if !otherElements.MatchString(element.name) && trim(element.allText()) != "" {
		p.unknown = element.name
	}
}

func (p *actParser) unit(element *node, path []string, parent *unit) {
	spec := unitElements[element.name]
	number := element.child(spec.number)
	current := &unit{kind: spec.kind, citation: p.act.label(), path: path, parent: parent}
	if parent != nil {
		current.citation = parent.citation
		parent.children = append(parent.children, current)
	}
	if number != nil && trim(number.text) != "" {
		current.number = trim(number.text) + raised(number.attrs["ylaIndeks"])
		if element.name == "alampunkt" && parent != nil && strings.HasPrefix(current.number, parent.number+".") {
			current.citation = strings.TrimSuffix(current.citation, " "+parent.number) // point 2.1 of point 2
			current.citation += " " + current.number
		} else {
			current.citation += " " + spec.prefix + " " + current.number
		}
	}
	var texts []string
	for _, content := range element.all("sisuTekst") {
		if text := content.ownText(); text != "" {
			texts = append(texts, text)
		}
	}
	current.text = strings.Join(texts, "\n")
	current.heading = clean(element.child("paragrahvPealkiri").allText())
	p.add(element, current)
	for _, child := range element.children {
		if _, ok := unitElements[child.name]; ok {
			p.unit(child, path, current)
		} else {
			p.checkKnown(child)
		}
	}
	switch {
	case number != nil && number.attrs["kehtiv"] == "0":
		current.status = statusRepealed
	case current.text == "" && len(current.children) == 0:
		current.status = statusEmpty
		if slices.ContainsFunc(current.amendments, func(a amendment) bool { return repealNoteRE.MatchString(a.note) }) {
			current.status = statusRepealed
		}
	case omittedRE.MatchString(current.text):
		current.status = statusOmitted
	}
}

func (p *actParser) add(element *node, current *unit) {
	current.status = statusPresent
	current.amendments = amendmentsOf(element)
	for _, content := range element.all("sisuTekst") {
		current.amendments = append(current.amendments, amendmentsOf(content)...)
	}
	for _, note := range current.amendments {
		if namesCourt(note.note) {
			current.courtNotes = append(current.courtNotes, note.note)
		}
	}
	p.act.units = append(p.act.units, current)
}

// setDates reads the dates of the units from their notes. The specification of
// Riigi Teataja has no validity date for a single provision.
func (p *actParser) setDates() {
	for _, current := range p.act.units {
		firstStart := ""
		for _, note := range current.amendments {
			target, scope := current, cmp.Or(endScope(note.note), current.kind)
			for target.kind != scope && target.parent != nil {
				target = target.parent
			}
			target.endsOn = cmp.Or(endDate(note.note), target.endsOn)
			if note.effective != "" && (firstStart == "" || note.effective < firstStart) {
				firstStart = note.effective
			}
			if current.startEvent == "" && note.effective == "" {
				current.startEvent = note.note
			}
		}
		if firstStart > p.statusOn {
			current.startsOn = firstStart
		}
	}
	// A parent comes before its children. Its dates are also limits for the children.
	for _, current := range p.act.units {
		if parent := current.parent; parent != nil {
			current.startsOn = max(current.startsOn, parent.startsOn)
			if parent.endsOn != "" && (current.endsOn == "" || parent.endsOn < current.endsOn) {
				current.endsOn = parent.endsOn
			}
			current.startEvent = cmp.Or(current.startEvent, parent.startEvent)
		}
		switch {
		case current.status == statusRepealed:
			current.startsOn, current.endsOn, current.startEvent = "", "", ""
		case current.endsOn != "" && current.endsOn < p.statusOn:
			current.status = statusEnded
			current.startEvent = ""
		case current.startsOn != "":
			current.status = statusFuture
		}
	}
}

// currentMetadata returns the current metadata. A file with more than one
// <metaandmed> also has old versions. An old one only gives an element that the
// newest one does not have.
func currentMetadata(root *node) *node {
	blocks := root.all("metaandmed")
	slices.Reverse(blocks) // the last block wins if the version is the same or missing
	version := func(block *node) int {
		number, _ := strconv.Atoi(block.value("metaandmedVersioon"))
		return number
	}
	slices.SortStableFunc(blocks, func(a, b *node) int { return cmp.Compare(version(b), version(a)) })
	current := &node{name: "metaandmed"}
	seen := map[string]bool{}
	for _, block := range blocks {
		for _, element := range block.children {
			if !seen[element.name] {
				current.children = append(current.children, element)
			}
		}
		for _, element := range block.children {
			seen[element.name] = true
		}
	}
	return current
}

func amendmentsOf(element *node) []amendment {
	var found []amendment
	for _, mark := range element.all("muutmismarge") {
		var note strings.Builder
		for _, part := range mark.all("tavatekst") {
			note.WriteString(part.allText())
		}
		found = append(found, amendment{
			note:        clean(note.String()),
			effective:   mark.date("joustumine"),
			publication: publicationOf(mark.child("avaldamismarge")),
		})
	}
	return found
}

// publicationOf returns the reference in the form that Riigi Teataja uses, or ""
// if a part is missing.
func publicationOf(mark *node) string {
	part, day := mark.value("RTosa"), mark.date("avaldamineKuupaev")
	issue, article := mark.value("RTnr"), mark.value("RTartikkel")
	year := cmp.Or(mark.value("RTaasta"), day)
	if len(year) > 4 {
		year = year[:4]
	}
	switch {
	case part == "" || article == "":
		return ""
	case issue != "" && year != "":
		return fmt.Sprintf("%s %s, %s, %s", part, year, issue, article)
	case issue == "" && len(day) == 10:
		return fmt.Sprintf("%s, %s.%s.%s, %s", part, day[8:], day[5:7], day[:4], article)
	}
	return ""
}

func unique(values []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}
