// Package textutil holds the small, dependency-free text helpers shared
// by the memory store and the knowledge base: one tokenizer so both
// search the same way, and one token estimate so both respect the same
// context budget.
package textutil

import (
	"strings"
	"unicode"
)

// IsCJK reports whether r belongs to a script written without spaces
// between words.
func IsCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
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
		case IsCJK(r):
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

// UniqueTokens drops empty and repeated tokens while keeping order. It
// is the query side of BM25: a repeated word in a query must not count
// twice.
func UniqueTokens(tokens []string) []string {
	seen := make(map[string]bool, len(tokens))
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

// EstimateTokens approximates the prompt cost of text: one token per CJK
// rune, one per four other characters. It is deliberately crude but
// stable, and it only decides how much text fits a budget.
func EstimateTokens(text string) int {
	cjk, other := 0, 0
	for _, r := range text {
		if IsCJK(r) {
			cjk++
		} else {
			other++
		}
	}
	tokens := cjk + other/4
	if tokens < 1 {
		return 1
	}
	return tokens
}
