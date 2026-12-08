package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"im-app-server/internal/repository"

	"github.com/gin-gonic/gin"
)

type e2eePolicyReaderStub struct {
	policy repository.E2EEConversationPolicy
	exists bool
	err    error
}

func (s e2eePolicyReaderStub) PolicyForSend(_ context.Context, _, _ string) (repository.E2EEConversationPolicy, bool, error) {
	return s.policy, s.exists, s.err
}

func TestE2EEPolicyCannotBeDisabledForExistingConversation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	hash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	policy := repository.E2EEConversationPolicy{
		ConversationID: "si_a_b",
		TranscriptHash: hash,
		PolicyRevision: 3,
	}
	tests := []struct {
		name         string
		repo         e2eePolicyReaderStub
		enabled      bool
		pilot        E2EEPilotSource
		contentType  int
		content      json.RawMessage
		wantHandled  bool
		wantResponse bool
		wantNextCode int
	}{
		{
			name:         "active policy still rejects plaintext after flag and pilot removal",
			repo:         e2eePolicyReaderStub{policy: policy, exists: true},
			contentType:  openIMContentAtText,
			wantHandled:  true,
			wantResponse: true,
			wantNextCode: 1,
		},
		{
			name:         "matching encrypted message passes active policy",
			repo:         e2eePolicyReaderStub{policy: policy, exists: true},
			contentType:  openIMContentCustom,
			content:      validE2EEEnvelope(t, policy, "client-1"),
			wantHandled:  true,
			wantResponse: true,
		},
		{
			name:         "policy database error fails closed when feature flag is off",
			repo:         e2eePolicyReaderStub{err: errors.New("database unavailable")},
			contentType:  openIMContentAtText,
			wantHandled:  true,
			wantResponse: true,
			wantNextCode: 1,
		},
		{
			name:        "missing migration table allows normal traffic while disabled",
			repo:        e2eePolicyReaderStub{err: repository.ErrE2EEPolicySchemaUnavailable},
			contentType: openIMContentAtText,
		},
		{
			name:         "missing migration table blocks sends when enabled",
			repo:         e2eePolicyReaderStub{err: repository.ErrE2EEPolicySchemaUnavailable},
			enabled:      true,
			contentType:  openIMContentAtText,
			wantHandled:  true,
			wantResponse: true,
			wantNextCode: 1,
		},
		{
			name:         "encrypted send pauses when the receiver leaves the pilot",
			repo:         e2eePolicyReaderStub{policy: policy, exists: true},
			contentType:  openIMContentCustom,
			content:      validE2EEEnvelope(t, policy, "client-1"),
			pilot:        func(context.Context) (E2EEPilotKeys, error) { return E2EEPilotKeys{"alice": {1}}, nil },
			wantHandled:  true,
			wantResponse: true,
			wantNextCode: 1,
		},
		{
			name:        "no policy leaves ordinary traffic unchanged",
			repo:        e2eePolicyReaderStub{},
			enabled:     true,
			pilot:       func(context.Context) (E2EEPilotKeys, error) { return nil, errors.New("pilot config unavailable") },
			contentType: openIMContentAtText,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest("POST", "/webhook", nil)
			h := &OpenIMWebhookHandler{
				E2EEConversations:        tt.repo,
				E2EEConversationsEnabled: tt.enabled,
				E2EEPilot:                tt.pilot,
			}
			req := openIMWebhookMessage{ClientMsgID: "client-1", ContentType: tt.contentType, Content: tt.content}
			gotHandled := h.checkE2EEConversation(ctx, req, "alice", "bob")
			if gotHandled != tt.wantHandled {
				t.Fatalf("handled = %v, want %v", gotHandled, tt.wantHandled)
			}
			if !tt.wantResponse {
				if recorder.Body.Len() != 0 {
					t.Fatalf("unexpected webhook response: %s", recorder.Body.String())
				}
				return
			}
			var response openIMWebhookResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v; body=%s", err, recorder.Body.String())
			}
			if response.NextCode != tt.wantNextCode {
				t.Fatalf("NextCode = %d, want %d", response.NextCode, tt.wantNextCode)
			}
		})
	}
}

