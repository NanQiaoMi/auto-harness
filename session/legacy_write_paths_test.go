package session

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"
)

// lastEntryOfType returns the last entry of a type in append order, which is
// the one a write just added, or nil.
func lastEntryOfType(s *Session, typ EntryType) *Entry {
	var found *Entry
	for _, e := range s.Tree().Entries() {
		if e.Type == typ {
			found = e
		}
	}
	return found
}

// legacyFirstWrite is one of the writes that used to reach writeRecord
// without calling ensureWritable: each is the first write after a v1
// session is loaded, so each is a call that has to run the migration.
type legacyFirstWrite struct {
	name string
	// call runs the write against a loaded session, targeting entryID.
	call func(s *Session, entryID string) error
	// check asserts the write reached the file and moved the leaf.
	check func(t *testing.T, reloaded *Session, entryID string)
}

// legacyFirstWrites covers SetLeaf, Compaction and AddBranchSummary: the
// three entry writers #44 missed.
func legacyFirstWrites() []legacyFirstWrite {
	return []legacyFirstWrite{
		{
			name: "set_leaf",
			call: func(s *Session, entryID string) error { return s.SetLeaf(entryID) },
			check: func(t *testing.T, reloaded *Session, entryID string) {
				t.Helper()
				e := lastEntryOfType(reloaded, EntryLeafPointer)
				if e == nil {
					t.Fatalf("the leaf pointer was not persisted: %+v", reloaded.Tree().Entries())
				}
				if e.LeafID != entryID {
					t.Fatalf("leaf pointer targets %q, want %q", e.LeafID, entryID)
				}
				if leaf := reloaded.CurrentLeaf(); leaf != entryID {
					t.Fatalf("current leaf = %q, want %q", leaf, entryID)
				}
			},
		},
		{
			name: "compaction",
			call: func(s *Session, entryID string) error {
				return s.Compaction("compacted context", entryID, 4242)
			},
			check: func(t *testing.T, reloaded *Session, entryID string) {
				t.Helper()
				e := lastEntryOfType(reloaded, EntryCompaction)
				if e == nil {
					t.Fatalf("the compaction entry was not persisted: %+v", reloaded.Tree().Entries())
				}
				if e.FirstKeptEntryID != entryID || e.TokensBefore != 4242 {
					t.Fatalf("compaction entry = %+v, want first kept %q and 4242 tokens", e, entryID)
				}
				if leaf := reloaded.CurrentLeaf(); leaf != e.ID {
					t.Fatalf("current leaf = %q, want the compaction entry %q", leaf, e.ID)
				}
			},
		},
		{
			name: "branch_summary",
			call: func(s *Session, entryID string) error {
				return s.AddBranchSummary(entryID, "the abandoned branch tried another fix")
			},
			check: func(t *testing.T, reloaded *Session, entryID string) {
				t.Helper()
				e := lastEntryOfType(reloaded, EntryBranchSummary)
				if e == nil {
					t.Fatalf("the branch summary was not persisted: %+v", reloaded.Tree().Entries())
				}
				if e.FromID != entryID || e.Summary == "" {
					t.Fatalf("branch summary entry = %+v, want from %q and a summary", e, entryID)
				}
				if leaf := reloaded.CurrentLeaf(); leaf != e.ID {
					t.Fatalf("current leaf = %q, want the summary entry %q", leaf, e.ID)
				}
			},
		},
	}
}

// TestLegacyV1SessionFirstWriteMigrates is the R5-4 regression: a v1
// session whose first write is SetLeaf, Compaction or AddBranchSummary used
// to append a tree entry to a session with no file handle, so the write
// failed with "invalid argument" and the entry stayed in the in-memory tree
// only. The write has to migrate the file first, and the migrated file has
// to load again with the entry present and the leaf where the user put it.
func TestLegacyV1SessionFirstWriteMigrates(t *testing.T) {
	for _, tc := range legacyFirstWrites() {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			id := "20260101-120000.000000020"
			original := legacyV1File(id)
			path := writeSessionFixture(t, dir, id, string(original))

			s, err := Load(dir, id)
			if err != nil {
				t.Fatalf("load v1: %v", err)
			}
			target := s.Tree().Entries()[0].ID
			if err := tc.call(s, target); err != nil {
				t.Fatalf("%s as the first write on a v1 session: %v", tc.name, err)
			}
			// The migration has to have replaced the file, keeping the v1
			// bytes in the backup, as every other first write does.
			if backup := readSessionFixture(t, path+".v1.bak"); !bytes.Equal(backup, original) {
				t.Fatalf("the v1 backup does not match the original:\n%s", backup)
			}
			if version := headerVersion(t, path); version != VersionTree {
				t.Fatalf("header version after the first write = %d, want %d", version, VersionTree)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			reloaded, err := Load(dir, id)
			if err != nil {
				t.Fatalf("load after the migrated first write: %v", err)
			}
			defer reloaded.Close()
			tc.check(t, reloaded, target)
			// The conversation that was in the v1 file is still there, even
			// when the write changes which branch is visible.
			var contents []string
			for _, e := range reloaded.Tree().Entries() {
				if e.Type == EntryMessage && e.Message != nil {
					contents = append(contents, e.Message.Content)
				}
			}
			if len(contents) != 2 || contents[0] != "first" || contents[1] != "second" {
				t.Fatalf("message entries after the migrated first write = %v, want [first second]", contents)
			}
		})
	}
}

