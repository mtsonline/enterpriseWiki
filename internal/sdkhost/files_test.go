//go:build linux

package sdkhost

import (
	"strings"
	"testing"
)

// TestCheckFilePath: paths of a plugin's file area stay inside it: no
// absolute path, no "." or "..", no empty part, no backslash, no control
// character, valid UTF-8, at most 512 bytes and 32 parts.
func TestCheckFilePath(t *testing.T) {
	for _, ok := range []string{"a.txt", "boards/3/cover.png", "Grüße/über 100%_x.txt", strings.Repeat("a/", 31) + "b", strings.Repeat("x", 512)} {
		if err := CheckFilePath(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "/etc/passwd", "../x", "a/../b", "a/..", "./a", "a/./b", "a//b", "a/", `a\b`, "a\x00b", "a\nb", "\xff",
		strings.Repeat("a/", 32) + "b", strings.Repeat("x", 513)} {
		if err := CheckFilePath(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	if checkPrefix("") != nil || checkPrefix("boards/") != nil || checkPrefix("../") == nil {
		t.Error("prefixes")
	}
}