func validE2EEEnvelope(t *testing.T, policy repository.E2EEConversationPolicy, messageID string) json.RawMessage {
	t.Helper()
	wire := base64.StdEncoding.EncodeToString([]byte("mls-wire"))
	content, err := json.Marshal(e2eeMessageEnvelope{
		BusinessKey:     "e2ee_message",
		Version:         1,
		ConversationID:  policy.ConversationID,
		MessageID:       messageID,
		TranscriptHash:  policy.TranscriptHash,
		PolicyRevision:  policy.PolicyRevision,
		ProtocolMessage: wire,
	})
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func TestParseE2EEMessageEnvelope(t *testing.T) {
	hash := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	wire := base64.StdEncoding.EncodeToString([]byte("mls-wire"))
	valid := map[string]any{
		"businessKey": "e2ee_message", "version": 1, "conversationId": "si_a_b",
		"messageId": "client-1", "transcriptHash": hash, "policyRevision": 2,
		"protocolMessage": wire,
	}
	raw, _ := json.Marshal(valid)
	got, ok := parseE2EEMessageEnvelope(raw)
	if !ok || got.MessageID != "client-1" || got.PolicyRevision != 2 {
		t.Fatalf("valid envelope = %#v, ok=%v", got, ok)
	}
	for _, mutate := range []func(map[string]any){
		func(v map[string]any) { v["extra"] = true },
		func(v map[string]any) { v["transcriptHash"] = "bad" },
		func(v map[string]any) { v["policyRevision"] = 0 },
	} {
		copy := map[string]any{}
		for key, value := range valid {
			copy[key] = value
		}
		mutate(copy)
		encoded, _ := json.Marshal(copy)
		if _, ok := parseE2EEMessageEnvelope(encoded); ok {
			t.Fatalf("mutated envelope accepted: %s", encoded)
		}
	}
	quoted, _ := json.Marshal(string(raw))
	if _, ok := parseE2EEMessageEnvelope(quoted); !ok {
		t.Fatal("quoted OpenIM content was rejected")
	}
	customContent, _ := json.Marshal(map[string]string{"data": string(raw), "description": "加密消息", "extension": ""})
	if _, ok := parseE2EEMessageEnvelope(customContent); !ok {
		t.Fatal("OpenIM customElem content wrapper was rejected")
	}
	quotedCustomContent, _ := json.Marshal(string(customContent))
	if _, ok := parseE2EEMessageEnvelope(quotedCustomContent); !ok {
		t.Fatal("quoted OpenIM customElem content wrapper was rejected")
	}
	pascalEnvelope := []byte(`{"BusinessKey":"e2ee_message","Version":1,"ConversationId":"si_a_b","MessageId":"client-1","TranscriptHash":"` + hash + `","PolicyRevision":2,"ProtocolMessage":"` + wire + `"}`)
	if _, ok := parseE2EEMessageEnvelope(pascalEnvelope); !ok {
		t.Fatal("PascalCase envelope fields were rejected")
	}
	pascalCustomContent, _ := json.Marshal(map[string]string{"Data": string(pascalEnvelope), "Description": "加密消息", "Extension": ""})
	if _, ok := parseE2EEMessageEnvelope(pascalCustomContent); !ok {
		t.Fatal("PascalCase OpenIM customElem content was rejected")
	}
	duplicate := []byte(`{"businessKey":"wrong","businessKey":"e2ee_message","version":1,"conversationId":"si_a_b","messageId":"client-1","transcriptHash":"` + hash + `","policyRevision":2,"protocolMessage":"` + wire + `"}`)
	if _, ok := parseE2EEMessageEnvelope(duplicate); ok {
		t.Fatal("duplicate envelope keys were accepted")
	}
	caseVariantDuplicate := []byte(`{"businessKey":"wrong","BusinessKey":"e2ee_message","version":1,"conversationId":"si_a_b","messageId":"client-1","transcriptHash":"` + hash + `","policyRevision":2,"protocolMessage":"` + wire + `"}`)
	if _, ok := parseE2EEMessageEnvelope(caseVariantDuplicate); ok {
		t.Fatal("case-variant duplicate envelope keys were accepted")
	}
}
