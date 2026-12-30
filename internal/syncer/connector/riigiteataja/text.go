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
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

var (
	superscripts = strings.NewReplacer("0", "⁰", "1", "¹", "2", "²", "3", "³", "4", "⁴", "5", "⁵", "6", "⁶", "7", "⁷", "8", "⁸", "9", "⁹")
	subscripts   = strings.NewReplacer("0", "₀", "1", "₁", "2", "₂", "3", "₃", "4", "₄", "5", "₅", "6", "₆", "7", "₇", "8", "₈", "9", "₉")

	supRE = regexp.MustCompile(`(?is)<sup>(.*?)</sup>`)
	subRE = regexp.MustCompile(`(?is)<sub>(.*?)</sub>`)
)

func isNumber(text string) bool {
	return text != "" && strings.IndexFunc(text, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}

// raised returns superscript text. "§ 6<sup>1</sup>" must become "§ 6¹" and never
// "§ 61", which is a different section.
func raised(text string) string { return shifted(text, superscripts, "^(") }

func lowered(text string) string { return shifted(text, subscripts, "_(") }

func shifted(text string, digits *strings.Replacer, open string) string {
	text = trim(text)
	switch {
	case text == "":
		return ""
	case isNumber(text):
		return digits.Replace(text)
	default:
		return open + text + ")"
	}
}

// allText returns the text of an element and of the elements in it.
func (n *node) allText() string {
	if n == nil {
		return ""
	}
	switch n.name {
	case "HTMLKonteiner":
		return htmlText(n.text)
	case "muutmismarge", "fail", "viideURID", "veaparandus", "metaandmed":
		return ""
	case "reavahetus":
		return "\n"
	case "viide":
		return n.child("kuvatavTekst").allText()
	}
	var out strings.Builder
	out.WriteString(sourceText(n.text))
	for _, child := range n.children {
		out.WriteString(child.allText())
		out.WriteString(sourceText(child.tail))
	}
	switch n.name {
	case "sup":
		return raised(out.String())
	case "sub":
		return lowered(out.String())
	}
	return out.String()
}

// sourceText normalizes white space and converts markup that is stored as text,
// for example in kuvatavNr. Only <reavahetus/> is a line break; a line break in
// the XML source is a space.
func sourceText(text string) string {
	text = collapse(text)
	if !strings.Contains(text, "<") {
		return text
	}
	text = supRE.ReplaceAllStringFunc(text, func(match string) string {
		return raised(supRE.FindStringSubmatch(match)[1])
	})
	return subRE.ReplaceAllStringFunc(text, func(match string) string {
		return lowered(subRE.FindStringSubmatch(match)[1])
	})
}

// ownText joins the parts of a sentence. They are sibling elements, and the white
// space between them is only XML layout.
func (n *node) ownText() string {
	parts := make([]string, 0, len(n.children))
	separator := ""
	for _, child := range n.children {
		parts = append(parts, child.allText())
		if child.name == "HTMLKonteiner" {
			separator = "\n"
		}
	}
	return clean(strings.Join(parts, separator))
}

var htmlBlocks = map[string]bool{
	"p": true, "br": true, "div": true, "tr": true, "li": true, "table": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
}

func htmlText(source string) string {
	var out, small strings.Builder
	inSmall := false
	start := func(tag string) {
		switch {
		case tag == "sup" || tag == "sub":
			inSmall = true
			small.Reset()
		case htmlBlocks[tag]:
			out.WriteByte('\n')
		case tag == "td" || tag == "th":
			out.WriteByte(' ')
		}
	}
	end := func(tag string) {
		switch {
		case (tag == "sup" || tag == "sub") && inSmall:
			if tag == "sup" {
				out.WriteString(raised(small.String()))
			} else {
				out.WriteString(lowered(small.String()))
			}
			inSmall = false
		case htmlBlocks[tag]:
			out.WriteByte('\n')
		}
	}
	tokenizer := html.NewTokenizer(strings.NewReader(source))
	for {
		kind := tokenizer.Next()
		if kind == html.ErrorToken {
			return out.String()
		}
		token := tokenizer.Token()
		switch kind {
		case html.TextToken:
			if inSmall {
				small.WriteString(collapse(token.Data))
			} else {
				out.WriteString(collapse(token.Data))
			}
		case html.StartTagToken:
			start(token.Data)
		case html.EndTagToken:
			end(token.Data)
		case html.SelfClosingTagToken:
			start(token.Data)
			end(token.Data)
		}
	}
}
