package wording

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BlockKind is the form of a block of text in a clause.
type BlockKind int

const (
	BlockText BlockKind = iota
	BlockItem           // of a list
	BlockRow            // of a table
)

// Block is one paragraph, list item or table row.
type Block struct {
	Kind BlockKind
	Text string
	Page int
	// Lines are the lines of the page that have the text.
	Lines []*Line
}

// add continues the paragraph with the next line.
func (b *Block) add(line *Line, text string) {
	b.Text = join(b.Text, text)
	b.Lines = append(b.Lines, line)
}

// Node is a heading or a clause.
type Node struct {
	Number         string // as printed, empty if there is none
	key            []int
	Heading        string
	style          style
	Page, LastPage int
	Blocks         []Block
	Children       []*Node
}

// style shows the rank of a heading.
type style struct {
	size           float64
	capitals, bold bool
}

func (s style) rank() [3]int {
	return [3]int{int(math.RoundToEven(s.size)), asInt(s.capitals), asInt(s.bold)}
}

func asInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (n *Node) label() string {
	return strings.TrimSpace(n.Number + " " + n.Heading)
}

// Wording is the tree of headings and clauses of one document.
type Wording struct {
	Root *Node
	// Notes says what can be wrong: clause numbers that are missing.
	Notes []string
}

var (
	numberRE = regexp.MustCompile(`^(?:§\s*)?(\d{1,3}(?:\.\d{1,3}){0,5})(\.?)`)
	itemRE   = regexp.MustCompile(`^(?:[•●▪■◦‣○*\x{f0b7}\x{f0a7}\x{f02d}➢►✓–—-]\s*\S|\(?(?:[a-zõäöü]|[ivx]{1,5}|\d{1,2})\)` +
		`|[a-zõäöü]\.\s+)`)
	// A line that starts with a number after one of these words is a reference
	// that continues.
	referenceRE = regexp.MustCompile(`(?i)(?:(?:^|[^\p{L}\p{N}_])(?:punkt[\p{L}\p{N}_]*|alapunkt[\p{L}\p{N}_]*|peatük[\p{L}\p{N}_]*` +
		`|jao[\p{L}\p{N}_]*|lisa(?:s|de|des)?|vt|§+|ja|või|kuni|ning|ega|and|or|to|sections?|clauses?|article` +
		`|пункт[\p{L}\p{N}_]*|и|или|до|kell|umbes|üle|alla|vähemalt|kokku|(?:p|pp|lk|nr|п)\.?)|[(–/-])$`)
	endRE    = regexp.MustCompile(`[.;:!?…]['"”»)]*$`)
	remarkRE = regexp.MustCompile(`(?i)^(?:näi(?:de|ted|teks)|selgitus|märkus|nb|tähelepanu|example|note)(?:$|[^\p{L}\p{N}_])`)
	notesRE  = regexp.MustCompile(`(?i)^(?:märkus(?:ed)?|notes?)\s*:?$`)
	andRE    = regexp.MustCompile(`^(?:ja|või|ning|ega|ehk|and|or|и|или)(?:$|[^\p{L}\p{N}_])`)
	stopRE   = regexp.MustCompile(`[.;,:]$`)
	dashRE   = regexp.MustCompile(`^[-–—(]`)
)

// number is a clause number at the start of a line.
type number struct {
	printed string
	stop    bool // a full stop after the number
	key     []int
	rest    string
}

func matchNumber(text string) (number, bool) {
	match := numberRE.FindStringSubmatchIndex(text)
	if match == nil {
		return number{}, false
	}
	next := firstRune(text[match[1]:])
	if next != 0 && !unicode.IsSpace(next) && !unicode.IsLetter(next) && !strings.ContainsRune("-–„“”\"(", next) {
		return number{}, false
	}
	printed := text[match[2]:match[3]]
	return number{
		printed: printed,
		stop:    match[5] > match[4],
		key:     keyOf(printed),
		rest:    strings.TrimLeftFunc(text[match[1]:], unicode.IsSpace),
	}, true
}

func keyOf(printed string) []int {
	var key []int
	for _, part := range strings.Split(printed, ".") {
		key = append(key, atoi(part))
	}
	return key
}

func printKey(key []int) string {
	parts := make([]string, len(key))
	for i, n := range key {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ".")
}

