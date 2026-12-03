package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"
	"time"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// setClock pins the package clock for the duration of a test.
//
// Session IDs are derived from the clock, so a fixed clock is the only way to
// reproduce a host whose clock returns the same value for two consecutive
// calls: Windows' clock has a coarse resolution, and the CI failure it caused
// is a collision, not a logic error a normal run can be made to produce.
func setClock(t *testing.T, fn func() time.Time) {
	t.Helper()
	packageClockMu.Lock()
	previous := packageClock
	packageClock = fn
	packageClockMu.Unlock()
	t.Cleanup(func() {
		packageClockMu.Lock()
		packageClock = previous
		packageClockMu.Unlock()
	})
}

// setClockAt pins the package clock to one instant.
func setClockAt(t *testing.T, at time.Time) {
	t.Helper()
	setClock(t, func() time.Time { return at })
}

// idSuffixPattern is the shape a session ID must have after the collision fix:
// the historical timestamp prefix, then a fixed-width random suffix. The fixed
// width is what keeps plain string order equal to creation order.
var idSuffixPattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}\.[0-9]{9}-[0-9a-f]{16}$`)

// TestNewSessionTwiceInOneClockTick is the regression test for the Windows CI
// failure: a session is created, then a second one is created before the clock
// advances. The old timestamp-only ID made the second O_EXCL create fail with
// "file exists".
func TestNewSessionTwiceInOneClockTick(t *testing.T) {
	dir := t.TempDir()
	setClockAt(t, time.Date(2026, 12, 3, 11, 57, 42, 124821200, time.UTC))

	first, err := New(dir, "test-model")
	if err != nil {
		t.Fatalf("first session: %v", err)
	}
	firstID, firstPath := first.Meta.ID, first.Path
	if err := first.Close(); err != nil {
		t.Fatalf("close first session: %v", err)
	}

	second, err := New(dir, "test-model")
	if err != nil {
		t.Fatalf("second session created in the same clock tick: %v", err)
	}
	secondID, secondPath := second.Meta.ID, second.Path
	if err := second.Close(); err != nil {
		t.Fatalf("close second session: %v", err)
	}

	if firstID == secondID {
		t.Fatalf("two sessions share ID %q", firstID)
	}
	if firstPath == secondPath {
		t.Fatalf("two sessions share path %q", firstPath)
	}

	// Both files must be openable by the ID each session reports.
	for _, id := range []string{firstID, secondID} {
		loaded, err := Load(dir, id)
		if err != nil {
			t.Fatalf("load %s: %v", id, err)
		}
		if err := loaded.Close(); err != nil {
			t.Fatalf("close %s: %v", id, err)
		}
	}
}

// TestThousandSessionsInOneClockTick covers the concurrent-subagent case at
// scale: every session is created within the same tick, so uniqueness cannot
// come from the clock.
func TestThousandSessionsInOneClockTick(t *testing.T) {
	if testing.Short() {
		t.Skip("1000 sessions create and reload 1000 files")
	}
	dir := t.TempDir()
	setClockAt(t, time.Date(2026, 12, 3, 11, 57, 42, 124821200, time.UTC))

	const count = 1000
	ids := make([]string, 0, count)
	seen := make(map[string]struct{}, count)
	for i := 0; i < count; i++ {
		sess, err := New(dir, "test-model")
		if err != nil {
			t.Fatalf("session %d: %v", i, err)
		}
		if _, ok := seen[sess.Meta.ID]; ok {
			t.Fatalf("session %d reused ID %q", i, sess.Meta.ID)
		}
		seen[sess.Meta.ID] = struct{}{}
		ids = append(ids, sess.Meta.ID)
		if err := sess.Close(); err != nil {
			t.Fatalf("close session %d: %v", i, err)
		}
	}

	for i, id := range ids {
		loaded, err := Load(dir, id)
		if err != nil {
			t.Fatalf("load session %d (%s): %v", i, id, err)
		}
		if err := loaded.Close(); err != nil {
			t.Fatalf("close session %d (%s): %v", i, id, err)
		}
	}
}

// TestForkInTheSameClockTickAsSource is the "new session then fork it" case
// from the report: the fork is named before the clock advances, so the old ID
// scheme made it collide with the source file itself.
func TestForkInTheSameClockTickAsSource(t *testing.T) {
	dir := t.TempDir()
	setClockAt(t, time.Date(2026, 12, 3, 11, 57, 42, 124821200, time.UTC))

	src, err := New(dir, "test-model")
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	if err := src.Append(llm.Message{Role: llm.RoleUser, Content: "first question"}); err != nil {
		t.Fatalf("append: %v", err)
	}
	defer src.Close()

	first, err := Fork(src, ForkOptions{Dir: dir})
	if err != nil {
		t.Fatalf("first fork in the source's clock tick: %v", err)
	}
	firstID, firstPath := first.Meta.ID, first.Path
	if err := first.Close(); err != nil {
		t.Fatalf("close first fork: %v", err)
	}

	second, err := Clone(src, ForkOptions{Dir: dir})
	if err != nil {
		t.Fatalf("second fork in the source's clock tick: %v", err)
	}
	secondID, secondPath := second.Meta.ID, second.Path
	if err := second.Close(); err != nil {
		t.Fatalf("close second fork: %v", err)
	}

	if src.Meta.ID == firstID || firstID == secondID || src.Meta.ID == secondID {
		t.Fatalf("fork IDs are not distinct: source=%q first=%q second=%q", src.Meta.ID, firstID, secondID)
	}
	if src.Path == firstPath || firstPath == secondPath || src.Path == secondPath {
		t.Fatalf("fork paths are not distinct: source=%q first=%q second=%q", src.Path, firstPath, secondPath)
	}
}

// TestSessionIDFormat pins the new format: the historical timestamp prefix is
// unchanged and the random suffix has a fixed width.
func TestSessionIDFormat(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 3, 11, 57, 42, 124821200, time.UTC)
	setClockAt(t, at)

	sess, err := New(dir, "test-model")
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer sess.Close()

	if !idSuffixPattern.MatchString(sess.Meta.ID) {
		t.Fatalf("session ID %q does not match %s", sess.Meta.ID, idSuffixPattern)
	}
	if prefix := at.Format("20060102-150405.000000000"); sess.Meta.ID[:len(prefix)] != prefix {
		t.Errorf("timestamp prefix = %q, want %q", sess.Meta.ID[:len(prefix)], prefix)
	}
	// Old IDs stay loadable, so the new format must not be a superset that a
	// format check elsewhere could mistake for something else.
	if idSuffixPattern.MatchString("20261203-115742.123456789") {
		t.Error("the old timestamp-only ID matches the new format")
	}
}

// TestSessionIDsSortByCreationTime guards the "plain string order is still
// time order" property the session listing relies on: the timestamp is the
// fixed-width prefix, and the random suffix is fixed-width too.
func TestSessionIDsSortByCreationTime(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 3, 11, 57, 42, 124821200, time.UTC)
	times := []time.Time{
		base.AddDate(1, 0, 0), // a later year
		base,                  // the tick the others share
		base,
		base.Add(time.Microsecond),
		base.Add(time.Second),
		base.Add(time.Hour),
		base.AddDate(0, 1, 0),
	}
	var next int
	setClock(t, func() time.Time {
		if next >= len(times) {
			return times[len(times)-1]
		}
		at := times[next]
		next++
		return at
	})

	created := make(map[string]time.Time, len(times))
	ids := make([]string, 0, len(times))
	for i := range times {
		sess, err := New(dir, "test-model")
		if err != nil {
			t.Fatalf("session %d: %v", i, err)
		}
		if _, ok := created[sess.Meta.ID]; ok {
			t.Fatalf("session %d reused ID %q", i, sess.Meta.ID)
		}
		created[sess.Meta.ID] = sess.Meta.CreatedAt
		ids = append(ids, sess.Meta.ID)
		if err := sess.Close(); err != nil {
			t.Fatalf("close session %d: %v", i, err)
		}
	}

	sort.Strings(ids)
	for i := 1; i < len(ids); i++ {
		if created[ids[i]].Before(created[ids[i-1]]) {
			t.Errorf("ID %q (%s) sorts before %q (%s), but was created later",
				ids[i], created[ids[i]], ids[i-1], created[ids[i-1]])
		}
	}
}

// writeRawSession writes a minimal tree-format session file without going
// through New, so tests can produce IDs an earlier build wrote.
func writeRawSession(t *testing.T, dir, id string, at time.Time) {
	t.Helper()
	header := Header{Type: "session", Version: VersionTree, ID: id, Timestamp: at}
	data, err := json.Marshal(header)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), append(data, '\n'), 0o644); err != nil {
		t.Fatalf("write %s: %v", id, err)
	}
}

// TestLegacyTimestampIDSessionStillLoads covers the compatibility promise: a
// transcript written by a build that used only the timestamp is still loadable
// and appendable after the ID format changed.
func TestLegacyTimestampIDSessionStillLoads(t *testing.T) {
	dir := t.TempDir()
	const oldID = "20200101-000000.000000000"
	writeRawSession(t, dir, oldID, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))

	loaded, err := Load(dir, oldID)
	if err != nil {
		t.Fatalf("load old-format ID: %v", err)
	}
	if loaded.Meta.ID != oldID {
		t.Errorf("loaded ID = %q, want %q", loaded.Meta.ID, oldID)
	}
	if err := loaded.Append(llm.Message{Role: llm.RoleUser, Content: "written after the upgrade"}); err != nil {
		t.Fatalf("append to old-format session: %v", err)
	}
	if err := loaded.Close(); err != nil {
		t.Fatalf("close old-format session: %v", err)
	}

	reloaded, err := Load(dir, oldID)
	if err != nil {
		t.Fatalf("reload old-format ID: %v", err)
	}
	defer reloaded.Close()
	if len(reloaded.Messages) != 1 || reloaded.Messages[0].Content != "written after the upgrade" {
		t.Errorf("messages after reload = %+v", reloaded.Messages)
	}
}

// TestListMixedLegacyAndSuffixedIDs verifies the listing keeps sorting by
// creation time when old and new IDs are in the same directory.
func TestListMixedLegacyAndSuffixedIDs(t *testing.T) {
	dir := t.TempDir()
	const oldID = "20200101-000000.000000000"
	const middleID = "20210615-120000.000000000"
	writeRawSession(t, dir, oldID, time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC))
	writeRawSession(t, dir, middleID, time.Date(2021, 6, 15, 12, 0, 0, 0, time.UTC))

	setClockAt(t, time.Date(2026, 12, 3, 11, 57, 42, 124821200, time.UTC))
	fresh, err := New(dir, "test-model")
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	freshID := fresh.Meta.ID
	if err := fresh.Close(); err != nil {
		t.Fatalf("close new session: %v", err)
	}

	list, err := List(dir)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("listed %d sessions, want 3: %+v", len(list), list)
	}
	want := []string{freshID, middleID, oldID}
	for i, id := range want {
		if list[i].ID != id {
			t.Errorf("list[%d] = %q, want %q", i, list[i].ID, id)
		}
	}
}
