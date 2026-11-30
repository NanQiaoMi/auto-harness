package memory

import "github.com/NanQiaoMi/auto-harness/textutil"

// Tokenize is the shared tokenizer, kept on this package for callers that
// used it before the helper moved to textutil.
func Tokenize(text string) []string { return textutil.Tokenize(text) }

// EstimateTokens is the shared token estimate, kept on this package for
// the same reason.
func EstimateTokens(text string) int { return textutil.EstimateTokens(text) }
