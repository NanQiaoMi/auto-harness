package audit

import (
	"os"
	"strings"
	"testing"
)

// legacyPrunedLog writes a log and then removes its oldest generations
// without any prune entry: exactly the shape a keep_files run left behind
// before prune entries existed.
func legacyPrunedLog(t *testing.T, maxBytes int64, count, drop int) string {
	t.Helper()
	path := rotateAndClose(t, maxBytes, 0, count)
	files, err := logFiles(path)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(files) < drop+2 {
		t.Fatalf("%d files, cannot drop %d and still have a chain", len(files), drop)
	}
	for _, file := range files[:drop] {
		if err := os.Remove(file.path); err != nil {
			t.Fatalf("remove %s: %v", file.path, err)
		}
	}
	return path
}

// TestLegacyPrunedLogNeedsTheSwitch is the compatibility case: a log pruned by
// an older release has no prune entry, so verification rejects it until the
// operator says that gap is expected.
func TestLegacyPrunedLogNeedsTheSwitch(t *testing.T) {
	path := legacyPrunedLog(t, 400, 12, 2)

	strict, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if strict.Valid {
		t.Fatalf("a gap with no prune entry must fail by default: %+v", strict)
	}
	if strict.Pruned {
		t.Fatalf("report = %+v, want no prune claim", strict)
	}
	if !strings.Contains(strict.Problem, "no prune record") {
		t.Fatalf("problem = %q, want it to name the missing prune record", strict.Problem)
	}

	legacy, err := VerifyWithOptions(path, VerifyOptions{AllowLegacyPrune: true})
	if err != nil {
		t.Fatalf("verify with allow-legacy-prune: %v", err)
	}
	if !legacy.Valid || !legacy.Pruned {
		t.Fatalf("report = %+v, want the legacy gap accepted as a prune", legacy)
	}
	if !legacy.LegacyPrune {
		t.Fatalf("report = %+v, want legacy_prune to say the gap has no entry", legacy)
	}
	if legacy.PruneSeq != 0 {
		t.Fatalf("prune_seq = %d, want 0: no entry exists", legacy.PruneSeq)
	}
	if legacy.FirstSeq != strict.FirstSeq {
		t.Fatalf("first_seq = %d, want %d", legacy.FirstSeq, strict.FirstSeq)
	}
}

// TestLegacyPrunedLogStaysAppendableAndHeals checks the upgrade path: opening
// a legacy pruned log must not stop audit logging, and the first prune under
// the new release writes an entry that accounts for the whole missing prefix.
func TestLegacyPrunedLogStaysAppendableAndHeals(t *testing.T) {
	path := legacyPrunedLog(t, 400, 12, 2)

	logger, err := OpenWithOptions(path, Options{MaxFileBytes: 400, KeepFiles: 1})
	if err != nil {
		t.Fatalf("open a legacy pruned log: %v", err)
	}
	logger.SetClock(rotationClock)
	writeEntries(t, logger, 6)
	if err := logger.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	report, err := Verify(path)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !report.Valid || !report.Pruned {
		t.Fatalf("report = %+v, want a valid pruned chain after the first prune", report)
	}
	if report.LegacyPrune {
		t.Fatalf("report = %+v, want the gap explained by an entry, not by the legacy flag", report)
	}
	record, ok := matchingPrune(t, path, report)
	if !ok {
		t.Fatal("the heal prune does not name the current head")
	}
	if report.PruneSeq != record.Entry.Seq {
		t.Fatalf("prune_seq = %d, want the matching entry %d", report.PruneSeq, record.Entry.Seq)
	}
}

// TestAllowLegacyPruneDoesNotCoverADeletedGeneration pins what the switch is
// not: it covers a log with no prune entry at all, never a log whose entries
// disagree with where the chain starts.
func TestAllowLegacyPruneDoesNotCoverADeletedGeneration(t *testing.T) {
	path := rotateAndClose(t, 600, 2, 40)
	before, err := Verify(path)
	if err != nil || !before.Valid {
		t.Fatalf("verify before deletion = %+v err = %v", before, err)
	}
	files, err := logFiles(path)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if err := os.Remove(files[0].path); err != nil {
		t.Fatalf("remove the retained head generation: %v", err)
	}

	report, err := VerifyWithOptions(path, VerifyOptions{AllowLegacyPrune: true})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if report.Valid {
		t.Fatalf("the switch must not accept a deleted generation: %+v", report)
	}
	if !strings.Contains(report.Problem, "do not cover") {
		t.Fatalf("problem = %q, want the prune entries to be named as not covering", report.Problem)
	}
}

// TestVerifyNamesThePruneEntry checks the report points at the entry that
// accounts for the gap, so an operator can read it with `harness audit tail`.
func TestVerifyNamesThePruneEntry(t *testing.T) {
	path := rotateAndClose(t, 600, 2, 40)
	report, err := Verify(path)
	if err != nil || !report.Valid || !report.Pruned {
		t.Fatalf("report = %+v err = %v", report, err)
	}
	record, ok := matchingPrune(t, path, report)
	if !ok {
		t.Fatal("no prune entry explains the head")
	}
	if report.PruneSeq != record.Entry.Seq {
		t.Fatalf("prune_seq = %d, want %d", report.PruneSeq, record.Entry.Seq)
	}
}
