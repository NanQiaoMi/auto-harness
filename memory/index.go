package memory

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Hit is one recalled note with the components of its score. The
// components are kept so /memory and tests can explain a ranking instead
// of only trusting it.
type Hit struct {
	Record Record
	// Score is 0.6*Relevance + 0.2*Decay + 0.2*ScopeMatch.
	Score float64
	// Relevance is the normalized BM25 score, in [0, 1).
	Relevance float64
	// Decay is the recency weight, in (0, 1].
	Decay float64
	// ScopeMatch is 1 for session and project notes, 0.8 for user notes.
	ScopeMatch float64
}

const (
	bm25K1     = 1.2
	bm25B      = 0.75
	userWeight = 0.8
)

// Index is the in-memory inverted index. It is rebuilt from the store at
// startup; notes are small, so a full scan would also work, but the
// postings make recall independent of how many notes a user
// accumulates.
type Index struct {
	mu       sync.RWMutex
	docs     map[string]*indexDoc
	postings map[string]map[string]int // token -> doc id -> term frequency
	totalLen int
}

type indexDoc struct {
	record Record
	tf     map[string]int
	length int
}

func newIndex() *Index {
	return &Index{docs: map[string]*indexDoc{}, postings: map[string]map[string]int{}}
}

// Add indexes one note. Adding an id twice replaces the earlier entry.
func (i *Index) Add(rec Record) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if old, ok := i.docs[rec.ID]; ok {
		i.removeLocked(old)
	}
	tf := map[string]int{}
	length := 0
	for _, token := range docTokens(rec) {
		tf[token]++
		length++
	}
	doc := &indexDoc{record: rec, tf: tf, length: length}
	i.docs[rec.ID] = doc
	i.totalLen += length
	for token, count := range tf {
		posting := i.postings[token]
		if posting == nil {
			posting = map[string]int{}
			i.postings[token] = posting
		}
		posting[rec.ID] = count
	}
}

// Remove drops one note from the index.
func (i *Index) Remove(id string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if doc, ok := i.docs[id]; ok {
		i.removeLocked(doc)
	}
}

func (i *Index) removeLocked(doc *indexDoc) {
	delete(i.docs, doc.record.ID)
	i.totalLen -= doc.length
	for token := range doc.tf {
		posting := i.postings[token]
		if posting == nil {
			continue
		}
		delete(posting, doc.record.ID)
		if len(posting) == 0 {
			delete(i.postings, token)
		}
	}
}

// Search ranks notes for a query and returns at most limit of them.
// Notes whose scope is not allowed are never returned.
func (i *Index) Search(query string, now time.Time, halfLife time.Duration, allowed map[Scope]bool, limit int) []Hit {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if limit <= 0 {
		limit = 5
	}
	tokens := uniqueTokens(Tokenize(query))
	if len(tokens) == 0 || len(i.docs) == 0 {
		return nil
	}
	total := float64(len(i.docs))
	avgLen := 0.0
	if len(i.docs) > 0 {
		avgLen = float64(i.totalLen) / float64(len(i.docs))
	}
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
			if doc == nil || !allowed[doc.record.Scope] || doc.record.Expired(now) {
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
		relevance := score / (score + 1)
		decay := decayOf(doc.record.CreatedAt, now, halfLife)
		scope := scopeWeight(doc.record.Scope)
		hits = append(hits, Hit{
			Record:     doc.record,
			Score:      0.6*relevance + 0.2*decay + 0.2*scope,
			Relevance:  relevance,
			Decay:      decay,
			ScopeMatch: scope,
		})
	}
	sort.Slice(hits, func(a, b int) bool {
		if hits[a].Score != hits[b].Score {
			return hits[a].Score > hits[b].Score
		}
		if !hits[a].Record.CreatedAt.Equal(hits[b].Record.CreatedAt) {
			return hits[a].Record.CreatedAt.After(hits[b].Record.CreatedAt)
		}
		return hits[a].Record.ID < hits[b].Record.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func decayOf(created, now time.Time, halfLife time.Duration) float64 {
	if halfLife <= 0 {
		return 1
	}
	age := now.Sub(created)
	if age <= 0 {
		return 1
	}
	return math.Pow(0.5, age.Seconds()/halfLife.Seconds())
}

func scopeWeight(scope Scope) float64 {
	if scope == ScopeUser {
		return userWeight
	}
	return 1
}

// docTokens indexes the text, the kind and the tags. Including tags lets
// "pnpm" find a note tagged pnpm even when the wording differs.
func docTokens(rec Record) []string {
	tokens := Tokenize(rec.Text)
	tokens = append(tokens, Tokenize(string(rec.Kind))...)
	for _, tag := range rec.Tags {
		tokens = append(tokens, Tokenize(tag)...)
	}
	return tokens
}

// Tokenize splits text into lowercase words. CJK runs contribute both
// their single characters and their adjacent pairs: Chinese has no
// spaces, so a pair is the smallest unit that carries meaning without a
// dictionary.
func Tokenize(text string) []string {
	var tokens []string
	var word []rune
	var cjk []rune

	flushWord := func() {
		if len(word) > 0 {
			tokens = append(tokens, strings.ToLower(string(word)))
			word = word[:0]
		}
	}
	flushCJK := func() {
		for idx, r := range cjk {
			tokens = append(tokens, string(r))
			if idx+1 < len(cjk) {
				tokens = append(tokens, string(cjk[idx:idx+2]))
			}
		}
		cjk = cjk[:0]
	}

	for _, r := range text {
		switch {
		case isCJK(r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return tokens
}

func uniqueTokens(tokens []string) []string {
	seen := map[string]bool{}
	out := tokens[:0]
	for _, token := range tokens {
		if token == "" || seen[token] {
			continue
		}
		seen[token] = true
		out = append(out, token)
	}
	return out
}

// allScopes is the default recall filter.
func allScopes() map[Scope]bool {
	return map[Scope]bool{
		ScopeSession: true,
		ScopeProject: true,
		ScopeUser:    true,
	}
}
