package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"im-app-server/internal/media"
	"im-app-server/internal/models"
)

type ForwardMediaRepository interface {
	Get(context.Context, string, string) (models.ForwardMessageSnapshot, error)
	Save(context.Context, string, string, models.ForwardMessageSnapshot) (models.ForwardMessageSnapshot, error)
}

// ForwardMediaAssetRepository resolves files created by the business upload
// flow.  Those files already have a stable URL and must not be copied again
// merely because a message is being forwarded.
type ForwardMediaAssetRepository interface {
	FindReadyByID(context.Context, string) (models.FileObject, error)
}

type ForwardMediaArchiver interface {
	PreserveForward(context.Context, string, string, string) (string, error)
}

type ForwardArchiveRepository interface {
	GetTaskForWorker(context.Context, string) (models.ForwardTask, error)
	ArchiveMedia(context.Context, models.ForwardTask, models.ForwardMessageSnapshot) error
}

type ForwardMediaService struct {
	Repo  ForwardMediaRepository
	Media ForwardMediaArchiver
	Guard FavoriteGuard
	Files ForwardMediaAssetRepository
}

var ErrForwardMedia = errors.New("转发媒体副本保存失败，请稍后重试")

// Preserve is shared by queue submission, legacy queue retries, direct SDK
// forwarding and quote replies. Only the authenticated owner's cache is read.
func (s *ForwardMediaService) Preserve(ctx context.Context, uid string, snapshot models.ForwardMessageSnapshot) (models.ForwardMessageSnapshot, error) {
	if err := validateForwardSnapshot(snapshot); err != nil {
		return models.ForwardMessageSnapshot{}, err
	}
	if err := media.ValidateForwardContent(ctx, snapshot.ContentType, string(snapshot.Content)); err != nil {
		return models.ForwardMessageSnapshot{}, fmt.Errorf("%w: incomplete media snapshot", ErrForwardInvalidRequest)
	}
	// Newer clients put the business upload file ID in PictureInfo.uuid.  The
	// corresponding object is already durable, so forwarding can reuse its URL
	// directly.  Older OpenIM messages have no such ID and continue through the
	// legacy copy path below.
	if reused, ok := s.reuseUploadedImage(ctx, uid, snapshot); ok {
		return reused, nil
	}
	if reused, ok := s.reuseNestedUploads(ctx, snapshot); ok {
		return reused, nil
	}
	urls, err := forwardMediaURLs(ctx, snapshot)
	if err != nil {
		return models.ForwardMessageSnapshot{}, fmt.Errorf("%w: invalid media snapshot", ErrForwardInvalidRequest)
	}
	if len(urls) == 0 {
		return snapshot, nil
	}
	if s == nil || s.Repo == nil || s.Media == nil {
		return models.ForwardMessageSnapshot{}, ErrForwardMedia
	}
	// UseNumber retains 64-bit native IDs. Canonical map order avoids duplicate
	// copies merely because JSON properties were serialized in a different order.
	decoder := json.NewDecoder(bytes.NewReader(snapshot.Content))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return models.ForwardMessageSnapshot{}, ErrForwardInvalidRequest
	}
	canonical, err := json.Marshal(struct {
		Type    int `json:"type"`
		Content any `json:"content"`
	}{snapshot.ContentType, value})
	if err != nil {
		return models.ForwardMessageSnapshot{}, ErrForwardInvalidRequest
	}
	digest := sha256.Sum256(canonical)
	hash := hex.EncodeToString(digest[:])
	var result models.ForwardMessageSnapshot
	action := func(ctx context.Context) error {
		existing, err := s.Repo.Get(ctx, uid, hash)
		if err == nil {
			result = existing
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		content, err := s.Media.PreserveForward(ctx, uid, hash, string(snapshot.Content))
		if err != nil {
			return ErrForwardMedia // No URLs, credentials or source details in errors.
		}
		archived := models.ForwardMessageSnapshot{ContentType: snapshot.ContentType, Content: json.RawMessage(content)}
		if err := validateForwardSnapshot(archived); err != nil {
			return ErrForwardMedia
		}
		if err := media.ValidateForwardContent(ctx, archived.ContentType, content); err != nil {
			return ErrForwardMedia
		}
		result, err = s.Repo.Save(ctx, uid, hash, archived)
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	if s.Guard != nil {
		err = s.Guard.WithShared(ctx, action)
	} else {
		err = action(ctx)
	}
	if err != nil {
		return models.ForwardMessageSnapshot{}, ErrForwardMedia
	}
	return result, nil
}

func (s *ForwardMediaService) reuseUploadedImage(ctx context.Context, uid string, snapshot models.ForwardMessageSnapshot) (models.ForwardMessageSnapshot, bool) {
	if s == nil || s.Files == nil || snapshot.ContentType != 102 {
		return models.ForwardMessageSnapshot{}, false
	}
	var body map[string]any
	if err := json.Unmarshal(snapshot.Content, &body); err != nil {
		return models.ForwardMessageSnapshot{}, false
	}
	source, ok := objectField(body, "sourcePicture", "SourcePicture")
	if !ok {
		return models.ForwardMessageSnapshot{}, false
	}
	assetID := stringField(source, "uuid", "UUID", "uuID")
	if assetID == "" {
		return models.ForwardMessageSnapshot{}, false
	}
	sourceURL := stringField(source, "url", "URL")
	if sourceURL == "" {
		return models.ForwardMessageSnapshot{}, false
	}
	// A forwarded message may reference an image uploaded by another member.
	// The opaque ID comes from the source message; only a completed image asset
	// can be reused, and the URL always comes from the server-side file record.
	// Requiring the message URL to match prevents a forged ID from exposing an
	// unrelated file's canonical URL.
	file, err := s.Files.FindReadyByID(ctx, assetID)
	if err != nil || file.Status != "ready" || file.Purpose != "image" || file.URL == "" || sourceURL != file.URL {
		return models.ForwardMessageSnapshot{}, false
	}
	for _, name := range []string{"sourcePicture", "SourcePicture", "bigPicture", "BigPicture", "snapshotPicture", "SnapshotPicture"} {
		if picture, exists := objectField(body, name); exists {
			wroteURL := false
			for key := range picture {
				if strings.EqualFold(key, "url") {
					picture[key] = file.URL
					wroteURL = true
				}
			}
			if !wroteURL {
				picture["url"] = file.URL
			}
			if _, hasUUID := picture["uuid"]; !hasUUID {
				picture["uuid"] = assetID
			}
			body[name] = picture
		}
	}
	content, err := json.Marshal(body)
	if err != nil || media.ValidateForwardContent(ctx, snapshot.ContentType, string(content)) != nil {
		return models.ForwardMessageSnapshot{}, false
	}
	return models.ForwardMessageSnapshot{ContentType: snapshot.ContentType, Content: content}, true
}

// reuseNestedUploads applies the same already-uploaded image shortcut inside
// quotes and merged messages. Those snapshots are not content type 102, so the
// top-level check never sees the picture uuid and otherwise downloads the URL.
func (s *ForwardMediaService) reuseNestedUploads(ctx context.Context, snapshot models.ForwardMessageSnapshot) (models.ForwardMessageSnapshot, bool) {
	if s == nil || s.Files == nil || (snapshot.ContentType != 106 && snapshot.ContentType != 107 && snapshot.ContentType != 114) {
		return models.ForwardMessageSnapshot{}, false
	}
	var body any
	if err := json.Unmarshal(snapshot.Content, &body); err != nil {
		return models.ForwardMessageSnapshot{}, false
	}
	known := map[string]struct{}{}
	rewritten, ok := rewriteDurablePictures(ctx, s, body, known)
	if !ok {
		return models.ForwardMessageSnapshot{}, false
	}
	content, err := json.Marshal(rewritten)
	if err != nil {
		return models.ForwardMessageSnapshot{}, false
	}
	candidate := models.ForwardMessageSnapshot{ContentType: snapshot.ContentType, Content: content}
	urls, err := forwardMediaURLs(ctx, candidate)
	if err != nil || len(urls) == 0 {
		return models.ForwardMessageSnapshot{}, false
	}
	for _, raw := range urls {
		if _, exists := known[raw]; !exists {
			return models.ForwardMessageSnapshot{}, false
		}
	}
	if media.ValidateForwardContent(ctx, candidate.ContentType, string(content)) != nil {
		return models.ForwardMessageSnapshot{}, false
	}
	return candidate, true
}

func rewriteDurablePictures(ctx context.Context, s *ForwardMediaService, value any, known map[string]struct{}) (any, bool) {
	switch value := value.(type) {
	case map[string]any:
		changed := rewritePictureElement(ctx, s, value, known)
		for key, child := range value {
			next, ok := rewriteDurablePictures(ctx, s, child, known)
			if ok {
				value[key] = next
				changed = true
			}
		}
		return value, changed
	case []any:
		changed := false
		for i, child := range value {
			next, ok := rewriteDurablePictures(ctx, s, child, known)
			if ok {
				value[i] = next
				changed = true
			}
		}
		return value, changed
	case string:
		trimmed := strings.TrimSpace(value)
		if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
			return value, false
		}
		var nested any
		if json.Unmarshal([]byte(trimmed), &nested) != nil {
			return value, false
		}
		next, ok := rewriteDurablePictures(ctx, s, nested, known)
		if !ok {
			return value, false
		}
		encoded, err := json.Marshal(next)
		if err != nil {
			return value, false
		}
		return string(encoded), true
	default:
		return value, false
	}
}

