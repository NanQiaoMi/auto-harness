package sales

import (
	"reflect"
	"strings"
	"testing"
)

func TestSumByRegion(t *testing.T) {
	in := "region,amount\nEast,100\nWest,250\nEast,75\n,999\n"
	got, err := SumByRegion(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"East": 175, "West": 250}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SumByRegion = %#v, want %#v", got, want)
	}
}

func TestSumByRegionRejectsBadAmount(t *testing.T) {
	in := "region,amount\nEast,not-a-number\n"
	if _, err := SumByRegion(strings.NewReader(in)); err == nil {
		t.Fatal("want an error for a malformed amount")
	}
}

func TestSumByRegionRequiresColumns(t *testing.T) {
	if _, err := SumByRegion(strings.NewReader("name,total\nEast,1\n")); err == nil {
		t.Fatal("want an error for missing columns")
	}
}
