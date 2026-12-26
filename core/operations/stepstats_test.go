package operations

import (
	"slices"
	"testing"
)

// The names that go before files in progress tell the folders apart, and source paths end with
// them.
func TestPrefixOf(t *testing.T) {
	for _, c := range []struct{ srcs, want []string }{
		{[]string{"/x/A", "/x/B/"}, []string{"A/", "B/"}},
		{[]string{"/x/photos", "/y/photos"}, []string{"x/photos/", "y/photos/"}},
		{[]string{"one:photos", "two:photos"}, []string{"one:photos/", "two:photos/"}},
		{[]string{"one:", "two:", "/"}, []string{"one:", "two:", "/"}},
		{[]string{"/a/b", "/c/a/b"}, []string{"/a/b/", "c/a/b/"}},
	} {
		var p Plan
		for _, src := range c.srcs {
			p.Steps = append(p.Steps, Step{Op: OpMove, Src: src})
		}
		var got []string
		for i := range p.Steps {
			got = append(got, prefixOf(p, i, namesOf(p)))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%q: %q, want %q", c.srcs, got, c.want)
		}
	}
}
