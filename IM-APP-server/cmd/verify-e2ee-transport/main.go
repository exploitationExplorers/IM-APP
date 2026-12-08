// verify-e2ee-transport exercises the existing OpenIM client against a disposable
// local OpenIM. It receives sealed data on stdin and returns normalized history.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"slices"
	"time"

	"im-app-server/internal/config"
	"im-app-server/internal/im"
)

const (
	testOpenIMURL = "http://127.0.0.1:11002"
	baselineID    = "e2ee-smoke-text"
	baselineText  = "普通文字兼容测试"
)

type fixture struct {
	Sender    string          `json:"sender"`
	Recipient string          `json:"recipient"`
	Envelope  json.RawMessage `json:"envelope"`
}

func main() {
	secret := os.Getenv("E2EE_OPENIM_TEST_SECRET")
	if secret == "" {
		log.Fatal("set E2EE_OPENIM_TEST_SECRET for a disposable OpenIM at 127.0.0.1:11002")
	}
	var input fixture
	decoder := json.NewDecoder(io.LimitReader(os.Stdin, 32<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		log.Fatal("invalid smoke fixture")
	}
	client := im.NewClient(config.OpenIMConfig{APIURL: testOpenIMURL, AdminUser: "imAdmin", Secret: secret})
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	history, err := roundTrip(ctx, client, input)
	if err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(history); err != nil {
		log.Fatal(err)
	}
}

func roundTrip(ctx context.Context, client *im.Client, input fixture) ([]im.RecentMessage, error) {
	ids := []string{input.Sender, input.Recipient}
	for _, id := range ids {
		if _, err := im.BusinessIDFromUserID(id); err != nil {
			return nil, fmt.Errorf("invalid fixture account: %w", err)
		}
	}
	if input.Sender == input.Recipient {
		return nil, errors.New("fixture must use two different accounts")
	}
	slices.Sort(ids)
	conversation := "si_" + ids[0] + "_" + ids[1]
	var envelope struct {
		BusinessKey     string `json:"businessKey"`
		Version         int    `json:"version"`
		ConversationID  string `json:"conversationId"`
		MessageID       string `json:"messageId"`
		TranscriptHash  string `json:"transcriptHash"`
		PolicyRevision  int64  `json:"policyRevision"`
		ProtocolMessage string `json:"protocolMessage"`
	}
	if err := json.Unmarshal(input.Envelope, &envelope); err != nil ||
		envelope.BusinessKey != "e2ee_message" || envelope.Version != 1 ||
		envelope.ConversationID != conversation || envelope.MessageID == "" ||
		envelope.MessageID == baselineID || len(envelope.TranscriptHash) != 64 ||
		envelope.PolicyRevision <= 0 || envelope.ProtocolMessage == "" {
		return nil, errors.New("invalid smoke envelope")
	}

	if err := client.RegisterUsers(ctx, []im.User{
		{UserID: input.Sender, Nickname: "MLS Test Sender"},
		{UserID: input.Recipient, Nickname: "MLS Test Recipient"},
	}); err != nil {
		return nil, fmt.Errorf("register disposable users: %w", err)
	}
	if _, err := client.SendCustomC2CMessage(ctx, input.Sender, input.Recipient, envelope.MessageID,
		string(input.Envelope), "加密消息", ""); err != nil {
		return nil, fmt.Errorf("send MLS envelope: %w", err)
	}
	baseline, err := json.Marshal(map[string]string{"content": baselineText})
	if err != nil {
		return nil, err
	}
	if _, err := client.SendForwardMessage(ctx, input.Sender, input.Recipient, baselineID, 101, baseline); err != nil {
		return nil, fmt.Errorf("send compatibility text: %w", err)
	}

	// Delivery into sequenced history is asynchronous. Read as the recipient
	// without opening a WebSocket, and retry reads only.
	rangeToPull := []im.SeqRange{{ConversationID: conversation, Begin: 1, End: 2, Num: 2}}
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for {
		result, err := client.PullMessagesBySeqRanges(ctx, input.Recipient, rangeToPull)
		if err == nil {
			history := make([]im.RecentMessage, 0, 2)
			for _, raw := range result[conversation] {
				message, ok := im.NormalizeRecentMessage(raw)
				if ok && message.SendID == input.Sender && message.Seq > 0 &&
					(message.ClientMsgID == envelope.MessageID || message.ClientMsgID == baselineID) {
					history = append(history, message)
				}
			}
			if len(history) == 2 {
				return history, nil
			}
		}
		select {
		case <-ctx.Done():
			if err != nil {
				return nil, fmt.Errorf("pull recipient history: %w", err)
			}
			return nil, errors.New("recipient history did not contain both messages before deadline")
		case <-tick.C:
		}
	}
}
