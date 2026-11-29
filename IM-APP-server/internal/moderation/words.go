package moderation

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode"
)

// ErrForbiddenContent 是后台敏感词命中后的固定文案。客户端只认这一句，避免把 SDK 原文展示出来。
var ErrForbiddenContent = errors.New("内容违规，无法发送")

// Word 是一条启用中的敏感词。
type Word struct {
	Text     string
	Category string
}

// Fold 去掉空白和零宽字符并转小写，避免用空格或零宽字符把敏感词拆开。
func Fold(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || r == '\u200b' || r == '\u200c' || r == '\u200d' || r == '\ufeff' || r == '\u2060' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Hit 返回被包含的最长敏感词。
func Hit(text string, words []Word) (Word, bool) {
	hay := Fold(text)
	if hay == "" {
		return Word{}, false
	}
	best := 0
	var found Word
	for _, word := range words {
		needle := Fold(word.Text)
		if needle == "" || !strings.Contains(hay, needle) || len(needle) <= best {
			continue
		}
		best = len(needle)
		found = word
	}
	return found, best > 0
}

// MessageText 抽出消息里会展示给对方的文字。图片地址和用户 ID 不参与匹配。
func MessageText(raw json.RawMessage) string {
	var parts []string
	walkMessage(bytes.TrimSpace(raw), &parts, true)
	return strings.Join(parts, "\n")
}

func walkMessage(raw json.RawMessage, parts *[]string, top bool) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return
	}
	switch raw[0] {
	case '{':
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			return
		}
		for key, value := range obj {
			if textField(key) {
				if s, ok := jsonString(value); ok {
					*parts = append(*parts, s)
					continue
				}
			}
			walkMessage(bytes.TrimSpace(value), parts, false)
		}
	case '[':
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil {
			return
		}
		for _, item := range items {
			walkMessage(bytes.TrimSpace(item), parts, false)
		}
	case '"':
		s, ok := jsonString(raw)
		if !ok {
			return
		}
		trimmed := strings.TrimSpace(s)
		if top && (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) {
			walkMessage(json.RawMessage(trimmed), parts, false)
			return
		}
		if top {
			*parts = append(*parts, s)
		}
	}
}

func textField(key string) bool {
	switch strings.ToLower(key) {
	case "content", "text", "filename":
		return true
	default:
		return false
	}
}

func jsonString(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}