func rewritePictureElement(ctx context.Context, s *ForwardMediaService, body map[string]any, known map[string]struct{}) bool {
	source, ok := objectField(body, "sourcePicture", "SourcePicture")
	if !ok {
		return false
	}
	assetID := stringField(source, "uuid", "UUID", "uuID")
	sourceURL := stringField(source, "url", "URL")
	if assetID == "" || sourceURL == "" {
		return false
	}
	file, err := s.Files.FindReadyByID(ctx, assetID)
	if err != nil || file.Status != "ready" || file.Purpose != "image" || file.URL == "" || sourceURL != file.URL {
		return false
	}
	for _, name := range []string{"sourcePicture", "SourcePicture", "bigPicture", "BigPicture", "snapshotPicture", "SnapshotPicture"} {
		picture, exists := objectField(body, name)
		if !exists {
			continue
		}
		wroteURL := false
		for key := range picture {
			if strings.EqualFold(key, "url") {
				picture[key] = file.URL
				wroteURL = true
			}
		}
		if !wroteURL {
			picture["url"] = file.URL
		}
		if _, hasUUID := picture["uuid"]; !hasUUID {
			if _, hasUUID = picture["UUID"]; !hasUUID {
				picture["uuid"] = assetID
			}
		}
		body[name] = picture
	}
	known[file.URL] = struct{}{}
	return true
}

