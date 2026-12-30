package wording

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Options are the limits for the length of chunks and sections, in characters.
type Options struct {
	// MaxClause is the longest clause that is one chunk. One embedding cannot
	// show 20 different exclusions.
	MaxClause int
	// Part is the size of the parts of a longer clause.
	Part int
	// MaxSection is the longest section for the language model.
	MaxSection int
	// MaxLeadIn is the longest text above a clause that is repeated in full.
	MaxLeadIn int
}

// DefaultOptions returns the limits that we measured on the insurer files. The
// section has about 2,700 tokens of Estonian text.
func DefaultOptions() Options {
	return Options{MaxClause: 1500, Part: 900, MaxSection: 8000, MaxLeadIn: 400}
}

// Record is what the metadata of the document says. An empty value is unknown.
type Record struct {
	ID        string
	Title     string
	Insurer   string
	ValidFrom string // 2025-01-16
	// FromEKML tells that the date is the first day in the EKML service. The
	// insurer can have an earlier start date.
	FromEKML bool
	Language  string // et, en or ru
	// Parts are the sets of conditions in a file that has more than one.
	Parts []Part
}

// Part is one set of conditions in a file.
type Part struct {
	Title     string
	FirstPage int
}

// Chunk is one search piece: a clause, or a part of a long clause.
type Chunk struct {
	ID             string // w80ed3fd72eb7#6.3, and w80ed3fd72eb7#6.3/2 for the second part
	Number         string
	Path           []string // the headings above the text
	LeadIn         []string // the sentences above that the clause needs
	Body           string
	Page, LastPage int
	HasTable       bool
	Areas          []Area // where the text is, without the headings and the lead-in
	Section        *Section
}

// Area is a part of a page, in the units of Page.
type Area struct {
	Page int
	Box
}

// areas joins the lines to one area for each column.
func areas(blocks []Block) []Area {
	var found []Area
	for _, block := range blocks {
		for _, line := range block.Lines {
			box := Box{X0: line.X0, Top: line.Top, X1: line.X1, Bottom: line.Top + line.Height}
			if len(found) > 0 {
				last := &found[len(found)-1]
				if last.Page == line.Page && box.Top >= last.Top && box.X0 < last.X1 && box.X1 > last.X0 {
					last.Box = Box{
						X0: min(last.X0, box.X0), Top: last.Top,
						X1: max(last.X1, box.X1), Bottom: max(last.Bottom, box.Bottom),
					}
					continue
				}
			}
			found = append(found, Area{line.Page, box})
		}
	}
	return found
}

// Section is the text around a clause that the language model gets.
type Section struct {
	ID             string
	Path           []string
	Body           string
	Page, LastPage int
}

var from = map[string]string{"et": "alates", "en": "from", "ru": "с"}

// ChunkText returns the text of one chunk, for the embedding and the keyword
// index. Change only this function to change what a chunk contains.
//
//	LHV: Kaskokindlustuse tingimused, alates 2025-01-16 > 6 Välistused
//
//	LHV ei hüvita kahjunõudeid, mis on ... tingitud järgmistest sündmustest:
//
//	6.3 kahju, mis on tekkinud ...
func ChunkText(chunk Chunk, record Record) string {
	parts := append([]string{place(chunk.Path, chunk.Page, record)}, chunk.LeadIn...)
	return strings.Join(append(parts, chunk.Body), "\n\n")
}

// SectionText returns the text that the language model gets for a clause.
func SectionText(section Section, record Record) string {
	return place(section.Path, section.Page, record) + "\n\n" + section.Body
}

func place(path []string, page int, record Record) string {
	title := record.Title
	for _, part := range record.Parts {
		if page >= part.FirstPage {
			title = part.Title
		}
	}
	label := title
	if record.Insurer != "" {
		label = record.Insurer + ": " + title
	}
	if record.ValidFrom != "" {
		word, ok := from[record.Language]
		if !ok {
			word = from["et"]
		}
		label += ", " + word + " " + record.ValidFrom
		if record.FromEKML {
			label += " (EKML)"
		}
	}
	return strings.Join(append([]string{label}, path...), " > ")
}

