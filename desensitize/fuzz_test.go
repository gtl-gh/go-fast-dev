package desensitize

import (
	"testing"
	"unicode/utf8"
)

func FuzzMaskSliderAndLog(f *testing.F) {
	f.Add("13800138000", 3, 4)
	f.Add("张😀三丰", 1, 1)
	f.Add("", 0, 0)
	f.Add("alice@example.com ts=1735440000123", -1, 10)

	f.Fuzz(func(t *testing.T, s string, p, suf int) {
		if !utf8.ValidString(s) {
			return
		}
		out := MaskSlider(s, p, suf)
		if !utf8.ValidString(out) {
			t.Fatalf("MaskSlider produced invalid UTF-8 for %q", s)
		}
		logOut := MaskLog(s)
		if !utf8.ValidString(logOut) {
			t.Fatalf("MaskLog produced invalid UTF-8 for %q", s)
		}
	})
}
