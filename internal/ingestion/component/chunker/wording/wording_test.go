package wording

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// page builds a page of text. A line is "x|text" or, for a row of cells,
// "x|text|x|text". "#" before the text makes it a large bold heading, "*" bold.
// An empty line is a larger gap.
func page(lines ...string) Page {
	p := Page{Width: 893, Height: 1263}
	top := 180.0
	for _, line := range lines {
		if line == "" {
			top += 14
			continue
		}
		cells := strings.Split(line, "|")
		for i := 0; i+1 < len(cells); i += 2 {
			var x float64
			if _, err := fmt.Sscan(cells[i], &x); err != nil {
				panic(err)
			}
			piece := Piece{X0: x, Top: top, Height: 18, Size: 15, Text: cells[i+1]}
			if text, ok := strings.CutPrefix(piece.Text, "#"); ok {
				piece.Text, piece.Bold, piece.Size, piece.Height = text, true, 20, 24
			} else if text, ok := strings.CutPrefix(piece.Text, "*"); ok {
				piece.Text, piece.Bold = text, true
			}
			piece.X1 = x + float64(length(piece.Text))*7.2
			p.Pieces = append(p.Pieces, piece)
		}
		top += 21
	}
	return p
}

func chunksOf(options Options, pages ...Page) []Chunk {
	return Chunks(Parse(ReadPages(pages)), "doc", options)
}

func find(t *testing.T, chunks []Chunk, id string) Chunk {
	t.Helper()
	for _, chunk := range chunks {
		if chunk.ID == id {
			return chunk
		}
	}
	var ids []string
	for _, chunk := range chunks {
		ids = append(ids, chunk.ID)
	}
	t.Fatalf("no chunk %q in %q", id, ids)
	return Chunk{}
}

var exclusions = page(
	"90|#1 Kindlustusese",
	"90|1.1|150|Kindlustusese on poliisil märgitud paat.",
	"90|1.2|150|Paadi mootor on kindlustatud koos paadiga.",
	"",
	"90|#2 Välistused",
	"90|2.1|150|Kindlustusandja ei hüvita kahju, mille põhjus on:",
	"150|2.1.1|210|jää sadamas;",
	"150|2.1.2|210|võistlus või treening võistluseks.",
	"90|2.2|150|Kindlustusandja ei hüvita paadi kulumist.",
)

func TestChunkTextHasHeadingAndLeadIn(t *testing.T) {
	record := Record{Title: "Paadikindlustuse tingimused", Insurer: "Näidis", ValidFrom: "2025-01-16", Language: "et"}
	chunks := chunksOf(DefaultOptions(), exclusions)
	chunk := find(t, chunks, "doc#2.1.2")
	want := "Näidis: Paadikindlustuse tingimused, alates 2025-01-16 > 2 Välistused\n\n" +
		"2.1 Kindlustusandja ei hüvita kahju, mille põhjus on:\n\n" +
		"2.1.2 võistlus või treening võistluseks."
	if got := ChunkText(chunk, record); got != want {
		t.Errorf("chunk text:\n%s\nwant:\n%s", got, want)
	}
	section := SectionText(*chunk.Section, record)
	for _, text := range []string{"2.1.1 jää sadamas;", "2.2 Kindlustusandja ei hüvita paadi kulumist."} {
		if !strings.Contains(section, text) {
			t.Errorf("the section has no %q:\n%s", text, section)
		}
	}
	if strings.Contains(section, "1.1 Kindlustusese on") {
		t.Errorf("the section has text of another heading:\n%s", section)
	}
}

