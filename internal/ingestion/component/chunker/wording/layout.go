// Package wording divides insurance conditions into clauses and makes the
// chunks for search. It is pure Go: the caller gives it the text pieces of the
// PDF with their positions.
//
// layout.go makes text lines in reading order. The positions find columns,
// tables and paragraph ends, and the font finds headings without a number.
// clauses.go builds the tree of headings and clauses. chunks.go makes the
// chunks, and ChunkText there is the one place that decides their text.
package wording

import (
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The unit of all positions is 1/108 inch (a PDF point is 1/72 inch). The
// limits below were measured on the files of the insurers in this unit.
const UnitsPerPoint = 1.5

const (
	// A gap of this many letter heights between two pieces of one line divides
	// two table cells.
	cellGap = 2.0
	// Part of the page height at the top and at the bottom in which a repeated
	// line is a page header.
	headerMargin = 0.13
)

// Piece is a run of text in one font.
type Piece struct {
	X0, X1, Top, Height float64
	Text                string
	Bold                bool
	Size                float64 // a whole number
}

func (p *Piece) middle() float64 { return p.Top + p.Height/2 }

// Box is the place of a picture on the page.
type Box struct{ X0, Top, X1, Bottom float64 }

// Page is what the PDF gives for one page, in the order of painting.
type Page struct {
	Width, Height float64
	Pieces        []Piece
	Pictures      []Box
}

// Line is one text line of a column.
type Line struct {
	Page                int
	X0, X1, Top, Height float64
	Cells               []string // more than one: a table row, or a number and its text
	Bold                bool
	Size                float64
	RightEdge           float64 // of the column
	Gap                 float64 // to the line above, 0 at the start of a page or a column
	PageHeight          float64
	Spacing             float64 // the usual gap between two lines of this size
	Picture             bool    // a small picture is where the number of the clause must be
	Margin              bool    // a heading in the margin, beside its clauses
}

// Text returns the whole line.
func (l *Line) Text() string { return strings.Join(l.Cells, " ") }

// Layout is the text of a document in reading order.
type Layout struct {
	Lines []*Line
	// Contents is the table of contents: the title for each section number.
	// Some files draw their headings as shapes, so only the contents page has
	// them as text.
	Contents map[string]string
}

var (
	pageNumberRE = regexp.MustCompile(`(?i)^(?:(?:lk\.?|lehekülg|page|стр\.?|p\.)\s*)?[-–]?\s*\d{1,3}\s*[-–]?` +
		`(?:\s*(?:/|of|из)\s*\d{1,3})?$`)
	contentsLineRE  = regexp.MustCompile(`(?:\.\s?|…\s?){5,}\s*(\d{1,3})$`)
	contentsTitleRE = regexp.MustCompile(`(?i)^(?:sisukord|table of contents|contents|содержание)(?:\s+(?:lk\.?|lehekülg|page))?$`)
	contentsEndRE   = regexp.MustCompile(`^1(?:\.1)?\.?\s+\D`)
	contentsEntryRE = regexp.MustCompile(`^(\d{1,3}(?:\.\d{1,3})*)\.?\s+(\S.*)`)
	sectionStartRE  = regexp.MustCompile(`^\d{1,3}\.?\s`)
	lastNumberRE    = regexp.MustCompile(`\s(\d{1,3})$`)
	endNumberRE     = regexp.MustCompile(`(?:^|\D)\d{1,3}$`)
	dotsNumberRE    = regexp.MustCompile(`[\s.…]*\d{1,3}$`)
	lineEndRE       = regexp.MustCompile(`[.;:]$`)
	digitsRE        = regexp.MustCompile(`\d+`)
	clauseStartRE   = regexp.MustCompile(`^\d+\.\d`)
	raisedRE        = regexp.MustCompile(`^\s*\d{1,2}\s*$`)
	marginNumberRE  = regexp.MustCompile(`^\s*\d{1,3}\.\d{1,3}`)
	marginWordRE    = regexp.MustCompile(`^\s*\p{L}{3}`)
	marginLetterRE  = regexp.MustCompile(`^\s*\p{L}`)
	marginSplitRE   = regexp.MustCompile(`^(\p{L}\D{2,60}?)\s+(\d{1,3}\.\d{1,3}\.)`)
	dividedWordRE   = regexp.MustCompile(`\p{L}-$`)
)

// ReadPages puts the text of all pages into lines in reading order. It removes
// page headers, page numbers and the table of contents.
func ReadPages(pages []Page) Layout {
	pieces := make([][]*Piece, len(pages))
	for i := range pages {
		pieces[i] = cleanPieces(&pages[i])
	}
	var lines []*Line
	margin, hasMargin := marginOf(pieces)
	var gutters []float64
	for i, page := range pages {
		var headings []*Line
		own := pieces[i]
		if hasMargin {
			headings, own = marginHeadings(own, margin)
		}
		found := findGutters(own, page.Width)
		if len(found) == 0 {
			found = sameGutters(own, gutters, page.Width)
		}
		gutters = found
		pictures := smallPictures(page.Pictures)
		for _, line := range withHeadings(pageLines(own, gutters), headings) {
			line.Page = i + 1
			line.PageHeight = page.Height
			for _, picture := range pictures {
				if picture[0] <= line.X0+6 && line.X0-picture[0] < 90 &&
					math.Abs(picture[1]-line.Top-line.Height/2) < 8 {
					line.Picture = true
				}
			}
			lines = append(lines, line)
		}
	}
	setSpacing(lines)
	return withoutContents(withoutPageHeaders(lines, len(pages)))
}

// setSpacing finds the usual gap between two lines, as a part of the letter
// size. A larger gap shows a new paragraph.
func setSpacing(lines []*Line) {
	var gaps []float64
	for _, line := range lines {
		if gap := line.Gap / line.Size; gap > 0.8 && gap < 2.5 {
			gaps = append(gaps, gap)
		}
	}
	usual := 1.2
	if len(gaps) > 0 {
		slices.Sort(gaps)
		usual = gaps[(len(gaps)-1)/2]
	}
	for _, line := range lines {
		line.Spacing = usual * line.Size
	}
}

func cleanPieces(page *Page) []*Piece {
	var kept []*Piece
	for _, piece := range page.Pieces {
		p := piece
		p.Text = squeeze(strings.ReplaceAll(p.Text, "\u00ad", ""))
		p.Height = math.Max(p.Height, 1)
		// Some files have the text of all pages on each page, and show only the
		// part inside it.
		if strings.TrimSpace(p.Text) == "" || p.X0 < 0 || p.X0 >= page.Width ||
			p.middle() < 0 || p.middle() >= page.Height {
			continue
		}
		kept = append(kept, &p)
	}
	return kept
}

// squeeze makes one space of each group of spaces.
func squeeze(text string) string {
	var b strings.Builder
	space := false
	for _, r := range text {
		if unicode.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// smallPictures returns the right side and the middle of each picture that has
// the size of a number.
func smallPictures(boxes []Box) [][2]float64 {
	var found [][2]float64
	for _, box := range boxes {
		width, height := box.X1-box.X0, box.Bottom-box.Top
		if width >= 8 && width <= 70 && height >= 6 && height <= 24 {
			found = append(found, [2]float64{box.X1, box.Top + height/2})
		}
	}
	return found
}

// marginOf returns the x of the text if the headings are in a margin on its
// left side. Some BTA files have "Kindlustuskoht" in the margin and "3.1.
// Kindlustuskoht on ..." beside it.
func marginOf(pages [][]*Piece) (float64, bool) {
	places := map[int]int{}
	var order []int
	for _, pieces := range pages {
		var numbers, words []*Piece
		for _, p := range pieces {
			if marginNumberRE.MatchString(p.Text) {
				numbers = append(numbers, p)
			}
			if marginWordRE.MatchString(p.Text) {
				words = append(words, p)
			}
		}
		for _, number := range numbers {
			beside := slices.ContainsFunc(words, func(w *Piece) bool {
				return w.X1 <= number.X0 && sameRow(w, number)
			})
			if beside {
				place := int(math.RoundToEven(number.X0 / 6))
				if places[place] == 0 {
					order = append(order, place)
				}
				places[place]++
			}
		}
	}
	best, count := 0, 0
	for _, place := range order {
		if n := places[place] + places[place+1]; n > count {
			best, count = place, n
		}
	}
	if count < 3 {
		return 0, false
	}
	x := float64(best*6 - 6)
	total, left, crossing := 0, 0, 0
	for _, pieces := range pages {
		for _, p := range pieces {
			n := length(p.Text)
			total += n
			if p.X1 <= x+6 {
				left += n
			}
			if p.X0 < x-6 && p.X1 > x+12 {
				crossing += n
			}
		}
	}
	// With more text on the left side, that is a column of text or of a table.
	limit := 0.2 * float64(total)
	return x, float64(left) < limit && float64(crossing) < limit
}

func sameRow(one, other *Piece) bool {
	return math.Abs(one.middle()-other.middle()) < 0.5*math.Max(one.Height, other.Height)
}

// marginHeadings takes the headings out of the margin. A heading can have more
// than one line.
func marginHeadings(pieces []*Piece, x float64) ([]*Line, []*Piece) {
	var divided []*Piece
	for _, piece := range pieces {
		divided = append(divided, splitAtMargin(piece, x)...)
	}
	var beside []*Piece
	for _, p := range divided {
		if p.X1 <= x+8 && p.X0 < x-12 {
			beside = append(beside, p)
		}
	}
	sorted := slices.Clone(beside)
	sort.SliceStable(sorted, func(i, j int) bool { return before(sorted[i], sorted[j]) })
	var headings []*Line
	used := map[*Piece]bool{}
	for _, p := range sorted {
		var row []*Piece
		taken := false
		for _, q := range beside {
			if sameRow(p, q) {
				row = append(row, q)
				taken = taken || used[q]
			}
		}
		sortByX(row)
		if taken || !marginLetterRE.MatchString(row[0].Text) {
			continue
		}
		for _, q := range row {
			used[q] = true
		}
		line := lineOf(row)
		line.Margin = true
		// Gap holds the bottom of the heading until all its lines are joined.
		if len(headings) > 0 {
			above := headings[len(headings)-1]
			if line.Top-above.Gap < 0.6*line.Height {
				text := above.Text()
				if dividedWordRE.MatchString(text) && startsLower(line.Text()) {
					text = text[:len(text)-1] + line.Text()
				} else {
					text += " " + line.Text()
				}
				above.Cells = []string{text}
				above.Gap = line.Top + line.Height
				continue
			}
		}
		line.Gap = line.Top + line.Height
		headings = append(headings, line)
	}
	for _, line := range headings {
		line.Gap = 0
		line.RightEdge = x
	}
	var rest []*Piece
	for _, p := range divided {
		if !used[p] {
			rest = append(rest, p)
		}
	}
	return headings, rest
}

// splitAtMargin divides "Kindlustusjuhtum 2.1. Kindlustusjuhtum on ..." if it is
// one piece in the file.
func splitAtMargin(piece *Piece, x float64) []*Piece {
	match := marginSplitRE.FindStringSubmatchIndex(piece.Text)
	if match == nil || piece.X0 > x-12 || piece.X1 < x+20 {
		return []*Piece{piece}
	}
	heading, text := *piece, *piece
	heading.X1, heading.Text = x, piece.Text[match[2]:match[3]]
	text.X0, text.Text = x+6, piece.Text[match[4]:]
	return []*Piece{&heading, &text}
}

func withHeadings(lines, headings []*Line) []*Line {
	for _, heading := range headings {
		middle := heading.Top + 0.8*heading.Height
		place := len(lines)
		for i, line := range lines {
			if line.Top+line.Height > middle {
				place = i
				break
			}
		}
		// Some headings are a little lower or higher than the clause that they
		// belong to.
		nearest := math.Inf(1)
		for i, line := range lines {
			distance := math.Abs(line.Top - heading.Top)
			if distance < 1.7*heading.Height && distance < nearest && clauseStartRE.MatchString(line.Text()) {
				place, nearest = i, distance
			}
		}
		lines = slices.Insert(lines, place, heading)
	}
	return lines
}

// pageLines divides the page into bands of one or more columns, and each column
// into lines.
func pageLines(pieces []*Piece, gutters []float64) []*Line {
	if len(gutters) == 0 {
		return columnLines(pieces)
	}
	var across, rest []*Piece
	for _, p := range pieces {
		crosses := slices.ContainsFunc(gutters, func(x float64) bool { return p.X0 < x-4 && p.X1 > x+4 })
		if crosses {
			across = append(across, p)
		} else {
			rest = append(rest, p)
		}
	}
	// Text beside a piece that crosses a gutter belongs to the same full line.
	var inColumns []*Piece
	for _, p := range rest {
		full := slices.ContainsFunc(across, func(a *Piece) bool {
			return math.Abs(p.middle()-a.middle()) < 0.4*a.Height
		})
		if full {
			across = append(across, p)
		} else {
			inColumns = append(inColumns, p)
		}
	}
	var ends []float64
	for _, p := range across {
		ends = append(ends, p.middle())
	}
	slices.Sort(ends)
	ends = append(slices.Compact(ends), math.Inf(1))
	var lines []*Line
	start := math.Inf(-1)
	for _, end := range ends {
		columns := make([][]*Piece, len(gutters)+1)
		for _, p := range inColumns {
			if start < p.middle() && p.middle() <= end {
				i := columnOf(p, gutters)
				columns[i] = append(columns[i], p)
			}
		}
		for _, column := range columns {
			lines = append(lines, columnLines(column)...)
		}
		var full []*Piece
		for _, p := range across {
			if p.middle() == end {
				full = append(full, p)
			}
		}
		lines = append(lines, columnLines(full)...)
		start = end
	}
	return lines
}

func columnOf(p *Piece, gutters []float64) int {
	column := 0
	for _, x := range gutters {
		if p.X1 > x+4 {
			column++
		}
	}
	return column
}

// findGutters returns the x between the text columns. A column of numbers is not
// a text column.
func findGutters(pieces []*Piece, width float64) []float64 {
	total := textLength(pieces)
	if total < 400 {
		return nil
	}
	rows := columnLines(pieces)
	for _, places := range [][][2]int{{{20, 30}, {45, 55}, {70, 80}}, {{28, 42}, {58, 72}}, {{38, 62}}} {
		var found []float64
		for _, place := range places {
			best, crossed := 0.0, -1
			for step := place[0]; step <= place[1]; step++ {
				x := width * float64(step) / 100
				if n := crossing(pieces, x); crossed < 0 || n < crossed {
					best, crossed = x, n
				}
			}
			if float64(crossed) <= 0.15*float64(total) {
				found = append(found, best)
			}
		}
		// A column of text gives a number and a text to each row. More cells are
		// a table.
		cells, wide := max(5, 2*len(places)+2), 0
		for _, row := range rows {
			if len(row.Cells) >= cells {
				wide++
			}
		}
		if len(found) < len(places) || float64(wide) > 0.15*float64(len(rows)) {
			continue
		}
		columns := make([][]*Piece, len(places)+1)
		for _, p := range pieces {
			i := columnOf(p, found)
			columns[i] = append(columns[i], p)
		}
		if len(places) > 1 {
			if !slices.ContainsFunc(columns, func(c []*Piece) bool { return !isProse(c, total) }) {
				return found
			}
			continue
		}
		// A piece of prose is wide. A table cell and a number are not.
		narrow := slices.ContainsFunc(columns, func(column []*Piece) bool {
			prose := 0
			for _, p := range column {
				if p.X1-p.X0 > 0.2*width {
					prose += length(p.Text)
				}
			}
			return float64(prose) <= 0.12*float64(total)
		})
		if !narrow {
			return found
		}
	}
	return nil
}

func crossing(pieces []*Piece, x float64) int {
	total := 0
	for _, p := range pieces {
		if p.X0 < x-4 && p.X1 > x+4 {
			total += length(p.Text)
		}
	}
	return total
}

func textLength(pieces []*Piece) int {
	total := 0
	for _, p := range pieces {
		total += length(p.Text)
	}
	return total
}

// isProse tells if most lines fill the column. The cells of a table do not.
func isProse(column []*Piece, total int) bool {
	lines := columnLines(column)
	letters := 0
	for _, line := range lines {
		letters += length(line.Text())
	}
	if float64(letters) < 0.12*float64(total) || len(lines) < 8 {
		return false
	}
	left := lines[0].X0
	for _, line := range lines {
		left = math.Min(left, line.X0)
	}
	full := 0
	for _, line := range lines {
		if line.X1-left > 0.75*(lines[0].RightEdge-left) {
			full++
		}
	}
	return float64(full) > 0.5*float64(len(lines))
}

// sameGutters keeps the columns of the page before: the last page can have only
// some lines in the second column. Page numbers of a table of contents are not a
// second column, because a column of text has a wide piece.
func sameGutters(pieces []*Piece, gutters []float64, width float64) []float64 {
	limit := 0.03 * float64(textLength(pieces))
	var kept []float64
	for _, x := range gutters {
		if float64(crossing(pieces, x)) <= limit {
			kept = append(kept, x)
		}
	}
	filled, wide := make([]bool, len(kept)+1), make([]bool, len(kept)+1)
	for _, p := range pieces {
		column := columnOf(p, kept)
		filled[column] = true
		wide[column] = wide[column] || p.X1-p.X0 > 0.15*width
	}
	if !slices.Equal(filled, wide) {
		return nil
	}
	return kept
}

func before(a, b *Piece) bool {
	if a.middle() != b.middle() {
		return a.middle() < b.middle()
	}
	return a.X0 < b.X0
}

func sortByX(row []*Piece) {
	sort.SliceStable(row, func(i, j int) bool { return row[i].X0 < row[j].X0 })
}

func columnLines(pieces []*Piece) []*Line {
	if len(pieces) == 0 {
		return nil
	}
	sorted := slices.Clone(pieces)
	sort.SliceStable(sorted, func(i, j int) bool { return before(sorted[i], sorted[j]) })
	var rows [][]*Piece
	for _, p := range sorted {
		if len(rows) > 0 {
			row := rows[len(rows)-1]
			height := 0.0
			for _, q := range row {
				height = math.Max(height, q.Height)
			}
			if p.middle()-longest(row, false).middle() < 0.5*height {
				rows[len(rows)-1] = append(row, p)
				continue
			}
		}
		rows = append(rows, []*Piece{p})
	}
	var lines []*Line
	var edges []float64
	for _, row := range joinRaised(rows) {
		sortByX(row)
		line := lineOf(row)
		lines = append(lines, line)
		edges = append(edges, line.X1)
	}
	// One line that is longer than the others must not move the edge.
	slices.Sort(edges)
	edge := edges[int(0.95*float64(len(edges)-1))]
	for i, line := range lines {
		line.RightEdge = edge
		if i > 0 {
			line.Gap = line.Top - lines[i-1].Top
		}
	}
	return lines
}

// longest returns the first piece of the row that has the most text.
func longest(row []*Piece, trimmed bool) *Piece {
	var best *Piece
	most := -1
	for _, p := range row {
		text := p.Text
		if trimmed {
			text = strings.TrimSpace(text)
		}
		if n := length(text); n > most {
			best, most = p, n
		}
	}
	return best
}

// joinRaised puts a superscript that is on its own row into the line below it.
func joinRaised(rows [][]*Piece) [][]*Piece {
	var joined [][]*Piece
	var waiting []*Piece
	for _, row := range rows {
		raised := !slices.ContainsFunc(row, func(p *Piece) bool {
			return !raisedRE.MatchString(p.Text) || p.Size > 9
		})
		if raised {
			waiting = append(waiting, row...)
			continue
		}
		for _, p := range waiting {
			top := row[0].Top
			for _, q := range row {
				top = math.Min(top, q.Top)
			}
			near := top < p.Top+p.Height
			beside := slices.ContainsFunc(row, func(q *Piece) bool { return math.Abs(p.X0-q.X1) < 4 })
			if near && beside {
				row = append(row, p)
			} else {
				joined = append(joined, []*Piece{p})
			}
		}
		waiting = nil
		joined = append(joined, row)
	}
	for _, p := range waiting {
		joined = append(joined, []*Piece{p})
	}
	return joined
}

// lineOf makes one line of the pieces of a row, which are in the order of x.
func lineOf(row []*Piece) *Line {
	main := longest(row, true)
	cells := []string{""}
	end := math.Inf(1)
	letters, bold := 0, 0
	top := row[0].Top
	right := row[0].X1
	for i, p := range row {
		text := p.Text
		if p.Size <= 0.8*main.Size && p.middle() < main.middle() && raisedRE.MatchString(text) {
			text = superscript(strings.TrimSpace(text))
		}
		last := &cells[len(cells)-1]
		if i > 0 && p.X0-end > cellGap*main.Size && strings.TrimSpace(*last) != "" {
			cells = append(cells, "")
			last = &cells[len(cells)-1]
		} else if i > 0 && p.X0-end > 0.2*main.Size {
			*last += " "
		}
		*last += text
		if i == 0 {
			end = p.X1
		}
		end = math.Max(end, p.X1)
		n := length(strings.TrimSpace(p.Text))
		letters += n
		if p.Bold {
			bold += n
		}
		top = math.Min(top, p.Top)
		right = math.Max(right, p.X1)
	}
	var filled []string
	for _, cell := range cells {
		if cell = strings.TrimSpace(squeeze(cell)); cell != "" {
			filled = append(filled, cell)
		}
	}
	return &Line{
		X0: row[0].X0, X1: right, Top: top, Height: main.Height, Cells: filled,
		// A full stop or a number in another font does not change the style of a
		// heading.
		Bold: float64(bold) >= 0.8*float64(letters),
		Size: main.Size,
	}
}

// superscript keeps the difference between 6¹ and 61.
func superscript(digits string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return []rune("⁰¹²³⁴⁵⁶⁷⁸⁹")[r-'0']
		}
		return r
	}, digits)
}