func objectField(body map[string]any, names ...string) (map[string]any, bool) {
	for key, value := range body {
		for _, name := range names {
			if strings.EqualFold(key, name) {
				obj, ok := value.(map[string]any)
				if ok {
					return obj, true
				}
			}
		}
	}
	return nil, false
}

func stringField(body map[string]any, names ...string) string {
	for key, value := range body {
		for _, name := range names {
			if strings.EqualFold(key, name) {
				if text, ok := value.(string); ok {
					return strings.TrimSpace(text)
				}
			}
		}
	}
	return ""
}

func forwardMediaURLs(ctx context.Context, snapshot models.ForwardMessageSnapshot) ([]string, error) {
	if len(snapshot.Content) > media.MaxContentBytes {
		return nil, media.ErrContent
	}
	// Text and @ text links remain text. Quotes/merged messages can embed media.
	switch snapshot.ContentType {
	case 102, 103, 104, 105, 106, 107, 114:
	default:
		return nil, nil
	}
	var urls []string
	_, _, err := media.RewriteForward(ctx, string(snapshot.Content), func(_ context.Context, raw string) (string, error) {
		urls = append(urls, raw)
		return raw, nil
	})
	if err == nil && snapshot.ContentType >= 102 && snapshot.ContentType <= 105 && len(urls) == 0 {
		err = media.ErrContent // Local-only media must never be marked protected.
	}
	return urls, err
}

// EnsureTask compensates unarchived persisted tasks before any target sends.
// An archive failure leaves the original snapshot/flag unchanged for retry.
func (s *ForwardMediaService) EnsureTask(ctx context.Context, repo ForwardArchiveRepository, task models.ForwardTask) (models.ForwardTask, error) {
	if task.MediaArchived {
		return task, nil
	}
	snapshot, err := s.Preserve(ctx, task.UserID, task.SourceSnapshot)
	if err != nil {
		return models.ForwardTask{}, err
	}
	if err = repo.ArchiveMedia(ctx, task, snapshot); err != nil {
		current, readErr := repo.GetTaskForWorker(ctx, task.ID)
		if readErr == nil && current.MediaArchived {
			return current, nil
		}
		return models.ForwardTask{}, err
	}
	task.SourceSnapshot, task.MediaArchived = snapshot, true
	return task, nil
}
