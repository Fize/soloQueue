package preview

import "testing"

func TestParseHost(t *testing.T) {
	cases := []struct {
		host   string
		id     string
		isPrev bool
	}{
		{"p-abcd2345.example.com", "abcd2345", true},
		{"P-ABCD2345.Example.com:443", "abcd2345", true},
		{"p-abcd2345.localhost:57647", "abcd2345", true},
		{"p-.example.com", "", true},
		{"p-whatever.other.org", "whatever", true},
		{"soloqueue.example.com", "", false},
		{"127.0.0.1:57647", "", false},
		{"localhost", "", false},
		{"preview.example.com", "", false},
		{"[::1]:57647", "", false},
	}
	for _, c := range cases {
		id, ok := ParseHost(c.host)
		if ok != c.isPrev || id != c.id {
			t.Errorf("ParseHost(%q) = %q, %v; want %q, %v", c.host, id, ok, c.id, c.isPrev)
		}
	}
}

func TestNewIDIsValid(t *testing.T) {
	for range 100 {
		if id := newID(); !validID(id) {
			t.Fatalf("newID() = %q is not valid", id)
		}
	}
	for _, bad := range []string{"", "abc", "abcd234!", "ABCD2345", "abcd23456", "abcd1234"} {
		if validID(bad) {
			t.Errorf("validID(%q) = true", bad)
		}
	}
}