// placed is a node of a section. Deep means that its children are in it too.
type placed struct {
	node *Node
	deep bool
}

type chunkMaker struct {
	options Options
	ids     map[*Node]string
	chunks  []Chunk
}

// Chunks returns the search chunks of one document in the order of the text.
func Chunks(wording Wording, documentID string, options Options) []Chunk {
	m := chunkMaker{options: options, ids: nodeIDs(wording.Root, documentID)}
	m.divide(wording.Root, nil)
	return m.chunks
}

func nodeIDs(root *Node, documentID string) map[*Node]string {
	ids := map[*Node]string{}
	used := map[string]int{}
	unnumbered := 0
	walk(root, func(node *Node) {
		name := node.Number
		if name == "" {
			unnumbered++
			name = fmt.Sprintf("u%d", unnumbered)
		} else if used[node.Number]++; used[node.Number] > 1 {
			name = fmt.Sprintf("%s~%d", name, used[node.Number])
		}
		ids[node] = documentID + "#" + name
	})
	return ids
}

// splitParagraphs makes each paragraph that has no number above it a clause of
// its own.
func splitParagraphs(root *Node) {
	var nodes []*Node
	walk(root, func(n *Node) { nodes = append(nodes, n) })
	for _, node := range nodes {
		if node.Number != "" {
			continue
		}
		var groups [][]Block
		for _, block := range node.Blocks {
			if len(groups) > 0 {
				group := groups[len(groups)-1]
				if block.Kind != BlockText || remarkRE.MatchString(block.Text) ||
					strings.HasSuffix(group[len(group)-1].Text, ":") || blockLength(group) < 60 {
					groups[len(groups)-1] = append(group, block)
					continue
				}
			}
			groups = append(groups, []Block{block})
		}
		if len(groups) < 2 {
			continue
		}
		var clauses []*Node
		for _, g := range groups {
			clauses = append(clauses, &Node{Page: g[0].Page, LastPage: g[len(g)-1].Page, Blocks: g})
		}
		node.Blocks = nil
		node.Children = append(clauses, node.Children...)
	}
}

func blockLength(blocks []Block) int {
	total := 0
	for _, block := range blocks {
		total += length(block.Text)
	}
	return total
}

func size(node *Node) int {
	total := 0
	walk(node, func(n *Node) { total += blockLength(n.Blocks) + length(n.label()) })
	return total
}

// divide makes the sections: the largest heading groups that are not longer than
// MaxSection.
func (m *chunkMaker) divide(node *Node, above []*Node) {
	switch {
	case node.Number != "" || node.Heading != "":
		if len(node.Children) == 0 || size(node) <= m.options.MaxSection {
			m.section([]placed{{node, true}}, above)
			return
		}
		if len(node.Blocks) > 0 {
			m.section([]placed{{node, false}}, above)
		}
	case len(node.Children) == 0:
		if len(node.Blocks) > 0 {
			m.section([]placed{{node, true}}, above)
		}
		return
	case len(node.Blocks) > 0:
		m.section([]placed{{node, false}}, above)
	}
	inside := append(slices.Clone(above), node)
	var group []placed
	total := 0
	for _, child := range node.Children {
		n := size(child)
		// At the top level, a clause with children or a heading is a section of its
		// own.
		alone := n > m.options.MaxSection || (len(above) == 0 && (len(child.Children) > 0 || child.Heading != ""))
		if len(group) > 0 && (alone || total+n > m.options.MaxSection) {
			m.section(group, inside)
			group, total = nil, 0
		}
		if alone {
			m.divide(child, inside)
			continue
		}
		group = append(group, placed{child, true})
		total += n
	}
	if len(group) > 0 {
		m.section(group, inside)
	}
}

