package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The prune wire format is spelled out here rather than imported from the
// package: these tests have to compile and fail against a tree that has no
// prune support at all, which is what the pre-fix run uses.
const (
	pruneKind   = "audit"
	pruneAction = "prune"
)

// pruneClaim is the decoded detail of a prune entry.
type pruneClaim struct {
	Files     int    `json:"files"`
	FirstFile string `json:"first_file"`
	LastFile  string `json:"last_file"`
	FirstSeq  int64  `json:"first_seq"`
	LastSeq   int64  `json:"last_seq"`
	LastHash  string `json:"last_hash"`
}

// parsePruneClaim decodes a prune entry's detail.
func parsePruneClaim(text string) (pruneClaim, bool) {
	var claim pruneClaim
	if err := json.Unmarshal([]byte(text), &claim); err != nil {
		return pruneClaim{}, false
	}
	if claim.LastSeq < 1 || claim.LastHash == "" {
		return pruneClaim{}, false
	}
	return claim, true
}

// rotateAndClose writes count entries through a rotating logger and returns
// the log's path.
func rotateAndClose(t *testing.T, maxBytes int64, keep, count int) string {
	t.Helper()
	logger, path := openRotating(t, maxBytes, keep)
	writeEntries(t, logger, count)
	if err := logger.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	return path
}

// pruneRecord is one audit entry that claims a prune, with the detail decoded
// and the file it lives in.
type pruneRecord struct {
	Entry Entry
	File  string
	Claim pruneClaim
}

// isPrune reports whether an entry claims a prune.
func isPrune(entry Entry) bool {
	return entry.Kind == pruneKind && entry.Action == pruneAction
}

// pruneRecords returns every parseable prune entry of a log, oldest first.
func pruneRecords(t *testing.T, path string) []pruneRecord {
	t.Helper()
	files, err := logFiles(path)
	if err != nil {
		t.Fatalf("list %s: %v", path, err)
	}
	var found []pruneRecord
	for _, file := range files {
		for _, entry := range fileEntries(t, file.path) {
			if !isPrune(entry) {
				continue
			}
			claim, ok := parsePruneClaim(entry.Detail)
			if !ok {
				t.Fatalf("prune entry %d has a detail that does not parse: %q", entry.Seq, entry.Detail)
			}
			found = append(found, pruneRecord{Entry: entry, File: file.path, Claim: claim})
		}
	}
	return found
}

// matchingPrune returns the prune entry that explains a retained head: the
// record whose last removed entry is the one the head names in prev.
func matchingPrune(t *testing.T, path string, report Report) (pruneRecord, bool) {
	t.Helper()
	if len(report.Files) == 0 {
		t.Fatalf("report lists no files: %+v", report)
	}
	head := fileEntries(t, report.Files[0])
	if len(head) == 0 {
		t.Fatalf("the oldest retained file %s is empty", report.Files[0])
	}
	for _, record := range pruneRecords(t, path) {
		if record.Claim.LastSeq == head[0].Seq-1 && record.Claim.LastHash == head[0].Prev {
			return record, true
		}
	}
	return pruneRecord{}, false
}