func hasPrefix(key, prefix []int) bool {
	return len(key) >= len(prefix) && slices.Equal(key[:len(prefix)], prefix)
}

// Parse builds the tree of headings and clauses of one document.
func Parse(layout Layout) Wording {
	lines := layout.Lines
	var notes []string
	starts := findNumbers(lines)
	body := bodySize(lines)
	root := &Node{Page: 1, LastPage: 1}
	stack := []*Node{root}
	add := func(node *Node) {
		top := stack[len(stack)-1]
		top.Children = append(top.Children, node)
		stack = append(stack, node)
	}
	var above *Line
	for i, line := range lines {
		text := line.Text()
		look := style{line.Size, text == strings.ToUpper(text) && letters(text) > 3, line.Bold}
		ended := above == nil || ends(above, line)
		if len(starts[i]) > 0 {
			for _, start := range starts[i] {
				stack = closeForNumber(stack, start.key)
				section := start.key[:1]
				open := slices.ContainsFunc(stack, func(n *Node) bool { return slices.Equal(n.key, section) })
				if title, listed := layout.Contents[printKey(section)]; listed && len(start.key) == 2 && !open {
					add(&Node{Number: printKey(section), key: section, Heading: title, style: look, Page: line.Page, LastPage: line.Page})
				}
				add(&Node{Number: start.printed, key: start.key, style: look, Page: line.Page, LastPage: line.Page})
			}
			if rest := starts[i][len(starts[i])-1].rest; rest != "" {
				top := stack[len(stack)-1]
				top.Blocks = append(top.Blocks, Block{BlockText, rest, line.Page, []*Line{line}})
			}
		} else if isHeading(lines, i, look, body, ended) {
			top := stack[len(stack)-1]
			continues := above != nil && top.style == look && above.Page == line.Page
			switch {
			case continues && top.Heading != "" && len(top.Blocks) == 0 && len(top.key) == 0 && line.Gap < 2*line.Height:
				top.Heading = join(top.Heading, text)
			case continues && len(top.key) > 0 && len(top.Blocks) == 1 && !ended:
				top.Blocks[0].add(line, text)
			default:
				var following []int
				if len(starts[i+1]) > 0 {
					following = starts[i+1][0].key
				} else if len(starts[i+2]) > 0 {
					following = starts[i+2][0].key
				}
				stack = closeForHeading(stack, look, following)
				add(&Node{Heading: text, style: look, Page: line.Page, LastPage: line.Page})
			}
		} else {
			addText(stack[len(stack)-1], line, ended, above)
		}
		for _, node := range stack {
			node.LastPage = max(node.LastPage, line.Page)
		}
		above = line
	}
	walk(root, findHeading)
	openTitle(root)
	splitParagraphs(root)
	return Wording{Root: root, Notes: append(notes, gaps(root)...)}
}