func withoutPageHeaders(lines []*Line, pages int) []*Line {
	type key struct {
		text  string
		place int
	}
	keyOf := func(l *Line) key {
		place := int(math.RoundToEven(l.Top / l.PageHeight * 40))
		return key{digitsRE.ReplaceAllString(l.Text(), "#"), place}
	}
	outside := func(l *Line) bool {
		return l.Top < headerMargin*l.PageHeight || l.Top > (1-headerMargin)*l.PageHeight
	}
	seen := map[key]map[int]bool{}
	for _, line := range lines {
		if !outside(line) {
			continue
		}
		k := keyOf(line)
		for place := k.place - 1; place <= k.place+1; place++ {
			near := key{k.text, place}
			if seen[near] == nil {
				seen[near] = map[int]bool{}
			}
			seen[near][line.Page] = true
		}
	}
	limit := max(2, min(3, pages/2+1))
	return slices.DeleteFunc(lines, func(line *Line) bool {
		if !outside(line) {
			return false
		}
		if pageNumberRE.MatchString(line.Text()) {
			// "2." alone can be the number of a section, and has a full stop.
			return true
		}
		// The number of a clause makes two different clauses look the same:
		// "3.1 If ..."
		return len(seen[keyOf(line)]) >= limit && !clauseStartRE.MatchString(line.Text())
	})
}