func TestDateFromEKMLIsMarked(t *testing.T) {
	record := Record{Title: "Paat", ValidFrom: "2025-01-16", Language: "et", FromEKML: true}
	if got, want := ChunkText(Chunk{Body: "x"}, record), "Paat, alates 2025-01-16 (EKML)\n\nx"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLeadInIsNotAChunkOfItsOwn(t *testing.T) {
	var ids []string
	for _, chunk := range chunksOf(DefaultOptions(), exclusions) {
		ids = append(ids, chunk.ID)
	}
	want := []string{"doc#1.1", "doc#1.2", "doc#2.1.1", "doc#2.1.2", "doc#2.2"}
	if !slices.Equal(ids, want) {
		t.Errorf("chunks %q, want %q", ids, want)
	}
}

func TestAreasShowTheClauseOnThePage(t *testing.T) {
	chunk := find(t, chunksOf(DefaultOptions(), exclusions), "doc#1.2")
	if len(chunk.Areas) != 1 {
		t.Fatalf("areas %v, want one", chunk.Areas)
	}
	area := chunk.Areas[0]
	if area.Page != 1 || area.X0 != 90 || area.Top < 210 || area.Bottom > 245 {
		t.Errorf("area %+v is not the third line", area)
	}
}

func TestSuperscriptNumberStaysDifferent(t *testing.T) {
	p := page(
		"90|5.|130|Kindlustusandja hüvitab paadi remondi kulud.",
		"90|6.|130|Kindlustusandja hüvitab paadi pukseerimise.",
		"90|7.|130|Kindlustusandja hüvitab päästetööd.",
	)
	raised := p.Pieces[2]
	raised.Text, raised.X0, raised.X1, raised.Size, raised.Height, raised.Top = "1", 102, 106, 9, 10, raised.Top-3
	p.Pieces[2].Text, p.Pieces[2].X1 = "5", 101
	p.Pieces = slices.Insert(p.Pieces, 3, raised)
	for _, chunk := range chunksOf(DefaultOptions(), p) {
		if chunk.Number == "51" || strings.HasPrefix(chunk.Body, "51 ") {
			t.Errorf("5¹ became 51: %q", chunk.Body)
		}
	}
}

func TestNumberThatStartsAgainGetsItsOwnID(t *testing.T) {
	chunks := chunksOf(DefaultOptions(), page(
		"90|#Osa A",
		"90|1.1|150|Kindlustatud on paat.",
		"90|1.2|150|Kindlustatud on mootor.",
		"90|2.1|150|Kindlustatud ei ole treiler.",
		"",
		"90|#Osa B",
		"90|1.1|150|Kindlustatud on vastutus.",
		"90|1.2|150|Kindlustatud on kulud.",
	))
	if first, second := find(t, chunks, "doc#1.1"), find(t, chunks, "doc#1.1~2"); first.Body == second.Body {
		t.Errorf("both chunks have the text %q", first.Body)
	}
}

func TestTextWithoutNumbersGivesParagraphs(t *testing.T) {
	chunks := chunksOf(DefaultOptions(), page(
		"90|#Assistance",
		"90|The insurer pays for the transport of the boat to the nearest harbour.",
		"",
		"90|The insurer does not pay for fuel that you use during the transport.",
	))
	if len(chunks) != 2 {
		t.Fatalf("%d chunks, want 2: %+v", len(chunks), chunks)
	}
	for _, chunk := range chunks {
		if chunk.Number != "" || !slices.Equal(chunk.Path, []string{"Assistance"}) {
			t.Errorf("number %q, path %q", chunk.Number, chunk.Path)
		}
	}
}

func TestLongClauseIsDividedWithItsLeadIn(t *testing.T) {
	lines := []string{"90|#2 Välistused", "90|2.1|150|Kindlustusandja ei hüvita järgmist kahju:"}
	for i := range 24 {
		lines = append(lines, fmt.Sprintf("150|•|170|kahju number %d, mille põhjus on halb hooldus või vale kasutamine;", i))
	}
	lines = append(lines, "90|2.2|150|Kindlustusandja ei hüvita trahvi.")
	options := DefaultOptions()
	chunks := chunksOf(options, page(lines...))
	second := find(t, chunks, "doc#2.1/2")
	if !strings.Contains(second.Body, "Kindlustusandja ei hüvita järgmist kahju:") {
		t.Errorf("the second part has no lead-in:\n%s", second.Body)
	}
	all := ""
	for _, chunk := range chunks {
		if n := length(chunk.Body); n > options.MaxClause {
			t.Errorf("%s has %d characters", chunk.ID, n)
		}
		all += chunk.Body + "\n"
	}
	for i := range 24 {
		if text := fmt.Sprintf("kahju number %d,", i); strings.Count(all, text) != 1 {
			t.Errorf("%q is %d times in the chunks", text, strings.Count(all, text))
		}
	}
}

func TestContentsAndPageHeadersAreRemoved(t *testing.T) {
	contents := page(
		"90|*Sisukord",
		"90|1 Kindlustusese ................ 2",
		"90|2 Välistused ................ 2",
	)
	second := page("90|1.3|150|Paadi treiler ei ole kindlustatud.")
	pages := []Page{contents, exclusions, second, second}
	for i := range pages {
		pages[i].Pieces = append([]Piece{{X0: 90, X1: 300, Top: 40, Height: 18, Size: 15, Text: "Näidis Kindlustus AS"}}, pages[i].Pieces...)
	}
	for _, chunk := range chunksOf(DefaultOptions(), pages...) {
		for _, text := range []string{"Näidis Kindlustus AS", "....", "Sisukord"} {
			if strings.Contains(chunk.Body, text) {
				t.Errorf("%s has %q: %s", chunk.ID, text, chunk.Body)
			}
		}
	}
}

func TestColumnsAreReadOneAfterTheOther(t *testing.T) {
	var lines []string
	for i := range 20 {
		lines = append(lines, fmt.Sprintf(
			"60|1.%d. Vasak veerg räägib kindlustusest nr %d.|480|2.%d. Parem veerg räägib välistusest nr %d.", i+1, i+1, i+1, i+1))
	}
	p := page(lines...)
	for i := range p.Pieces { // the left column is painted first
		p.Pieces[i].X1 = p.Pieces[i].X0 + 350
	}
	chunks := chunksOf(DefaultOptions(), p)
	if len(chunks) != 40 {
		t.Fatalf("%d chunks, want 40", len(chunks))
	}
	if chunk := chunks[19]; chunk.ID != "doc#1.20" || strings.Contains(chunk.Body, "Parem") {
		t.Errorf("chunk 20 is %s: %s", chunk.ID, chunk.Body)
	}
}

func TestPartOfTheFileGivesTheTitle(t *testing.T) {
	record := Record{Title: "Kõik tingimused", Parts: []Part{{"Kodu", 1}, {"Reis", 5}}}
	for number, want := range map[int]string{1: "Kodu", 4: "Kodu", 5: "Reis", 9: "Reis"} {
		if got := ChunkText(Chunk{Body: "x", Page: number}, record); got != want+"\n\nx" {
			t.Errorf("page %d: %q", number, got)
		}
	}
}