// findNumbers finds the lines that start a numbered clause.
//
// A wrapped line can also start with a number ("punktis / 2.2 nimetatud", "30
// päeva"), so a number must continue the numbers before it.
func findNumbers(lines []*Line) map[int][]number {
	found := map[int][]number{}
	var last []int
	counted := pictureNumbers(lines)
	note := -1
	places := map[int]float64{} // the x of the last clause 1, 2, 3 ...
	for i, line := range lines {
		text := line.Text()
		if key, ok := counted[i]; ok {
			last = key
			found[i] = []number{{printed: printKey(key), key: key, rest: text}}
			continue
		}
		start, ok := matchNumber(text)
		if !ok {
			continue
		}
		key := start.key
		var above *Line
		aboveText := ""
		if i > 0 {
			above = lines[i-1]
			aboveText = above.Text()
		}
		// "Märkused:", and then 1., 2., 3.: these notes stay in the clause above
		// them.
		if len(key) == 1 && key[0] == 1 && above != nil && notesRE.MatchString(aboveText) && len(last) > 0 {
			note = 0
		}
		if note >= 0 && len(key) == 1 && key[0] == note+1 {
			note++
			continue
		}
		if len(key) > 1 {
			note = -1
		}
		// After "punktides 3.1," a number can be a reference, but not if it is the
		// next clause.
		n := len(key)
		following := n > 1 && n == len(last) && slices.Equal(key[:n-1], last[:n-1]) && key[n-1] == last[n-1]+1
		listed := strings.HasSuffix(aboveText, ",") && !following
		if above != nil && (listed || referenceRE.MatchString(aboveText)) && !newBlock(above, line) {
			continue
		}
		if len(key) == 1 && !start.stop && !inSequence(lines, i, key[0], start.rest, places) {
			// "5 Välistused" needs more proof than "5. Välistused" or "5.1
			// Kindlustus ...".
			apart := len(line.Cells) > 1 && line.Cells[0] == start.printed && startsUpper(start.rest)
			if !line.Bold && !strings.HasPrefix(text, "§") && !apart {
				continue
			}
		}
		if len(key) == 1 && start.rest == "" && !line.Bold || key[0] == 0 {
			continue
		}
		ended := above == nil || ends(above, line) || newBlock(above, line) ||
			above.Margin || (above.Bold && above.Size != line.Size)
		if len(key) > 2 && !start.stop && !follows(last, key, ended) && follows(last, key[:len(key)-1], ended) {
			// "15.2.2.5-10 aasta vanuse eseme korral": clause 15.2.2 without a
			// space after it.
			cut := strings.LastIndex(start.printed, ".")
			start.rest = text[strings.Index(text, start.printed)+cut+1:]
			start.printed, key = start.printed[:cut], key[:len(key)-1]
			start.key = key
		}
		if !follows(last, key, ended) && !(key[0] == 1 && restarts(last, key, line, ended)) {
			continue
		}
		found[i] = []number{start}
		last = key
		if len(key) == 1 {
			places[key[0]] = line.X0
		}
		// "5. 5.1 Mitte mingil juhul ...": a section without a heading and its
		// first clause.
		if second, ok := matchNumber(start.rest); ok && second.printed == start.printed+".1" {
			last = append(slices.Clone(key), 1)
			second.key = last
			found[i][0].rest = ""
			found[i] = append(found[i], second)
		}
	}
	return found
}

// inSequence tells if "5 Hoone on ..." is a clause: 4 or 6 at the same x, or
// 5.1, must be near it.
func inSequence(lines []*Line, i, number int, rest string, places map[int]float64) bool {
	if !startsUpper(rest) {
		return false
	}
	if x, ok := places[number-1]; ok && math.Abs(x-lines[i].X0) < 5 {
		return true
	}
	for _, line := range lines[i+1 : min(i+80, len(lines))] {
		next, ok := matchNumber(line.Text())
		if !ok {
			continue
		}
		if slices.Equal(next.key, []int{number, 1}) {
			return true
		}
		if slices.Equal(next.key, []int{number + 1}) && math.Abs(line.X0-lines[i].X0) < 5 {
			return startsUpper(next.rest)
		}
	}
	return false
}

// pictureNumbers counts the clause numbers that are pictures in some BTA files.
//
// There, 1. and 1.2.1. are text, but 1.1. and 1.2. are pictures. The numbers
// that are text prove the count: after the second picture of section 1 we must
// see 1.2.1, not 1.3.1. If one of them does not agree, or none is there, the
// clauses stay without a number.
func pictureNumbers(lines []*Line) map[int][]int {
	counted := map[int][]int{}
	section, count, proofs := 0, 0, 0
	for i, line := range lines {
		start, ok := matchNumber(line.Text())
		key := start.key
		switch {
		case len(key) == 1 && key[0] == section+1 && line.Bold:
			section, count = key[0], 0
		case line.Picture && section > 0 && !ok:
			count++
			counted[i] = []int{section, count}
		case len(key) == 3 && key[0] == section && len(counted) > 0:
			if key[1] != count {
				return nil
			}
			proofs++
		}
	}
	if proofs < 2 {
		return nil
	}
	return counted
}

func small(key []int) bool {
	return !slices.ContainsFunc(key, func(n int) bool { return n > 2 })
}

func follows(last, key []int, ended bool) bool {
	if len(last) == 0 {
		return small(key)
	}
	if len(key) > len(last) && hasPrefix(key, last) {
		return small(key[len(last):])
	}
	same := 0
	for same < min(len(last), len(key)) && last[same] == key[same] {
		same++
	}
	if same >= len(key) || !small(key[same+1:]) {
		return false
	}
	step := key[same]
	if same < len(last) {
		step -= last[same]
	}
	// The source files leave out some numbers. Accept a small gap only at the end
	// of a text.
	return step == 1 || (ended && step > 1 && step <= 4 && len(key) > 1) || (ended && step == 2)
}

