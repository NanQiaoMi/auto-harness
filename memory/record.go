// Package memory keeps durable notes across runs.
//
// A note is a short, self-contained statement about the person using the
// harness, the project, or the current session. Notes are stored as JSONL
// under a single directory (user, project and session files), indexed in
// memory with BM25 and recalled by a prompt's words. Retrieval is local:
// nothing leaves the machine, and extraction reads only the user's and
// the assistant's own words, not tool output.
package memory

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Scope says where a note applies.
type Scope string

const (
	// ScopeSession lives only as long as the session that wrote it.
	ScopeSession Scope = "session"
	// ScopeProject applies to one project root (the git root when there
	// is one, the working directory otherwise).
	ScopeProject Scope = "project"
	// ScopeUser applies to the person, in every project.
	ScopeUser Scope = "user"
)

// Valid reports whether the scope is known.
func (s Scope) Valid() bool {
	switch s {
	case ScopeSession, ScopeProject, ScopeUser:
		return true
	}
	return false
}

// Kind classifies a note.
type Kind string

const (
	// KindFact is a stable fact ("the API lives in internal/api").
	KindFact Kind = "fact"
	// KindPreference is how the user wants things done.
	KindPreference Kind = "preference"
	// KindDecision records a choice and, when the text says so, why.
	KindDecision Kind = "decision"
	// KindLesson records something that went wrong and the fix.
	KindLesson Kind = "lesson"
)

// Valid reports whether the kind is known.
func (k Kind) Valid() bool {
	switch k {
	case KindFact, KindPreference, KindDecision, KindLesson:
		return true
	}
	return false
}

// MaxTextRunes bounds one note. Extraction is asked for shorter notes;
// the limit keeps a model from writing an essay into the store.
const MaxTextRunes = 500

// MaxTags bounds the tags on one note.
const MaxTags = 6

// Record is one stored note.
type Record struct {
	ID     string   `json:"id"`
	Scope  Scope    `json:"scope"`
	Kind   Kind     `json:"kind"`
	Text   string   `json:"text"`
	Tags   []string `json:"tags,omitempty"`
	Source string   `json:"source,omitempty"`
	// CreatedAt is when the note was written. It drives ranking decay.
	CreatedAt time.Time `json:"created_at"`
	// ExpiresAt, when set, hides the note after that moment without
	// rewriting anything at write time. It is also cleaned up of the
	// file when the scope is loaded.
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// Expired reports whether the note is past its expiry at now.
func (r Record) Expired(now time.Time) bool {
	return r.ExpiresAt != nil && !now.Before(*r.ExpiresAt)
}

// prepare validates a record and fills its defaults. The returned record
// is what gets stored.
func prepare(rec Record, now time.Time) (Record, error) {
	if rec.Scope == "" {
		rec.Scope = ScopeProject
	}
	if !rec.Scope.Valid() {
		return Record{}, fmt.Errorf("memory: unknown scope %q", rec.Scope)
	}
	if rec.Kind == "" {
		rec.Kind = KindFact
	}
	if !rec.Kind.Valid() {
		return Record{}, fmt.Errorf("memory: unknown kind %q", rec.Kind)
	}
	rec.Text = strings.TrimSpace(rec.Text)
	if rec.Text == "" {
		return Record{}, fmt.Errorf("memory: text is required")
	}
	if utf8.RuneCountInString(rec.Text) > MaxTextRunes {
		return Record{}, fmt.Errorf("memory: text is longer than %d characters", MaxTextRunes)
	}
	if LooksSensitive(rec.Text) {
		return Record{}, fmt.Errorf("memory: refusing to store what looks like a credential or secret")
	}
	rec.Tags = normalizeTags(rec.Tags)
	rec.Source = strings.TrimSpace(rec.Source)
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = now.UTC()
	} else {
		rec.CreatedAt = rec.CreatedAt.UTC()
	}
	if rec.ExpiresAt != nil {
		exp := rec.ExpiresAt.UTC()
		if !exp.After(rec.CreatedAt) {
			return Record{}, fmt.Errorf("memory: expires_at is not after created_at")
		}
		rec.ExpiresAt = &exp
	}
	if rec.ID == "" {
		rec.ID = newID()
	}
	return rec, nil
}

func normalizeTags(tags []string) []string {
	out := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		if utf8.RuneCountInString(tag) > 32 {
			tag = string([]rune(tag)[:32])
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, tag)
		if len(out) >= MaxTags {
			break
		}
	}
	return out
}

// newID returns a short random identifier. It is not a hash of the text:
// two notes may say the same thing in different scopes.
func newID() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("m_%d", time.Now().UnixNano())
	}
	return "m_" + hex.EncodeToString(buf[:])
}

// textHash is the dedupe key for one scope: case and whitespace folded.
func textHash(text string) string {
	sum := sha256.Sum256([]byte(normalizedText(text)))
	return hex.EncodeToString(sum[:])
}

func normalizedText(text string) string {
	return strings.Join(strings.Fields(strings.ToLower(text)), " ")
}

// sensitivePatterns catch the credential shapes most likely to appear in
// a conversation. A note that matches one is refused rather than stored:
// forgetting a leaked key is harder than not writing it.
var sensitivePatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\b(?:sk|pk|rk)-[A-Za-z0-9_-]{16,}\b`),
	regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`),
	regexp.MustCompile(`(?i)\b(?:api[_-]?key|access[_-]?token|secret[_-]?key|password)\s*[:=]\s*\S{8,}`),
}

// LooksSensitive reports whether text contains a credential-shaped value.
func LooksSensitive(text string) bool {
	for _, re := range sensitivePatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// EstimateTokens approximates the prompt cost of a note: one token per
// CJK rune, one per four other characters. It is deliberately crude but
// stable, and it only decides how many notes fit a budget.
func EstimateTokens(text string) int {
	cjk, other := 0, 0
	for _, r := range text {
		if isCJK(r) {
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

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}
