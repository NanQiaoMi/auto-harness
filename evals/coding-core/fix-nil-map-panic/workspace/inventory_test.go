package inventory

import "testing"

func TestAddAndCount(t *testing.T) {
	inv := New()
	inv.Add("bolt", 2)
	inv.Add("bolt", 3)
	if got := inv.Count("bolt"); got != 5 {
		t.Fatalf("Count(bolt) = %d, want 5", got)
	}
	if got := inv.Count("missing"); got != 0 {
		t.Fatalf("Count(missing) = %d, want 0", got)
	}
}

func TestInventoriesAreIndependent(t *testing.T) {
	first := New()
	second := New()
	first.Add("nut", 1)
	if got := second.Count("nut"); got != 0 {
		t.Fatalf("second inventory Count(nut) = %d, want 0", got)
	}
}
