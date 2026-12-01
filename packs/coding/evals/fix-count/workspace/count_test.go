package count

import "testing"

func TestCount(t *testing.T) {
	cases := []struct {
		items []string
		want  int
	}{
		{nil, 0},
		{[]string{"a"}, 1},
		{[]string{"a", "b", "c"}, 3},
	}
	for _, testCase := range cases {
		if got := Count(testCase.items); got != testCase.want {
			t.Fatalf("Count(%v) = %d, want %d", testCase.items, got, testCase.want)
		}
	}
}