func (m *chunkMaker) section(nodes []placed, above []*Node) {
	section := &Section{ID: m.ids[nodes[0].node] + "|section", Path: pathOf(above), Page: nodes[0].node.Page}
	var texts []string
	for _, p := range nodes {
		texts = append(texts, nodeText(p.node, p.deep)...)
		last := p.node.Page
		if p.deep {
			last = p.node.LastPage
		}
		section.LastPage = max(section.LastPage, last)
	}
	if len(texts) == 0 {
		return
	}
	section.Body = strings.Join(texts, "\n")
	for _, p := range nodes {
		m.clauses(p.node, above, p.deep, section)
	}
}

func nodeText(node *Node, deep bool) []string {
	var lines []string
	for _, block := range node.Blocks {
		lines = append(lines, block.Text)
	}
	if node.Heading != "" {
		lines = append([]string{node.label()}, lines...)
	} else if node.Number != "" && len(lines) > 0 {
		lines[0] = node.Number + " " + lines[0]
	}
	if deep {
		for _, child := range node.Children {
			lines = append(lines, nodeText(child, true)...)
		}
	}
	return lines
}

func (m *chunkMaker) clauses(node *Node, above []*Node, deep bool, section *Section) {
	m.clause(node, above, section)
	if !deep {
		return
	}
	inside := append(slices.Clone(above), node)
	for _, child := range node.Children {
		m.clauses(child, inside, true, section)
	}
}

func (m *chunkMaker) clause(node *Node, above []*Node, section *Section) {
	if len(node.Blocks) == 0 {
		return
	}
	// A text that only introduces the clauses below it is in each of them.
	whole := joinBlocks(node.Blocks)
	if len(node.Children) > 0 && strings.HasSuffix(whole, ":") && m.leadIn(node) == whole {
		return
	}
	var leadIn []string
	for _, n := range above {
		if text := m.leadIn(n); text != "" {
			if n.Number != "" && n.Heading == "" {
				text = n.Number + " " + text
			}
			leadIn = append(leadIn, text)
		}
	}
	path := pathOf(append(slices.Clone(above), node))
	for i, blocks := range m.parts(node.Blocks) {
		chunk := Chunk{
			ID: m.ids[node], Number: node.Number, Path: path, LeadIn: leadIn,
			Body: joinBlocks(blocks), Page: blocks[0].Page, LastPage: blocks[0].Page,
			Areas: areas(blocks), Section: section,
		}
		if i > 0 {
			chunk.ID = fmt.Sprintf("%s/%d", chunk.ID, i+1)
		}
		if node.Number != "" && node.Heading == "" {
			chunk.Body = node.Number + " " + chunk.Body
		}
		for _, block := range blocks {
			chunk.Page = min(chunk.Page, block.Page)
			chunk.LastPage = max(chunk.LastPage, block.Page)
			chunk.HasTable = chunk.HasTable || block.Kind == BlockRow
		}
		m.chunks = append(m.chunks, chunk)
	}
}

func joinBlocks(blocks []Block) string {
	texts := make([]string, len(blocks))
	for i, block := range blocks {
		texts[i] = block.Text
	}
	return strings.Join(texts, "\n")
}

// pathOf returns the headings, without a heading that the next one repeats.
func pathOf(nodes []*Node) []string {
	var named []*Node
	for _, n := range nodes {
		if n.Heading != "" {
			named = append(named, n)
		}
	}
	var path []string
	for i, n := range named {
		if n.Number != "" || i+1 == len(named) || named[i+1].Heading != n.Heading {
			path = append(path, n.label())
		}
	}
	return path
}

// leadIn returns the text of a node that the clauses below it need, for example
// "Kindlustusandja ei hüvita kahju, mis on tekkinud:".
func (m *chunkMaker) leadIn(node *Node) string {
	if len(node.Children) == 0 || (node.Number == "" && node.Heading == "") {
		return ""
	}
	var texts []string
	for _, block := range node.Blocks {
		if block.Kind == BlockText && !remarkRE.MatchString(block.Text) {
			texts = append(texts, block.Text)
		}
	}
	if len(texts) == 0 {
		return ""
	}
	introduces := strings.HasSuffix(texts[len(texts)-1], ":")
	if !introduces && node.Heading != "" {
		return ""
	}
	if whole := joinBlocks(node.Blocks); length(whole) <= m.options.MaxLeadIn {
		return whole
	}
	if introduces {
		return lastSentence(texts[len(texts)-1])
	}
	return sentences(texts[0])[0]
}

