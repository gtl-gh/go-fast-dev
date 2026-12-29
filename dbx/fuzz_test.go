package dbx

import "testing"

func FuzzDecodeCursor(f *testing.F) {
	valid, err := EncodeCursor("created_at", SortDesc, int64(123456), "0190-abc")
	if err == nil {
		f.Add(valid)
	}
	f.Add("")
	f.Add("!!!")
	f.Add("e30")
	f.Add("eyJzYyI6ImlkOyBEUk9QIFRBQkxFIHVzZXJzIiwiZCI6IkRFU0MiLCJzdCI6InN0ciIsInN2IjoiMSIsInB0Ijoic3RyIiwicHYiOiIxIn0")

	f.Fuzz(func(t *testing.T, input string) {
		tok, _, _, err := DecodeCursor(input)
		if err == nil && tok == nil {
			t.Fatalf("DecodeCursor returned nil token without error for %q", input)
		}
	})
}
