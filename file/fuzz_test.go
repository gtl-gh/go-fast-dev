package file

import "testing"

func FuzzSanitizeFilename(f *testing.F) {
	f.Add("report.pdf")
	f.Add("CON.a.jpg")
	f.Add("a\n../../evil.txt\nb")
	f.Add("测试\u202Egpj.exe")

	var cfg Config
	cfg.SetDefaults()
	f.Fuzz(func(t *testing.T, name string) {
		_, _, _ = SanitizeFilename(name, &cfg)
	})
}