func withoutContents(lines []*Line) Layout {
	lastPage := 0
	// A table of compensation has the same dots: "Roide murd ........ 5". In a
	// table of contents the numbers are pages, so they go up.
	highest, before, count, ordered := 0, -1, 0, 0
	for _, line := range lines {
		lastPage = max(lastPage, line.Page)
		if match := contentsLineRE.FindStringSubmatch(line.Text()); match != nil {
			page := atoi(match[1])
			highest = max(highest, page)
			if count > 0 && before <= page {
				ordered++
			}
			before = page
			count++
		}
	}
	dots := count > 0 && highest <= lastPage+1 && float64(ordered) >= 0.8*float64(count-1)

	var kept []*Line
	var entries []string
	inside, listedPage := false, 0
	contentsPage := 0 // a page that has only a table of contents
	for i, line := range lines {
		text := strings.TrimSpace(line.Text())
		if contentsTitleRE.MatchString(text) {
			inside = true
			if isContentsPage(lines[i+1:], line.Page) {
				contentsPage = line.Page
			}
			continue
		}
		if line.Page == contentsPage {
			entries = append(entries, dotsNumberRE.ReplaceAllString(text, ""))
			continue
		}
		number := 0
		if match := lastNumberRE.FindStringSubmatch(text); match != nil {
			number = atoi(match[1])
		}
		listed := inside && line.Page <= 3 && listedPage <= number && number <= lastPage+1 && number > 0
		if (dots && contentsLineRE.MatchString(text)) || listed {
			// The first line of a long title has no page number.
			if len(kept) > 0 && !startsWithDigit(text) {
				above := kept[len(kept)-1]
				title := above.Text()
				if above.Page == line.Page && sectionStartRE.MatchString(title) && !lineEndRE.MatchString(title) {
					text = title + " " + text
					kept = kept[:len(kept)-1]
				}
			}
			entries = append(entries, dotsNumberRE.ReplaceAllString(text, ""))
			listedPage = max(listedPage, number)
			continue
		}
		// The first clause, or a line of normal text, ends the table of contents.
		if inside && len(entries) > 0 && contentsEndRE.MatchString(text) {
			inside = false
		}
		if inside && length(text) > 60 && !startsWithDigit(text) {
			inside = false
		}
		kept = append(kept, line)
	}
	contents := map[string]string{}
	for _, entry := range entries {
		if match := contentsEntryRE.FindStringSubmatch(entry); match != nil {
			if _, exists := contents[match[1]]; !exists {
				contents[match[1]] = match[2]
			}
		}
	}
	return Layout{Lines: kept, Contents: contents}
}