var sentenceEndRE = regexp.MustCompile(`\p{L}{3}[.!?]\s+`)

func sentences(text string) []string {
	var found []string
	start, at := 0, 0
	for {
		match := sentenceEndRE.FindStringIndex(text[at:])
		if match == nil {
			return append(found, text[start:])
		}
		end := at + match[1]
		if next := firstRune(text[end:]); strings.ContainsRune("ÕÄÖÜ„", next) && next != 0 || next >= 'A' && next <= 'Z' {
			found = append(found, strings.TrimRightFunc(text[start:end], unicode.IsSpace))
			start = end
		}
		at = end
	}
}

func lastSentence(text string) string {
	all := sentences(text)
	return all[len(all)-1]
}

// parts divides a long clause, and repeats the sentence before a list or the
// first table row.
func (m *chunkMaker) parts(blocks []Block) [][]Block {
	if blockLength(blocks) <= m.options.MaxClause {
		return [][]Block{blocks}
	}
	var pieces []Block
	for _, block := range blocks {
		for _, text := range m.splitLong(block.Text) {
			pieces = append(pieces, Block{block.Kind, text, block.Page, block.Lines})
		}
	}
	var parts [][]Block
	var current []Block
	head, headAt := Block{}, -1 // the lead-in of the list, or the first table row
	for i, block := range pieces {
		if block.Kind == BlockText {
			headAt = -1
		} else if i == 0 || pieces[i-1].Kind != block.Kind {
			headAt = -1
			if block.Kind == BlockRow {
				head, headAt = block, i
			} else if i > 0 && pieces[i-1].Kind == BlockText && strings.HasSuffix(pieces[i-1].Text, ":") {
				head, headAt = pieces[i-1], i-1
			}
		}
		if len(current) > 0 && blockLength(current)+length(block.Text) > m.options.Part {
			// A lead-in alone at the end of a part goes with its list.
			var moved []Block
			if last := current[len(current)-1]; len(current) > 1 && strings.HasSuffix(last.Text, ":") {
				moved = []Block{last}
				current = current[:len(current)-1]
			}
			parts = append(parts, current)
			current = moved
			if headAt >= 0 && headAt != i && !slices.ContainsFunc(moved, func(b Block) bool { return b.Text == head.Text }) {
				text := head.Text
				if head.Kind == BlockText {
					text = lastSentence(text)
				}
				current = append(current, Block{head.Kind, text, block.Page, nil})
			}
		}
		current = append(current, block)
	}
	return append(parts, current)
}

// splitLong divides a paragraph that is longer than a chunk at its sentence
// ends.
func (m *chunkMaker) splitLong(text string) []string {
	if length(text) <= m.options.MaxClause {
		return []string{text}
	}
	pieces := []string{""}
	for _, sentence := range sentences(text) {
		last := pieces[len(pieces)-1]
		if last != "" && length(last)+length(sentence) > m.options.Part {
			pieces = append(pieces, "")
			last = ""
		}
		pieces[len(pieces)-1] = strings.TrimSpace(last + " " + sentence)
	}
	var cuts []string
	for _, piece := range pieces {
		cuts = append(cuts, m.cut(piece)...)
	}
	return cuts
}

// cut divides a sentence that is longer than a chunk.
func (m *chunkMaker) cut(text string) []string {
	var cuts []string
	for length(text) > m.options.MaxClause {
		limit := 0
		for range m.options.MaxClause {
			_, n := utf8.DecodeRuneInString(text[limit:])
			limit += n
		}
		end := max(strings.LastIndex(text[:limit], "; "), strings.LastIndex(text[:limit], ", "))
		if end <= 0 {
			end = strings.LastIndex(text[:limit], " ")
		}
		if end <= 0 {
			break
		}
		cuts = append(cuts, strings.TrimSpace(text[:end+1]))
		text = strings.TrimSpace(text[end+1:])
	}
	return append(cuts, text)
}