// TestDeletedGenerationWithoutPruneRecordFailsVerification is the R5-2
// finding: KeepFiles=0 keeps every generation, so a removed file is not a
// prune. Before prune entries existed, verify called that a normal cleanup and
// stayed green.
func TestDeletedGenerationWithoutPruneRecordFailsVerification(t *testing.T) {
	path := rotateAndClose(t, 400, 0, 12)
	files, err := logFiles(path)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(files) < 3 {
		t.Fatalf("expected several generations, got %d", len(files))
	}
	if err := os.Remove(files[0].path); err != nil {
		t.Fatalf("remove the oldest generation: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if report.Valid {
		t.Fatalf("a deleted generation without a prune entry must not verify: %+v", report)
	}
	if report.Pruned {
		t.Fatalf("verify claimed a prune that never happened: %+v", report)
	}
	head := fileEntries(t, report.Files[0])
	if len(head) == 0 {
		t.Fatalf("the oldest retained file %s is empty", report.Files[0])
	}
	if report.BrokenFile != report.Files[0] || report.BrokenAt != head[0].Seq {
		t.Fatalf("broken at %s:%d, want %s:%d", report.BrokenFile, report.BrokenAt, report.Files[0], head[0].Seq)
	}
	if !strings.Contains(report.Problem, "no prune record") {
		t.Fatalf("problem = %q, want it to name the missing prune record", report.Problem)
	}
}

// TestKeepFilesPruneIsRecordedInTheChain checks a normal prune still verifies
// and that the chain carries the entry that accounts for the gap.
func TestKeepFilesPruneIsRecordedInTheChain(t *testing.T) {
	path := rotateAndClose(t, 600, 2, 40)

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid || !report.Pruned {
		t.Fatalf("report = %+v, want a valid pruned chain", report)
	}
	if report.FirstSeq <= 1 {
		t.Fatalf("first_seq = %d, want a pruned head", report.FirstSeq)
	}
	if len(report.Files) != 3 {
		t.Fatalf("files = %v, want two retained generations plus the active file", report.Files)
	}
	head := fileEntries(t, report.Files[0])

	records := pruneRecords(t, path)
	if len(records) == 0 {
		t.Fatal("the chain records no prune, so the missing history is unexplained")
	}
	record, ok := matchingPrune(t, path, report)
	if !ok {
		t.Fatalf("no prune entry names seq %d / %q: %+v", head[0].Seq-1, head[0].Prev, records)
	}
	if record.Entry.Seq <= record.Claim.LastSeq {
		t.Fatalf("the prune entry is not after the range it removed: %+v", record)
	}
	if record.Claim.FirstSeq > record.Claim.LastSeq {
		t.Fatalf("prune range is inverted: %+v", record.Claim)
	}
	if record.Claim.Files < 1 || record.Claim.FirstFile == "" || record.Claim.LastFile == "" {
		t.Fatalf("prune entry does not name the removed files: %+v", record.Claim)
	}
	// Prune entries march forward with the head. Older entries fall out of
	// the retained generations along with the files they describe, so the
	// oldest surviving one need not start at entry 1.
	for index := 1; index < len(records); index++ {
		if records[index].Claim.LastSeq <= records[index-1].Claim.LastSeq {
			t.Fatalf("prune entries do not move forward: %+v", records)
		}
	}
}

// TestDeletingOneMoreGenerationAfterAPruneFails checks the entry cannot be
// reused: it names one specific range, so removing the next generation leaves
// a head it does not cover.
func TestDeletingOneMoreGenerationAfterAPruneFails(t *testing.T) {
	path := rotateAndClose(t, 600, 2, 40)
	before, err := Verify(path)
	if err != nil || !before.Valid {
		t.Fatalf("verify before deletion = %+v err = %v", before, err)
	}
	files, err := logFiles(path)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	// This is the generation the retained chain currently starts with.
	if err := os.Remove(files[0].path); err != nil {
		t.Fatalf("remove the retained head generation: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if report.Valid {
		t.Fatalf("removing a generation on top of a prune must fail: %+v", report)
	}
	if !strings.Contains(report.Problem, "do not cover") {
		t.Fatalf("problem = %q, want the prune entries to be named as not covering", report.Problem)
	}
	if report.Pruned {
		t.Fatalf("report = %+v, want no prune claim", report)
	}
}

// TestForgedPruneDetailIsCaught rewrites the recorded last_seq of a prune
// entry without recomputing its hash: the entry's own hash stops matching.
func TestForgedPruneDetailIsCaught(t *testing.T) {
	path := rotateAndClose(t, 600, 2, 40)
	before, err := Verify(path)
	if err != nil || !before.Valid {
		t.Fatalf("verify before the edit = %+v err = %v", before, err)
	}
	records := pruneRecords(t, path)
	if len(records) == 0 {
		t.Fatal("no prune entry to forge")
	}
	target := records[len(records)-1]

	data, err := os.ReadFile(target.File)
	if err != nil {
		t.Fatalf("read %s: %v", target.File, err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	edited := false
	for index, line := range lines {
		var entry Entry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("decode %s line %d: %v", target.File, index+1, err)
		}
		if entry.Seq != target.Entry.Seq {
			continue
		}
		claim, ok := parsePruneClaim(entry.Detail)
		if !ok {
			t.Fatalf("detail does not parse: %q", entry.Detail)
		}
		// Claim a different removed entry while keeping the old Hash: the
		// content no longer matches what the chain committed to.
		claim.LastSeq++
		encoded, err := json.Marshal(claim)
		if err != nil {
			t.Fatalf("encode detail: %v", err)
		}
		entry.Detail = string(encoded)
		forged, err := json.Marshal(entry)
		if err != nil {
			t.Fatalf("encode entry: %v", err)
		}
		lines[index] = string(forged)
		edited = true
	}
	if !edited {
		t.Fatalf("prune entry %d is not in %s", target.Entry.Seq, target.File)
	}
	if err := os.WriteFile(target.File, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write %s: %v", target.File, err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if report.Valid {
		t.Fatalf("a forged prune detail must break the chain: %+v", report)
	}
	if report.BrokenAt != target.Entry.Seq || report.BrokenFile != target.File {
		t.Fatalf("broken at %s:%d, want %s:%d", report.BrokenFile, report.BrokenAt, target.File, target.Entry.Seq)
	}
	if !strings.Contains(report.Problem, "hash") {
		t.Fatalf("problem = %q, want the hash check", report.Problem)
	}
}

// TestConcurrentRotationAndPruneKeepsTheChain reuses the two-logger setup from
// concurrent_test.go with pruning on: rotation and the prune entry both happen
// under the shared lock, so the surviving chain must still verify.
func TestConcurrentRotationAndPruneKeepsTheChain(t *testing.T) {
	requireFileLock(t)
	path := filepath.Join(t.TempDir(), "audit.jsonl")
	options := Options{MaxFileBytes: 900, KeepFiles: 2}
	first, err := OpenWithOptions(path, options)
	if err != nil {
		t.Fatalf("open first: %v", err)
	}
	defer first.Close()
	second, err := OpenWithOptions(path, options)
	if err != nil {
		t.Fatalf("open second: %v", err)
	}
	defer second.Close()

	const perLogger = 30
	appendConcurrently(t, perLogger, first, second)
	if err := first.Close(); err != nil {
		t.Fatalf("close first: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid {
		t.Fatalf("a rotated, pruned chain must verify: %+v", report)
	}
	if !report.Pruned {
		t.Fatalf("expected pruning under %d entries of churn: %+v", perLogger*2, report)
	}
	if len(report.Files) > options.KeepFiles+1 {
		t.Fatalf("files = %v, want at most %d", report.Files, options.KeepFiles+1)
	}

	// Every file still starts with the previous file's last hash, and the
	// oldest one starts from the hash the prune entry names.
	var prevHash string
	var prevSeq int64
	for index, file := range report.Files {
		entries := fileEntries(t, file)
		if len(entries) == 0 {
			t.Fatalf("file %d (%s) is empty", index, file)
		}
		if index == 0 {
			if entries[0].Seq != report.FirstSeq {
				t.Fatalf("file %d starts at seq %d, want %d", index, entries[0].Seq, report.FirstSeq)
			}
		} else if entries[0].Seq != prevSeq+1 || entries[0].Prev != prevHash {
			t.Fatalf("file %d starts at seq %d prev %q, want seq %d prev %q", index, entries[0].Seq, entries[0].Prev, prevSeq+1, prevHash)
		}
		prevHash = entries[len(entries)-1].Hash
		prevSeq = entries[len(entries)-1].Seq
	}
	if _, ok := matchingPrune(t, path, report); !ok {
		t.Fatal("no prune entry explains where the retained chain starts")
	}
}
