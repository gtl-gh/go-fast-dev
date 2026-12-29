package excel

import "testing"

func FuzzSanitizeExcelFormula(f *testing.F) {
	f.Add("=SUM(A1:A10)")
	f.Add("+cmd|' /C calc'!A0")
	f.Add("普通文本")
	f.Fuzz(func(t *testing.T, in string) {
		out := SanitizeExcelFormula(in)
		if len(in) > 0 && (in[0] == '=' || in[0] == '+' || in[0] == '-' || in[0] == '@') {
			if len(out) == 0 || out[0] != '\'' {
				t.Fatalf("formula injection not escaped: in=%q out=%q", in, out)
			}
		}
	})
}
