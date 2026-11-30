// Package knowledge is a local document store for retrieval: files,
// directories and web pages are split into overlapping chunks, indexed
// with BM25 and searched with citations back to the source.
//
// Retrieval stays on the machine. Ingesting a URL goes through the same
// fetcher the web tools use, so private addresses stay refused.
package knowledge

import (
	"fmt"
	"math"
	"regexp"
	"strings"

	"github.com/NanQiaoMi/auto-harness/textutil"
)

// Chunking defaults.
const (
	// DefaultChunkTokens is the target size of one chunk.
	DefaultChunkTokens = 800
	// DefaultOverlap is the fraction of a chunk repeated in the next one.
	DefaultOverlap = 0.15
	// MinChunkTokens bounds a configured chunk size.
	MinChunkTokens = 100
	// MaxChunkTokens bounds a configured chunk size.
	MaxChunkTokens = 4000
)

// ChunkOptions controls how a document is split.
type ChunkOptions struct {
	// Tokens is the target size. Zero uses DefaultChunkTokens.
	Tokens int
	// Overlap is the fraction repeated between adjacent chunks, from 0
	// to 0.5. Zero means no overlap; the configuration layer supplies
	// the default.
	Overlap float64
}

func (o ChunkOptions) normalized() ChunkOptions {
	if o.Tokens <= 0 {
		o.Tokens = DefaultChunkTokens
	}
	if o.Tokens < MinChunkTokens {
		o.Tokens = MinChunkTokens
	}
	if o.Tokens > MaxChunkTokens {
		o.Tokens = MaxChunkTokens
	}
	if o.Overlap < 0 {
		o.Overlap = 0
	}
	if o.Overlap > 0.5 {
		o.Overlap = 0.5
	}
	return o
}

// Chunk is one searchable excerpt of a document.
type Chunk struct {
	ID    string `json:"id"`
	DocID string `json:"doc_id"`
	// Path is the absolute file path for a local document.
	Path string `json:"path,omitempty"`
	// URL is the page address for a web document.
	URL string `json:"url,omitempty"`
	// Title is the document title: the first Markdown heading, the HTML
	// title, or the file name.
	Title string `json:"title,omitempty"`
	// Heading is the heading path the excerpt sits under, such as
	// "Install > Config". It is empty for documents without headings.
	Heading string `json:"heading,omitempty"`
	// StartLine and EndLine are 1-based lines in the source. For a file
	// they are the file's own lines; for a URL they are lines of the
	// extracted text.
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Text      string `json:"text"`
}

// Citation is the human-readable location of a chunk.
func (c Chunk) Citation() string {
	loc := c.URL
	if loc == "" {
		loc = c.Path
	}
	if loc == "" {
		loc = c.Title
	}
	if c.StartLine > 0 {
		if c.EndLine > c.StartLine {
			return fmt.Sprintf("%s:%d-%d", loc, c.StartLine, c.EndLine)
		}
		return fmt.Sprintf("%s:%d", loc, c.StartLine)
	}
	return loc
}

// ChunkDocument splits text into chunks. The document identity, path,
// URL and title are copied onto every chunk so a search hit is
// self-describing.
func ChunkDocument(docID, path, url, title, text string, opts ChunkOptions) []Chunk {
	opts = opts.normalized()
	blocks := packBlocks(splitBlocks(normalizeNewlines(text)), opts)
	chunks := make([]Chunk, 0, len(blocks))
	for i, group := range blocks {
		var b strings.Builder
		for j, blk := range group {
			if j > 0 {
				b.WriteString("\n\n")
			}
			b.WriteString(blk.text)
		}
		start, end := group[0].start, group[len(group)-1].end
		if start <= 0 {
			start = 1
		}
		if end <= 0 {
			end = start
		}
		chunks = append(chunks, Chunk{
			ID:        chunkID(docID, i),
			DocID:     docID,
			Path:      path,
			URL:       url,
			Title:     title,
			Heading:   group[0].heading,
			StartLine: start,
			EndLine:   end,
			Text:      strings.TrimSpace(b.String()),
		})
	}
	return chunks
}

