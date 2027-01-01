package config

import "testing"

func TestSessionNamesAreApart(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, c := range [][3]string{{"ida", "", "ida"}, {"ida", "b", "ida@b"}, {"ida", "B", "ida@%42"}, {"ida", "b/c", "ida@b%2fc"},
		{"ida/b", "", "ida%2fb"}, {"ida@b", "", "ida%40b"}, {"Ida", "", "%49da"}, {"a%2f", "", "a%252f"}, {"é", "", "%c3%a9"}} {
		got := SessionName(c[0], c[1])
		if got != c[2] || seen[got] {
			t.Errorf("%q for %q: %s, want %s and no other's", c[0], c[1], got, c[2])
		}
		seen[got] = true
	}
}