// isContentsPage tells if the rest of the page, after the title of the contents,
// has only titles and page numbers. A page with columns can have clauses beside
// the contents: then some lines are the end of a sentence.
func isContentsPage(lines []*Line, page int) bool {
	count, numbers, sentenceEnds := 0, 0, 0
	for _, line := range lines {
		if line.Page != page {
			break
		}
		count++
		text := strings.TrimSpace(line.Text())
		if endNumberRE.MatchString(text) {
			numbers++
		} else if endRE.MatchString(text) {
			sentenceEnds++
		}
	}
	return count >= 8 && float64(numbers) > 0.4*float64(count) && sentenceEnds < 3
}

// bodySize returns the letter size that has the most text.
func bodySize(lines []*Line) float64 {
	sizes := map[float64]int{}
	var order []float64
	for _, line := range lines {
		if _, exists := sizes[line.Size]; !exists {
			order = append(order, line.Size)
		}
		sizes[line.Size] += length(line.Text())
	}
	best, most := 10.0, -1
	for _, size := range order {
		if sizes[size] > most {
			best, most = size, sizes[size]
		}
	}
	return best
}

func length(text string) int { return utf8.RuneCountInString(text) }

func atoi(digits string) int {
	n, _ := strconv.Atoi(digits)
	return n
}

func firstRune(text string) rune {
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return 0
	}
	return r
}

func startsLower(text string) bool     { return unicode.IsLower(firstRune(text)) }
func startsUpper(text string) bool     { return unicode.IsUpper(firstRune(text)) }
func startsWithDigit(text string) bool { return unicode.IsDigit(firstRune(text)) }