func chunkID(docID string, ordinal int) string {
	return fmt.Sprintf("%s-%05d", docID, ordinal)
}

func normalizeNewlines(text string) string {
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return text
}

// block is a paragraph-like unit that packing may combine. Blocks never
// start or end inside a fenced code block.
type block struct {
	text    string
	start   int
	end     int
	heading string
	tokens  int
}

type heading struct {
	level int
	text  string
}

var headingRE = regexp.MustCompile(`^(#{1,6})[ \t]+(.+?)[ \t]*$`)

// splitBlocks turns text into blocks, tracking 1-based line numbers and
// the Markdown heading path. Blank lines separate blocks; a heading
// starts a new block; fenced code is never split at blanks.
func splitBlocks(text string) []block {
	lines := strings.Split(text, "\n")
	var blocks []block
	var stack []heading
	var cur []string
	curStart := 0
	curHeading := ""
	inFence := false
	var fenceChar rune
	fenceLen := 0

	flush := func(end int) {
		if len(cur) == 0 {
			return
		}
		joined := strings.Join(cur, "\n")
		if strings.TrimSpace(joined) != "" {
			blocks = append(blocks, block{
				text:    joined,
				start:   curStart,
				end:     end,
				heading: curHeading,
				tokens:  textutil.EstimateTokens(joined),
			})
		}
		cur = nil
	}

	for i, line := range lines {
		lineNo := i + 1
		trimmed := strings.TrimSpace(line)
		if inFence {
			if len(cur) == 0 {
				curStart = lineNo
			}
			cur = append(cur, line)
			if fenceCloses(trimmed, fenceChar, fenceLen) {
				inFence = false
			}
			continue
		}
		if ch, n, ok := fenceOpens(trimmed); ok {
			flush(lineNo - 1)
			curStart = lineNo
			cur = append(cur, line)
			inFence = true
			fenceChar, fenceLen = ch, n
			continue
		}
		if m := headingRE.FindStringSubmatch(trimmed); m != nil {
			flush(lineNo - 1)
			level := len(m[1])
			for len(stack) > 0 && stack[len(stack)-1].level >= level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, heading{level: level, text: strings.TrimSpace(m[2])})
			curHeading = headingPath(stack)
			curStart = lineNo
			cur = append(cur, line)
			continue
		}
		if trimmed == "" {
			flush(lineNo - 1)
			continue
		}
		if len(cur) == 0 {
			curStart = lineNo
		}
		cur = append(cur, line)
	}
	flush(len(lines))
	return blocks
}

func headingPath(stack []heading) string {
	parts := make([]string, 0, len(stack))
	for _, h := range stack {
		if h.text != "" {
			parts = append(parts, h.text)
		}
	}
	return strings.Join(parts, " > ")
}

// fenceOpens reports whether the line starts a fenced code block.
func fenceOpens(trimmed string) (rune, int, bool) {
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := rune(trimmed[0])
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	n := 0
	for _, r := range trimmed {
		if r != ch {
			break
		}
		n++
	}
	if n < 3 {
		return 0, 0, false
	}
	return ch, n, true
}

// fenceCloses reports whether the line closes the fence opened with
// ch repeated at least n times. The line may hold only fence characters
// and spaces.
func fenceCloses(trimmed string, ch rune, n int) bool {
	open, count, ok := fenceOpens(trimmed)
	if !ok || open != ch || count < n {
		return false
	}
	return strings.TrimSpace(strings.TrimLeft(trimmed, string(ch))) == ""
}

