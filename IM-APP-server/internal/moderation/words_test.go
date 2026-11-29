package moderation

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSensitiveWordHitIgnoresSpacingAndCase(t *testing.T) {
	words := []Word{{Text: "风云国际", Category: "ad"}, {Text: "FY", Category: "ad"}}
	got, ok := Hit("今晚 风\u200b云国际 开业", words)
	if !ok || got.Text != "风云国际" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
	got, ok = Hit("visit fy789", words)
	if !ok || got.Text != "FY" {
		t.Fatalf("case fold got %+v ok=%v", got, ok)
	}
	if _, ok := Hit("普通问候", words); ok {
		t.Fatal("unrelated text matched")
	}
}

func TestMessageTextReadsNestedTextAndFileName(t *testing.T) {
	raw := json.RawMessage(`{"text":"来看 风云国际","quoteMessage":{"content":"旧广告"},"fileName":"海报.jpg","sourceUrl":"https://example.test/a.jpg"}`)
	got := MessageText(raw)
	for _, part := range []string{"来看 风云国际", "旧广告", "海报.jpg"} {
		if !strings.Contains(got, part) {
			t.Fatalf("missing %q in %q", part, got)
		}
	}
	if strings.Contains(got, "example.test") {
		t.Fatalf("url leaked into text: %q", got)
	}
	encoded := json.RawMessage(`"{\"content\":\"风云国际\"}"`)
	if MessageText(encoded) != "风云国际" {
		t.Fatalf("encoded content = %q", MessageText(encoded))
	}
}
