package calc

import "testing"

func TestSum(t *testing.T) {
	cases := []struct {
		name   string
		values []int
		want   int
	}{
		{name: "several", values: []int{1, 2, 3}, want: 6},
		{name: "empty", values: nil, want: 0},
		{name: "negative", values: []int{-2, 5}, want: 3},
	}
	for _, tc := range cases {
		if got := Sum(tc.values); got != tc.want {
			t.Errorf("%s: Sum(%v) = %d, want %d", tc.name, tc.values, got, tc.want)
		}
	}
}
