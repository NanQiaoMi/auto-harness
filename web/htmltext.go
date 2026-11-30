// Package web implements the HTTP side of the web tools: fetching a
// public page with private addresses refused, turning HTML into
// readable text, and querying a search provider.
//
// It depends only on the standard library. The HTML reader is a small
// state machine, not a parser: pages on the web are malformed often
// enough that a forgiving scan produces better text than a strict tree.
package web

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// HTMLDocument is the readable part of an HTML page.
type HTMLDocument struct {
	Title string
	Text  string
}

// blockTags end a line before and after their content.
var blockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"dd": true, "div": true, "dl": true, "dt": true, "fieldset": true,
	"figcaption": true, "figure": true, "footer": true, "form": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "li": true, "main": true, "nav": true, "ol": true,
	"p": true, "section": true, "table": true, "tbody": true, "td": true,
	"tfoot": true, "th": true, "thead": true, "tr": true, "ul": true,
}

// rawTextTags hold text that is not page content. Their whole body is
// skipped.
var rawTextTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true,
	"svg": true, "iframe": true, "object": true, "canvas": true,
}

// HTMLToText extracts a title and readable text from an HTML document.
//
// Script, style and other non-content elements are dropped, comments
// and declarations are skipped, common entities are decoded, and block
// elements become line breaks. Text inside <pre> keeps its whitespace.
func HTMLToText(input []byte) HTMLDocument {
	c := &converter{}
	c.convert(string(input))
	text := cleanText(c.buf.String())
	return HTMLDocument{Title: strings.TrimSpace(c.title), Text: text}
}

type converter struct {
	buf      strings.Builder
	title    string
	preserve bool
	// spacePending remembers whitespace that sat between two tags, so
	// "<b>a</b> <i>b</i>" keeps its space after collapsing.
	spacePending bool
	// bulletPending writes "- " before the first text of an <li>.
	bulletPending bool
}

func (c *converter) convert(doc string) {
	i := 0
	for i < len(doc) {
		if doc[i] != '<' {
			next := strings.IndexByte(doc[i:], '<')
			end := len(doc)
			if next >= 0 {
				end = i + next
			}
			c.text(doc[i:end])
			i = end
			continue
		}
		// A "<" that cannot start a tag (no letter, slash, "!" or "?")
		// is text: pages routinely contain bare comparisons.
		if i+1 >= len(doc) || !isTagStart(doc[i+1]) {
			c.text(doc[i : i+1])
			i++
			continue
		}
		switch {
		case strings.HasPrefix(doc[i:], "<!--"):
			j := strings.Index(doc[i+4:], "-->")
			if j < 0 {
				return
			}
			i += 4 + j + 3
			continue
		case strings.HasPrefix(doc[i:], "<!"), strings.HasPrefix(doc[i:], "<?"):
			j := strings.IndexByte(doc[i:], '>')
			if j < 0 {
				return
			}
			i += j + 1
			continue
		}
		end := tagEnd(doc, i+1)
		if end < 0 {
			// A "<" with no closing ">" is text, not a tag.
			c.text(doc[i:])
			return
		}
		inner := doc[i+1 : end]
		i = end + 1
		name, closing, _ := parseTag(inner)
		if name == "" {
			continue
		}

		if closing {
			if name == "pre" {
				c.endPreserve()
			}
			if !c.preserve && blockTags[name] {
				c.newline()
			}
			continue
		}

		if name == "title" {
			closeAt := indexCloseTag(doc, i, name)
			if closeAt < 0 {
				return
			}
			c.title = decodeEntities(doc[i:closeAt])
			after := tagEnd(doc, closeAt+1)
			if after < 0 {
				return
			}
			i = after + 1
			continue
		}
		if rawTextTags[name] {
			closeAt := indexCloseTag(doc, i, name)
			if closeAt < 0 {
				return
			}
			after := tagEnd(doc, closeAt+1)
			if after < 0 {
				return
			}
			i = after + 1
			continue
		}
		switch name {
		case "pre":
			c.beginPreserve()
		case "br", "hr":
			c.newline()
		case "li":
			c.newline()
			c.bulletPending = true
		default:
			if !c.preserve && blockTags[name] {
				c.newline()
			}
		}
	}
}

// text appends visible text.
func (c *converter) text(raw string) {
	s := decodeEntities(raw)
	if c.preserve {
		c.buf.WriteString(strings.ReplaceAll(s, "\r\n", "\n"))
		return
	}
	if s == "" {
		return
	}
	leading := startsWithSpace(s)
	trailing := endsWithSpace(s)
	collapsed := strings.Join(strings.Fields(s), " ")
	if collapsed == "" {
		c.spacePending = c.spacePending || leading || trailing
		return
	}
	if c.bulletPending {
		c.newline()
		c.buf.WriteString("- ")
		c.bulletPending = false
		c.spacePending = false
	} else if (leading || c.spacePending) && c.needsSpace() {
		c.buf.WriteByte(' ')
	}
	c.buf.WriteString(collapsed)
	c.spacePending = trailing
}

// newline ends the current line, without stacking blank lines.
func (c *converter) newline() {
	c.spacePending = false
	buf := c.buf.String()
	if buf == "" || strings.HasSuffix(buf, "\n") {
		return
	}
	c.buf.WriteByte('\n')
}

