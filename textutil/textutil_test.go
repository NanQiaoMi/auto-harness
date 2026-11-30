package textutil

import (
	"reflect"
	"testing"
)

func TestTokenizeEnglishAndCJK(t *testing.T) {
	got := Tokenize("Use pnpm, not NPM. 依赖管理")
	want := []string{"use", "pnpm", "not", "npm", "依", "依赖", "赖", "赖管", "管", "管理", "理"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tokenize = %v, want %v", got, want)
	}
	if tokens := Tokenize("   "); len(tokens) != 0 {
		t.Fatalf("blank text tokenized to %v", tokens)
	}
}

func TestUniqueTokensKeepsOrder(t *testing.T) {
	got := UniqueTokens([]string{"a", "", "b", "a", "c", "b"})
	want := []string{"a", "b", "c"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("UniqueTokens = %v, want %v", got, want)
	}
}

func TestEstimateTokens(t *testing.T) {
	if got := EstimateTokens("依赖管理"); got != 4 {
		t.Fatalf("CJK estimate = %d, want 4", got)
	}
	if got := EstimateTokens("abcdefgh"); got != 2 {
		t.Fatalf("ASCII estimate = %d, want 2", got)
	}
	if got := EstimateTokens(""); got != 1 {
		t.Fatalf("empty estimate = %d, want 1", got)
	}
	if got := EstimateTokens("依赖管理testtesttest"); got != 7 {
		t.Fatalf("mixed estimate = %d, want 7", got)
	}
}
