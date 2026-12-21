package xstrings

import "testing"

func TestCompareNatural(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"key-1", "key-2", -1},
		{"key-2", "key-10", -1},
		{"key-10", "key-2", 1},
		{"key-1", "key-1", 0},
		{"key-1", "key-01", -1},
		{"key-01", "key-1", 1},
		{"key-0", "key-00", -1},
		{"key-2", "key-2a", -1},
		{"key-2a", "key-10a", -1},
		{"key-1", "key-a", -1},
		{"Key-1", "key-1", -1},
		{"", "key-1", -1},
		{"key-1", "", 1},
		{"", "", 0},
	}
	for _, tt := range tests {
		if got := CompareNatural(tt.a, tt.b); got != tt.want {
			t.Errorf("CompareNatural(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
		}
		if got := CompareNatural(tt.b, tt.a); got != -tt.want {
			t.Errorf("CompareNatural(%q, %q) = %d, want %d", tt.b, tt.a, got, -tt.want)
		}
	}
}
