package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

var (
	ErrResetUserNotFound      = errors.New("reset account not found")
	ErrResetPasswordUnchanged = errors.New("new password matches current password")
)

func (s *DataService) ResetUserPassword(ctx context.Context, userID, password string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 17*time.Second)
	defer cancel()
	body, err := callServerInternal(ctx, s.ServerBaseURL, s.ServerInternalKey, "/internal/admin/users/password/reset",
		map[string]any{"userId": userID, "newPassword": password})
	if err != nil {
		var upstream *internalHTTPError
		if errors.As(err, &upstream) {
			switch upstream.Status {
			case http.StatusNotFound:
				return false, ErrResetUserNotFound
			case http.StatusConflict:
				return false, ErrResetPasswordUnchanged
			}
		}
		return false, errors.New("password reset service did not confirm success")
	}
	var result struct {
		Code int `json:"code"`
		Data struct {
			OK          bool `json:"ok"`
			IMLoggedOut bool `json:"imLoggedOut"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &result); err != nil || result.Code != 0 || !result.Data.OK {
		return false, errors.New("password reset service did not confirm success")
	}
	return result.Data.IMLoggedOut, nil
}