// packBlocks combines blocks into chunks of roughly the target size and
// repeats a small tail between neighbors.
func packBlocks(blocks []block, opts ChunkOptions) [][]block {
	target := opts.Tokens
	overlap := int(math.Round(float64(target) * opts.Overlap))

	// A block larger than a chunk is split first, so the packing loop
	// below only ever sees blocks that fit.
	ready := make([]block, 0, len(blocks))
	for _, b := range blocks {
		if b.tokens > target {
			ready = append(ready, splitLargeBlock(b, target, overlap)...)
			continue
		}
		ready = append(ready, b)
	}

	var groups [][]block
	var cur []block
	curTokens := 0
	added := 0

	flush := func() {
		if added == 0 {
			return
		}
		group := make([]block, len(cur))
		copy(group, cur)
		groups = append(groups, group)
		cur = append([]block(nil), overlapTail(group, overlap)...)
		curTokens = 0
		for _, b := range cur {
			curTokens += b.tokens
		}
		added = 0
	}

	for _, b := range ready {
		cur = append(cur, b)
		curTokens += b.tokens
		added++
		if curTokens >= target {
			flush()
		}
	}
	if added > 0 {
		group := make([]block, len(cur))
		copy(group, cur)
		groups = append(groups, group)
	}
	return groups
}

// overlapTail returns the trailing blocks worth repeating, never the
// whole group and never more than the overlap budget.
func overlapTail(group []block, overlap int) []block {
	if overlap <= 0 || len(group) < 2 {
		return nil
	}
	sum, start := 0, len(group)
	for i := len(group) - 1; i >= 0; i-- {
		if sum+group[i].tokens > overlap {
			break
		}
		sum += group[i].tokens
		start = i
	}
	if start == 0 {
		start = 1
	}
	if start >= len(group) {
		return nil
	}
	return group[start:]
}

// splitLargeBlock splits one oversized block by lines, and a single
// oversized line by runes.
func splitLargeBlock(b block, target, overlap int) []block {
	lines := strings.Split(b.text, "\n")
	var out []block
	var cur []string
	curStart := b.start
	curTokens := 0
	added := false

	flush := func(end int) {
		if !added {
			return
		}
		text := strings.Join(cur, "\n")
		out = append(out, block{
			text:    text,
			start:   curStart,
			end:     end,
			heading: b.heading,
			tokens:  textutil.EstimateTokens(text),
		})
	}

	for i, line := range lines {
		lineNo := b.start + i
		lineTokens := textutil.EstimateTokens(line)
		if lineTokens > target {
			flush(lineNo - 1)
			for _, part := range splitLongLine(line, target, overlap) {
				out = append(out, block{
					text:    part,
					start:   lineNo,
					end:     lineNo,
					heading: b.heading,
					tokens:  textutil.EstimateTokens(part),
				})
			}
			cur, curTokens, added = nil, 0, false
			continue
		}
		if len(cur) == 0 {
			curStart = lineNo
		}
		cur = append(cur, line)
		curTokens += lineTokens
		added = true
		if curTokens >= target {
			flush(lineNo)
			tail := overlapLines(cur, overlap)
			cur = append([]string(nil), tail...)
			curTokens = 0
			for _, l := range tail {
				curTokens += textutil.EstimateTokens(l)
			}
			curStart = lineNo - len(tail) + 1
			added = false
		}
	}
	flush(b.end)
	return out
}

func overlapLines(lines []string, overlap int) []string {
	if overlap <= 0 || len(lines) < 2 {
		return nil
	}
	sum, start := 0, len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		t := textutil.EstimateTokens(lines[i])
		if sum+t > overlap {
			break
		}
		sum += t
		start = i
	}
	if start == 0 {
		start = 1
	}
	if start >= len(lines) {
		return nil
	}
	return lines[start:]
}

// splitLongLine cuts one enormous line into windows by rune cost.
func splitLongLine(line string, target, overlap int) []string {
	runes := []rune(line)
	if len(runes) == 0 {
		return nil
	}
	costOf := func(r rune) float64 {
		if textutil.IsCJK(r) {
			return 1
		}
		return 0.25
	}
	var out []string
	start := 0
	for start < len(runes) {
		cost := 0.0
		end := start
		for end < len(runes) {
			cost += costOf(runes[end])
			end++
			if cost >= float64(target) {
				break
			}
		}
		out = append(out, string(runes[start:end]))
		if end >= len(runes) {
			break
		}
		if overlap <= 0 {
			start = end
			continue
		}
		back := 0.0
		backStart := end
		for backStart > start {
			backStart--
			back += costOf(runes[backStart])
			if back >= float64(overlap) {
				break
			}
		}
		if backStart <= start {
			backStart = end
		}
		start = backStart
	}
	return out
}
