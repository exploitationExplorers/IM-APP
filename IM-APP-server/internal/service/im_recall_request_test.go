package service

import (
	"testing"
	"time"

	"im-app-server/internal/models"
)

func TestMissingNativeSequenceIsNotAnInvalidRecallRequest(t *testing.T) {
	req := models.RecallMessageRequest{
		PeerType: "c2c", PeerID: "11111111-1111-4111-8111-111111111111",
		ClientMsgID: "client-1", Seq: 0,
	}
	if invalidRecallRequest(req) {
		t.Fatal("seq 0 must reach the lookup that fills the server sequence")
	}
	req.Seq = -1
	if !invalidRecallRequest(req) {
		t.Fatal("negative seq is invalid")
	}
	req.Seq = 0
	req.ClientMsgID = ""
	if !invalidRecallRequest(req) {
		t.Fatal("missing client message id is invalid")
	}
}

func TestRecallUnlimitedAgePreservesPermissions(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	old := now.Add(-365 * 24 * time.Hour).UnixMilli()
	tests := []struct {
		name, peer               string
		own                      bool
		operator, sender, reason string
		sendTime                 int64
		want                     error
	}{
		{"private own year old", "c2c", true, "", "", "", old, nil},
		{"group own year old", "group", true, "member", "member", "", old, nil},
		{"private other forbidden", "c2c", false, "", "", "reason", old, ErrIMRecallForbidden},
		{"member other forbidden", "group", false, "member", "member", "reason", old, ErrIMRecallForbidden},
		{"admin member allowed", "group", false, "admin", "member", "reason", old, nil},
		{"admin owner forbidden", "group", false, "admin", "owner", "reason", old, ErrIMRecallForbidden},
		{"admin admin forbidden", "group", false, "admin", "admin", "reason", old, ErrIMRecallForbidden},
		{"owner admin allowed", "group", false, "owner", "admin", "reason", old, nil},
		{"reason required", "group", false, "owner", "member", "", old, ErrIMRecallForbidden},
		{"missing message rejected", "c2c", true, "", "", "", 0, ErrIMMessageNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateRecallPermission(tt.peer, tt.own, tt.operator, tt.sender, tt.reason, tt.sendTime); err != tt.want {
				t.Fatalf("got %v, want %v", err, tt.want)
			}
		})
	}
}
