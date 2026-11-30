package knowledge

import (
	"math"
	"sort"
	"strings"
	"sync"

	"github.com/NanQiaoMi/auto-harness/textutil"
)

const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// Hit is one search result with its score components. The components
// are kept so a citation can show why an excerpt ranked where it did.
type Hit struct {
	Chunk Chunk
	// Score is the normalized BM25 relevance, in [0, 1).
	Score float64
	// Raw is the unnormalized BM25 score.
	Raw float64
}

type indexDoc struct {
	chunk  Chunk
	tf     map[string]int
	length int
}

// index is an in-memory inverted index rebuilt from the store at
// startup. A project's corpus is small enough that a scan would also
// work, but postings keep search independent of corpus size.
type index struct {
	mu       sync.RWMutex
	docs     map[string]*indexDoc
	postings map[string]map[string]int // token -> chunk id -> frequency
	totalLen int
}

func newIndex() *index {
	return &index{docs: map[string]*indexDoc{}, postings: map[string]map[string]int{}}
}

// add indexes one chunk. An existing id is replaced.
func (i *index) add(c Chunk) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if old, ok := i.docs[c.ID]; ok {
		i.removeLocked(old)
	}
	tf := map[string]int{}
	length := 0
	for _, token := range chunkTokens(c) {
		tf[token]++
		length++
	}
	doc := &indexDoc{chunk: c, tf: tf, length: length}
	i.docs[c.ID] = doc
	i.totalLen += length
	for token, count := range tf {
		posting := i.postings[token]
		if posting == nil {
			posting = map[string]int{}
			i.postings[token] = posting
		}
		posting[c.ID] = count
	}
}

func (i *index) removeDoc(docID string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	for id, doc := range i.docs {
		if doc.chunk.DocID == docID {
			i.removeLocked(doc)
			delete(i.docs, id)
		}
	}
}

func (i *index) removeID(id string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if doc, ok := i.docs[id]; ok {
		i.removeLocked(doc)
	}
}

func (i *index) removeLocked(doc *indexDoc) {
	delete(i.docs, doc.chunk.ID)
	i.totalLen -= doc.length
	for token := range doc.tf {
		posting := i.postings[token]
		if posting == nil {
			continue
		}
		delete(posting, doc.chunk.ID)
		if len(posting) == 0 {
			delete(i.postings, token)
		}
	}
}

// search ranks chunks for a query. A non-empty prefix keeps only chunks
// whose path or URL starts with it.
func (i *index) search(query, prefix string, limit int) []Hit {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if limit <= 0 {
		limit = 5
	}
	tokens := textutil.UniqueTokens(textutil.Tokenize(query))
	if len(tokens) == 0 || len(i.docs) == 0 {
		return nil
	}
	total := float64(len(i.docs))
	avgLen := float64(i.totalLen) / total
	if avgLen == 0 {
		return nil
	}

	raw := map[string]float64{}
	for _, token := range tokens {
		posting := i.postings[token]
		if len(posting) == 0 {
			continue
		}
		df := float64(len(posting))
		idf := math.Log(1 + (total-df+0.5)/(df+0.5))
		for id, tf := range posting {
			doc := i.docs[id]
			if doc == nil {
				continue
			}
			if prefix != "" && !strings.HasPrefix(citationLocation(doc.chunk), prefix) {
				continue
			}
			denom := float64(tf) + bm25K1*(1-bm25B+bm25B*float64(doc.length)/avgLen)
			raw[id] += idf * float64(tf) * (bm25K1 + 1) / denom
		}
	}
	if len(raw) == 0 {
		return nil
	}

	hits := make([]Hit, 0, len(raw))
	for id, score := range raw {
		doc := i.docs[id]
		if doc == nil {
			continue
		}
		hits = append(hits, Hit{
			Chunk: doc.chunk,
			Score: score / (score + 1),
			Raw:   score,
		})
	}
	sort.Slice(hits, func(a, b int) bool {
		if hits[a].Score != hits[b].Score {
			return hits[a].Score > hits[b].Score
		}
		if hits[a].Chunk.DocID != hits[b].Chunk.DocID {
			return hits[a].Chunk.DocID < hits[b].Chunk.DocID
		}
		return hits[a].Chunk.ID < hits[b].Chunk.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func citationLocation(c Chunk) string {
	if c.URL != "" {
		return c.URL
	}
	return c.Path
}

// chunkTokens indexes the excerpt, its heading path, its path and its
// title. A heading is often the best description of a section, and the
// file name helps "the docs for the cache" find cache.md.
func chunkTokens(c Chunk) []string {
	tokens := textutil.Tokenize(c.Text)
	tokens = append(tokens, textutil.Tokenize(c.Heading)...)
	tokens = append(tokens, textutil.Tokenize(c.Path)...)
	tokens = append(tokens, textutil.Tokenize(c.URL)...)
	tokens = append(tokens, textutil.Tokenize(c.Title)...)
	return tokens
}
