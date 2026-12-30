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
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// node is one XML element. Only local names are kept, because the namespace is
// different in the API and in the bulk files.
type node struct {
	name     string
	attrs    map[string]string
	text     string // text before the first child
	tail     string // text after the element, up to the next sibling
	children []*node
}

func parseXML(data []byte) (*node, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var root *node
	var stack []*node
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("not well-formed XML: %w", err)
		}
		switch typed := token.(type) {
		case xml.StartElement:
			current := &node{name: typed.Name.Local}
			for _, attr := range typed.Attr {
				if attr.Name.Space == "" {
					if current.attrs == nil {
						current.attrs = map[string]string{}
					}
					current.attrs[attr.Name.Local] = attr.Value
				}
			}
			if len(stack) == 0 {
				root = current
			} else {
				parent := stack[len(stack)-1]
				parent.children = append(parent.children, current)
			}
			stack = append(stack, current)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			parent := stack[len(stack)-1]
			if count := len(parent.children); count > 0 {
				parent.children[count-1].tail += string(typed)
			} else {
				parent.text += string(typed)
			}
		}
	}
	if root == nil {
		return nil, errors.New("the XML has no element")
	}
	return root, nil
}

func (n *node) all(name string) []*node {
	if n == nil {
		return nil
	}
	var found []*node
	for _, child := range n.children {
		if child.name == name {
			found = append(found, child)
		}
	}
	return found
}

func (n *node) child(name string) *node {
	if n == nil {
		return nil
	}
	for _, child := range n.children {
		if child.name == name {
			return child
		}
	}
	return nil
}

// value returns the plain text of a child element, or "".
func (n *node) value(name string) string {
	if child := n.child(name); child != nil {
		return trim(child.text)
	}
	return ""
}

// date returns the date of a child element without a zone suffix:
// "2026-03-01+02:00" gives "2026-03-01".
func (n *node) date(name string) string {
	value := n.value(name)
	if len(value) > 10 {
		return value[:10]
	}
	return value
}

// descendants calls visit for the element and all elements below it, in document order.
func (n *node) descendants(visit func(*node)) {
	visit(n)
	for _, child := range n.children {
		child.descendants(visit)
	}
}

func trim(text string) string { return strings.TrimFunc(text, unicode.IsSpace) }

// collapse changes each run of white space, also a no-break space, to one space.
func collapse(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	space := false
	for _, char := range text {
		if unicode.IsSpace(char) {
			if !space {
				out.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		out.WriteRune(char)
	}
	return out.String()
}

func oneLine(text string) string { return trim(collapse(text)) }

// clean normalizes each line and removes the empty lines.
func clean(text string) string {
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		if line = oneLine(line); line != "" {
			lines = append(lines, line)
		}
	}
	text = strings.Join(lines, "\n")
	if text == "–" || text == "-" { // a dash marks a provision without text
		return ""
	}
	return text
}
