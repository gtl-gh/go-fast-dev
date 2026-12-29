package xss

import (
	"strings"
	"testing"
)

func TestSanitizeHTMLAndStrict(t *testing.T) {
	dirty := `<p>Hello <b>world</b></p><script>alert(1)</script><img src=x onerror="alert(2)"><a href="javascript:alert(3)">bad</a><a href="https://example.com">ok</a>`
	clean := SanitizeHTML(dirty)
	if strings.Contains(clean, "<script") || strings.Contains(clean, "onerror") || strings.Contains(clean, "javascript:") {
		t.Fatalf("XSS payload survived sanitization: %q", clean)
	}
	if !strings.Contains(clean, "<b>world</b>") || !strings.Contains(clean, "https://example.com") {
		t.Fatalf("safe markup was stripped: %q", clean)
	}

	strict := SanitizeStrict(`<b>Hi</b><script>x</script>`)
	if strict != "Hi" {
		t.Fatalf("expected plain text 'Hi', got %q", strict)
	}
	if s := NewSanitizer(nil).Sanitize(`<script>bad</script>ok`); s != "ok" {
		t.Fatalf("unexpected default sanitizer output: %q", s)
	}
}
