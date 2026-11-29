package tags

import (
	"reflect"
	"testing"
)

func TestNormalize(t *testing.T) {
	got := Normalize([]string{"  Go ", "go", "", " CLI", "go", "cli "})
	want := []string{"go", "cli"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Normalize = %#v, want %#v", got, want)
	}
}

func TestNormalizeEmpty(t *testing.T) {
	for _, in := range [][]string{nil, {}, {"", "   "}} {
		if got := Normalize(in); len(got) != 0 {
			t.Fatalf("Normalize(%#v) = %#v, want empty", in, got)
		}
	}
}
