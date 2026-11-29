package service

import (
	"testing"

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
