package handler

import (
	"context"
	"errors"
	"net"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"im-app-server/internal/repository"
	"im-app-server/internal/service"
)

type apnsCapture struct {
	messages []service.PushMessage
	err      error
}

func (c *apnsCapture) Dispatch(_ context.Context, message service.PushMessage) error {
	c.messages = append(c.messages, message)
	return c.err
}
func TestAPNsOfflineCallbackFiltersAndResolvesTargets(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_, allowed, _ := net.ParseCIDR("127.0.0.0/8")
	pusher := &apnsCapture{}
	handler := &OpenIMWebhookHandler{Audit: &repository.IMAccessRepo{}, Access: &service.IMWebhookAccess{}, Secret: "isolated-test", AllowNets: []*net.IPNet{allowed}, OfflinePusher: pusher}
	router := gin.New()
	router.POST("/callback/:secret", handler.BeforeOfflinePush)
	body := `{"callbackCommand":"callbackBeforeOfflinePushCommand","clientMsgID":"message-1","sendID":"11111111111141118111111111111111","sessionType":1,"contentType":101,"userIDList":["22222222222242228222222222222222","11111111111141118111111111111111","22222222222242228222222222222222"]}`
	invoke := func(body, remote string) int {
		request := httptest.NewRequest("POST", "/callback/isolated-test", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.RemoteAddr = remote
		reply := httptest.NewRecorder()
		router.ServeHTTP(reply, request)
		return reply.Code
	}
	if status := invoke(body, "127.0.0.1:12345"); status != 200 {
		t.Fatalf("status=%d", status)
	}
	if len(pusher.messages) != 1 || pusher.messages[0].ConversationID != "si_11111111111141118111111111111111_22222222222242228222222222222222" {
		t.Fatalf("bad recipient selection: %+v", pusher.messages)
	}
	pusher.messages = nil
	for _, contentType := range []int{110, 111, 113, 119, 120, 121, 1501} {
		if isAPNsMessageType(contentType) {
			t.Fatalf("control type %d allowed", contentType)
		}
	}
	for _, contentType := range []int{101, 102, 106, 107, 114, 115, 117, 118} {
		if !isAPNsMessageType(contentType) {
			t.Fatalf("chat type %d excluded", contentType)
		}
	}
	if status := invoke(strings.Replace(body, `"contentType":101`, `"contentType":113`, 1), "127.0.0.1:12345"); status != 200 || len(pusher.messages) != 0 {
		t.Fatal("typing/control message was pushed")
	}
	if status := invoke(body, "192.0.2.1:12345"); status != 404 {
		t.Fatal("untrusted callback source accepted")
	}
	if status := invoke(strings.Replace(body, "callbackBeforeOfflinePushCommand", "callbackAfterSendSingleMsgCommand", 1), "127.0.0.1:12345"); status != 400 {
		t.Fatal("after-send callback incorrectly accepted as offline selection")
	}
	pusher.err = errors.New("queue unavailable")
	if status := invoke(body, "127.0.0.1:12345"); status != 200 {
		t.Fatalf("APNs queue failure rejected the OpenIM callback: %d", status)
	}
	handler.OfflinePusher = nil
	if status := invoke(body, "127.0.0.1:12345"); status != 200 {
		t.Fatalf("disabled APNs rejected the OpenIM callback: %d", status)
	}
}
func TestAPNsRegistrationDisabledAndMissingFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, test := range []struct {
		service *service.APNsService
		body    string
		status  int
	}{
		{nil, `{}`, 503},
		{&service.APNsService{}, `{"deviceToken":"abc","environment":"sandbox"}`, 400},
		{&service.APNsService{}, `{"deviceToken":"abc","environment":"invalid","enabled":false}`, 400},
	} {
		h := &APNsHandler{Service: test.service}
		router := gin.New()
		router.POST("/register", h.Register)
		request := httptest.NewRequest("POST", "/register", strings.NewReader(test.body))
		request.Header.Set("Content-Type", "application/json")
		reply := httptest.NewRecorder()
		router.ServeHTTP(reply, request)
		if reply.Code != test.status {
			t.Fatalf("status=%d want %d", reply.Code, test.status)
		}
	}
}