func (c *converter) needsSpace() bool {
	buf := c.buf.String()
	if buf == "" {
		return false
	}
	last, _ := utf8.DecodeLastRuneInString(buf)
	return !unicode.IsSpace(last)
}

func (c *converter) beginPreserve() {
	c.preserve = true
	c.newline()
}

func (c *converter) endPreserve() {
	c.preserve = false
	c.newline()
}

// startsWithSpace and endsWithSpace look at raw (still encoded) text:
// an entity such as &nbsp; decodes to a space too.
func startsWithSpace(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsSpace(r)
}

func endsWithSpace(s string) bool {
	r, _ := utf8.DecodeLastRuneInString(s)
	return unicode.IsSpace(r)
}

// tagEnd returns the index of the ">" closing a tag that starts at from
// (just after "<"), skipping ">" inside quoted attributes.
func tagEnd(doc string, from int) int {
	var quote byte
	for i := from; i < len(doc); i++ {
		ch := doc[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '>':
			return i
		}
	}
	return -1
}

// parseTag returns the lowercased element name and whether the tag is a
// closing one.
func parseTag(inner string) (string, bool, bool) {
	s := strings.TrimSpace(inner)
	closing := false
	if strings.HasPrefix(s, "/") {
		closing = true
		s = strings.TrimSpace(s[1:])
	}
	selfClosing := strings.HasSuffix(s, "/")
	s = strings.TrimSuffix(s, "/")
	s = strings.TrimSpace(s)
	if s == "" {
		return "", closing, selfClosing
	}
	if end := strings.IndexAny(s, " \t\r\n"); end >= 0 {
		s = s[:end]
	}
	return strings.ToLower(s), closing, selfClosing
}

// indexCloseTag finds "</name" at or after from, case-insensitively.
func indexCloseTag(doc string, from int, name string) int {
	for i := from; i+1 < len(doc); {
		next := strings.IndexByte(doc[i:], '<')
		if next < 0 {
			return -1
		}
		i += next
		if doc[i+1] == '/' {
			start := i + 2
			if len(doc) >= start+len(name) && strings.EqualFold(doc[start:start+len(name)], name) {
				after := start + len(name)
				if after >= len(doc) || strings.ContainsRune(" \t\r\n>", rune(doc[after])) {
					return i
				}
			}
		}
		i++
	}
	return -1
}

// cleanText trims trailing spaces, collapses runs of blank lines and
// removes leading and trailing blank space.
func cleanText(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, line := range lines {
		line = strings.TrimRight(line, " \t\r")
		if line == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// namedEntities covers the subset that shows up in readable prose.
var namedEntities = map[string]string{
	"amp": "&", "lt": "<", "gt": ">", "quot": "\"", "apos": "'",
	"nbsp": " ", "ensp": " ", "emsp": " ", "thinsp": " ",
	"mdash": "—", "ndash": "–", "hellip": "…",
	"lsquo": "‘", "rsquo": "’", "ldquo": "“", "rdquo": "”",
	"laquo": "«", "raquo": "»", "bull": "•", "middot": "·",
	"copy": "©", "reg": "®", "trade": "™",
	"deg": "°", "plusmn": "±", "times": "×", "divide": "÷",
	"frac12": "½", "frac14": "¼", "frac34": "¾",
	"sup2": "²", "sup3": "³", "micro": "µ",
	"euro": "€", "pound": "£", "yen": "¥", "cent": "¢",
	"sect": "§", "para": "¶",
}

// decodeEntities expands the common named and numeric character
// references. Unknown references are kept verbatim, because a page may
// legitimately contain a stray "&".
func decodeEntities(text string) string {
	if !strings.Contains(text, "&") {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if ch != '&' {
			b.WriteByte(ch)
			continue
		}
		semi := strings.IndexByte(text[i:], ';')
		if semi < 0 || semi > 12 {
			b.WriteByte(ch)
			continue
		}
		entity := text[i+1 : i+semi]
		if replacement, ok := entityValue(entity); ok {
			b.WriteString(replacement)
			i += semi
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func entityValue(entity string) (string, bool) {
	if entity == "" {
		return "", false
	}
	if strings.HasPrefix(entity, "#") {
		digits := entity[1:]
		base := 10
		if strings.HasPrefix(digits, "x") || strings.HasPrefix(digits, "X") {
			digits = digits[1:]
			base = 16
		}
		var value int
		for i := 0; i < len(digits); i++ {
			digit, ok := digitValue(digits[i], base)
			if !ok {
				return "", false
			}
			value = value*base + digit
			if value > utf8.MaxRune {
				return "", false
			}
		}
		if value == 0 {
			return "", false
		}
		return string(rune(value)), true
	}
	value, ok := namedEntities[strings.ToLower(entity)]
	return value, ok
}

func digitValue(ch byte, base int) (int, bool) {
	switch {
	case ch >= '0' && ch <= '9':
		return int(ch - '0'), true
	case base == 16 && ch >= 'a' && ch <= 'f':
		return int(ch-'a') + 10, true
	case base == 16 && ch >= 'A' && ch <= 'F':
		return int(ch-'A') + 10, true
	default:
		return 0, false
	}
}

// isTagStart reports whether ch can follow "<" in a tag.
func isTagStart(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '/' || ch == '!' || ch == '?'
}
