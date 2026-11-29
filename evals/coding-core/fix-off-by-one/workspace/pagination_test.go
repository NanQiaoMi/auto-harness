package pagination

import (
	"reflect"
	"testing"
)

func TestPageMiddle(t *testing.T) {
	got := Page([]int{1, 2, 3, 4, 5}, 2, 2)
	want := []int{3, 4}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Page = %v, want %v", got, want)
	}
}

func TestPageLast(t *testing.T) {
	got := Page([]int{1, 2, 3, 4, 5}, 3, 2)
	want := []int{5}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Page = %v, want %v", got, want)
	}
}