// restarts tells if a second set of conditions in the same file starts at 1.
func restarts(last, key []int, line *Line, ended bool) bool {
	if !ended {
		return false
	}
	if len(key) == 1 {
		return key[0] == 1 && (last[0] >= 3 || line.Bold)
	}
	return len(key) <= 3 && !slices.ContainsFunc(key, func(n int) bool { return n != 1 }) && last[0] >= 2
}

func closeForNumber(stack []*Node, key []int) []*Node {
	for i, node := range stack {
		if len(node.key) > 0 && !(len(node.key) < len(key) && hasPrefix(key, node.key)) {
			return stack[:i]
		}
	}
	return stack
}

// closeForHeading closes what a heading without a number ends.
//
// If a numbered clause follows, its number shows if the heading is inside a
// numbered section: 5, heading, 5.1. If a text without a number follows, the
// heading is inside the last clause.
func closeForHeading(stack []*Node, look style, following []int) []*Node {
	first := 1
	// A heading above the numbered section that we are in stays open.
	for i, node := range stack {
		if len(node.key) > 0 && len(node.key) < len(following) && hasPrefix(following, node.key) {
			first = i + 1
		}
	}
	for i := first; i < len(stack); i++ {
		node := stack[i]
		if len(node.key) > 0 {
			var inside bool
			if following == nil {
				inside = look.size <= 1.1*node.style.size && asInt(look.capitals) <= asInt(node.style.capitals)
			} else {
				inside = len(node.key) < len(following) && hasPrefix(following, node.key)
			}
			if !inside {
				return stack[:i]
			}
			continue
		}
		own, other := look.rank(), node.style.rank()
		if node.style == look || slices.Compare(own[:], other[:]) >= 0 {
			return stack[:i]
		}
	}
	return stack
}

func isHeading(lines []*Line, i int, look style, body float64, ended bool) bool {
	line := lines[i]
	text := line.Text()
	if line.Margin {
		return true
	}
	if length(text) > 130 || letters(text) < 3 || itemRE.MatchString(text) || remarkRE.MatchString(text) {
		return false
	}
	var above, below *Line
	if i > 0 {
		above = lines[i-1]
	}
	if i+1 < len(lines) {
		below = lines[i+1]
	}
	first := firstRune(text)
	if len(line.Cells) > 1 || !(unicode.IsUpper(first) || unicode.IsNumber(first) || strings.ContainsRune("„\"“", first)) {
		// The second line of a heading can start with a small letter.
		return len(line.Cells) == 1 && line.Bold && above != nil && above.Bold && above.Size == line.Size &&
			!endRE.MatchString(above.Text()) && !endRE.MatchString(text)
	}
	if stopRE.MatchString(text) {
		return false
	}
	width := line.RightEdge - line.X0
	if line.X1 > line.X0+0.9*width && below != nil && below.Page == line.Page && startsLower(below.Text()) {
		return false
	}
	if !look.capitals && !look.bold && line.Size < body*1.15 {
		// "Autoabikindlustus": a short line with more space above it, and then a
		// clause.
		if length(text) >= 70 || line.X1 >= line.X0+0.7*width || !ended || below == nil || below.Gap <= 0 {
			return false
		}
		_, numbered := matchNumber(below.Text())
		return numbered && above != nil && newBlock(above, line)
	}
	if above == nil || ended || above.Bold != line.Bold || above.Size != line.Size {
		return true
	}
	return above.Bold && look.bold
}

func addText(node *Node, line *Line, ended bool, above *Line) {
	text := line.Text()
	add := func(kind BlockKind, text string) {
		node.Blocks = append(node.Blocks, Block{kind, text, line.Page, []*Line{line}})
	}
	var last *Block
	if len(node.Blocks) > 0 {
		last = &node.Blocks[len(node.Blocks)-1]
	}
	switch {
	case len(line.Cells) > 1 && !itemRE.MatchString(line.Cells[0]+" "):
		add(BlockRow, strings.Join(line.Cells, " | "))
	case itemRE.MatchString(text) && (ended || !dashRE.MatchString(text)):
		add(BlockItem, text)
	case last != nil && ended && startsLower(text) && (strings.HasSuffix(last.Text, ":") || strings.HasSuffix(last.Text, ";")):
		// An item whose bullet is a drawing: "Hüvitamisele ei kuulu:", "kahju, mis
		// ...;"
		add(BlockItem, text)
	case last == nil || (above != nil && (ended || newBlock(above, line))):
		add(BlockText, text)
	case last.Kind == BlockRow:
		add(BlockRow, text)
	default:
		last.add(line, text)
	}
}