// TestLegacyV1FirstWriteFailureLeavesMemoryUntouched injects a failure in the
// last step of the migration and checks the promise of the fix: the write
// reports the migration error and the in-memory tree is exactly what it was,
// so a session that cannot be written never looks ahead of its file.
func TestLegacyV1FirstWriteFailureLeavesMemoryUntouched(t *testing.T) {
	for _, tc := range legacyFirstWrites() {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			id := "20260101-120000.000000021"
			original := legacyV1File(id)
			path := writeSessionFixture(t, dir, id, string(original))

			s, err := Load(dir, id)
			if err != nil {
				t.Fatalf("load v1: %v", err)
			}
			defer s.Close()
			target := s.Tree().Entries()[0].ID
			entriesBefore := len(s.Tree().Entries())
			leafBefore := s.CurrentLeaf()

			restore := renameFile
			renameFile = func(oldpath, newpath string) error {
				if newpath != path {
					t.Fatalf("rename target = %q, want %q", newpath, path)
				}
				return errors.New("injected rename failure")
			}
			t.Cleanup(func() { renameFile = restore })

			err = tc.call(s, target)
			if err == nil {
				t.Fatalf("%s succeeded although the v1 file could not be migrated", tc.name)
			}
			if !strings.Contains(err.Error(), "v1 transcript was not migrated") {
				t.Fatalf("error does not report the failed migration: %v", err)
			}
			if !strings.Contains(err.Error(), "injected rename failure") {
				t.Fatalf("error does not carry the cause: %v", err)
			}
			if got := len(s.Tree().Entries()); got != entriesBefore {
				t.Fatalf("a failed first write left %d entries in memory, want %d", got, entriesBefore)
			}
			if got := s.CurrentLeaf(); got != leafBefore {
				t.Fatalf("a failed first write moved the leaf to %q, want %q", got, leafBefore)
			}
			if got := readSessionFixture(t, path); !bytes.Equal(got, original) {
				t.Fatalf("a failed first write changed the session file:\n%s", got)
			}
			if backup := readSessionFixture(t, path+".v1.bak"); !bytes.Equal(backup, original) {
				t.Fatalf("the v1 backup does not match the original:\n%s", backup)
			}

			// The failure is sticky for this session: the next write reports
			// the same error instead of retrying against the v1 file.
			if second := tc.call(s, target); second == nil {
				t.Fatalf("the second %s did not report the failed migration", tc.name)
			} else if !strings.Contains(second.Error(), "v1 transcript was not migrated") {
				t.Fatalf("the second write reports something else: %v", second)
			}
			if got := len(s.Tree().Entries()); got != entriesBefore {
				t.Fatalf("the second failed write left %d entries in memory, want %d", got, entriesBefore)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			// With rename working again a fresh load migrates and the same
			// write succeeds: the failed attempt left the file usable.
			renameFile = restore
			reloaded, err := Load(dir, id)
			if err != nil {
				t.Fatalf("load after a failed migration: %v", err)
			}
			defer reloaded.Close()
			freshTarget := reloaded.Tree().Entries()[0].ID
			if err := tc.call(reloaded, freshTarget); err != nil {
				t.Fatalf("%s after the cause was removed: %v", tc.name, err)
			}
			if err := reloaded.Close(); err != nil {
				t.Fatal(err)
			}
			again, err := Load(dir, id)
			if err != nil {
				t.Fatalf("load after the second migration: %v", err)
			}
			defer again.Close()
			tc.check(t, again, freshTarget)
		})
	}
}

// TestLegacyV1SetLeafUnknownEntryDoesNotMigrate keeps an unknown entry a
// plain caller error: SetLeaf resolves the target before it makes the file
// writable, so a mistyped /tree index does not rewrite a v1 transcript.
func TestLegacyV1SetLeafUnknownEntryDoesNotMigrate(t *testing.T) {
	dir := t.TempDir()
	id := "20260101-120000.000000022"
	original := legacyV1File(id)
	path := writeSessionFixture(t, dir, id, string(original))

	s, err := Load(dir, id)
	if err != nil {
		t.Fatalf("load v1: %v", err)
	}
	defer s.Close()

	err = s.SetLeaf("no-such-entry")
	if err == nil || !strings.Contains(err.Error(), "no such entry") {
		t.Fatalf("err = %v, want an unknown-entry error", err)
	}
	if got := readSessionFixture(t, path); !bytes.Equal(got, original) {
		t.Fatalf("an unknown leaf target rewrote the v1 file:\n%s", got)
	}
	if _, statErr := os.Stat(path + ".v1.bak"); statErr == nil {
		t.Fatal("an unknown leaf target produced a backup, so it migrated the file")
	}

	// A valid target still migrates on the first write.
	target := s.Tree().Entries()[0].ID
	if err := s.SetLeaf(target); err != nil {
		t.Fatalf("set a known leaf after the rejected one: %v", err)
	}
	if leaf := s.CurrentLeaf(); leaf != target {
		t.Fatalf("current leaf = %q, want %q", leaf, target)
	}
	if version := headerVersion(t, path); version != VersionTree {
		t.Fatalf("header version after the first write = %d, want %d", version, VersionTree)
	}
}
