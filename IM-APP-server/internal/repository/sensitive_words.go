package repository

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"im-app-server/internal/moderation"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SensitiveWords 读取后台敏感词。词库暂时读不到时放行，避免一次库故障把全部消息挡住。
type SensitiveWords struct {
	DB    *pgxpool.Pool
	mu    sync.Mutex
	words []moderation.Word
	until time.Time
}

// Reject 命中启用词时记录一条拦截并返回固定违规错误。
func (s *SensitiveWords) Reject(ctx context.Context, userID, field, text string) error {
	if s == nil || s.DB == nil || strings.TrimSpace(text) == "" {
		return nil
	}
	words, err := s.active(ctx)
	if err != nil {
		log.Printf("sensitive words: %v", err)
		return nil
	}
	word, ok := moderation.Hit(text, words)
	if !ok {
		return nil
	}
	s.record(ctx, userID, field, text, word)
	return moderation.ErrForbiddenContent
}

func (s *SensitiveWords) active(ctx context.Context) ([]moderation.Word, error) {
	s.mu.Lock()
	if time.Now().Before(s.until) {
		words := s.words
		s.mu.Unlock()
		return words, nil
	}
	s.mu.Unlock()
	rows, err := s.DB.Query(ctx, `
		SELECT word, COALESCE(category, '')
		FROM sensitive_words
		WHERE status = 'active' AND btrim(word) <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	words := make([]moderation.Word, 0)
	for rows.Next() {
		var word moderation.Word
		if err := rows.Scan(&word.Text, &word.Category); err != nil {
			return nil, err
		}
		words = append(words, word)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.words = words
	s.until = time.Now().Add(20 * time.Second)
	s.mu.Unlock()
	return words, nil
}

func (s *SensitiveWords) record(ctx context.Context, userID, field, text string, word moderation.Word) {
	runes := []rune(text)
	if len(runes) > 500 {
		text = string(runes[:500])
	}
	id := ""
	if _, err := uuid.Parse(userID); err == nil {
		id = userID
	}
	_, err := s.DB.Exec(ctx, `
		INSERT INTO moderation_hits(user_id, field, content, matched_word, category, disposition)
		VALUES(NULLIF($1, '')::uuid, $2, $3, $4, $5, 'intercept')`,
		id, field, text, word.Text, word.Category)
	if err != nil {
		log.Printf("moderation hit: %v", err)
	}
}