// ends tells if the paragraph of the line above ends there.
func ends(above, line *Line) bool {
	text := above.Text()
	if !endRE.MatchString(text) {
		// A short line, and then a capital letter: a heading in the style of the
		// text.
		short := above.RightEdge-above.X1 > 0.25*(above.RightEdge-above.X0)
		return short && startsUpper(line.Text()) && !referenceRE.MatchString(text)
	}
	word, _, _ := strings.Cut(line.Text(), " ")
	width := (above.X1 - above.X0) / float64(max(length(text), 1)) * float64(length(word)+1)
	// The next word had space on the line above, so the author started a new
	// paragraph.
	room := above.X1+width < above.RightEdge
	return room || newBlock(above, line) || strings.HasSuffix(text, ";") || strings.HasSuffix(text, ":")
}

func newBlock(above, line *Line) bool {
	return line.Page == above.Page && line.Gap > 1.4*math.Max(line.Spacing, above.Spacing)
}

// join joins two lines, and removes the hyphen of a divided word.
func join(first, second string) string {
	if dividedWordRE.MatchString(first) && startsLower(second) && !andRE.MatchString(second) {
		word := first[:len(first)-1]
		if r, _ := utf8.DecodeLastRuneInString(word); unicode.IsLower(r) {
			return word + second
		}
		return first + second
	}
	return first + " " + second
}

func letters(text string) int {
	n := 0
	for _, r := range text {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// findHeading takes the first text of a numbered clause as its heading if it
// looks like one.
func findHeading(node *Node) {
	if node.Heading != "" || len(node.key) == 0 || len(node.Blocks) == 0 {
		return
	}
	first := node.Blocks[0]
	if first.Kind != BlockText || length(first.Text) > 150 || stopRE.MatchString(first.Text) || !startsUpper(first.Text) {
		return
	}
	more := len(node.Blocks) > 1 || len(node.Children) > 0
	if more || (len(node.key) == 1 && (node.style.capitals || node.style.bold)) {
		node.Heading = first.Text
		node.Blocks = node.Blocks[1:]
	}
}

// openTitle moves the clauses out of a heading that is above almost all text:
// the title of the file. The title is already in each chunk, from the record of
// the document.
func openTitle(root *Node) {
	total := size(root)
	for {
		place := slices.IndexFunc(root.Children, func(c *Node) bool {
			return c.Number == "" && len(c.Children) > 0 && float64(size(c)) > 0.85*float64(total)
		})
		if place < 0 {
			return
		}
		inside := root.Children[place].Children
		root.Children[place].Children = nil
		root.Children = slices.Insert(root.Children, place+1, inside...)
	}
}

func walk(node *Node, visit func(*Node)) {
	visit(node)
	for _, child := range node.Children {
		walk(child, visit)
	}
}

// gaps reports numbers that are missing between two clauses of one level.
func gaps(root *Node) []string {
	var notes []string
	last := map[string]int{}
	seen := map[string]bool{}
	walk(root, func(node *Node) {
		if len(node.key) == 0 {
			return
		}
		above, own := printKey(node.key[:len(node.key)-1]), node.key[len(node.key)-1]
		if above != "" && !seen[above] {
			notes = append(notes, "number not found: "+above)
		}
		if len(node.key) == 1 && own == 1 {
			last, seen = map[string]int{}, map[string]bool{}
		}
		for n := range node.key {
			seen[printKey(node.key[:n+1])] = true
		}
		if missing := own - last[above] - 1; missing > 0 {
			first := printKey(append(slices.Clone(node.key[:len(node.key)-1]), last[above]+1))
			notes = append(notes, fmt.Sprintf("%d number(s) not found before %s, from %s", missing, node.Number, first))
		}
		for key := range last {
			if printed := printKey(node.key); key == printed || strings.HasPrefix(key, printed+".") {
				delete(last, key)
			}
		}
		last[above] = own
	})
	return notes
}
