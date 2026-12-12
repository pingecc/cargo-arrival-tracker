package workbench

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"arrivaltracker/internal/config"
)

func TestNotifierSendsMarkdown(t *testing.T) {
	var payloads []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Errorf("请求不是 JSON：%s", body)
		}
		payloads = append(payloads, payload)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer server.Close()

	notifier := NewNotifier(&config.Settings{WeComAllowedHosts: []string{"127.0.0.1"}})
	webhook := &Webhook{ID: "test", Name: "测试", URL: server.URL + "/webhook", Enabled: true, Events: []string{"split"}}
	if err := notifier.ValidateURL(webhook.URL); err != nil {
		t.Fatalf("本机测试地址应允许：%v", err)
	}
	if err := notifier.SendMarkdown(context.Background(), webhook, "**测试**"); err != nil {
		t.Fatalf("发送 markdown 失败：%v", err)
	}
	if len(payloads) != 1 {
		t.Fatalf("请求数 = %d", len(payloads))
	}
	markdown, _ := payloads[0]["markdown"].(map[string]any)
	if markdown == nil || !strings.Contains(markdown["content"].(string), "测试") {
		t.Fatalf("markdown = %+v", payloads[0])
	}
}

func TestNotifierRejectsUnknownHost(t *testing.T) {
	notifier := NewNotifier(&config.Settings{WeComAllowedHosts: []string{"qyapi.weixin.qq.com"}})
	if err := notifier.ValidateURL("https://evil.example.com/cgi-bin/webhook/send?key=x"); err == nil {
		t.Fatal("未知主机应被拒绝")
	}
	if err := notifier.ValidateURL("http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=x"); err == nil {
		t.Fatal("非 HTTPS 应被拒绝")
	}
	if err := notifier.ValidateURL("https://qyapi.weixin.qq.com/cgi-bin/webhook/send"); err == nil {
		t.Fatal("缺少 key 应被拒绝")
	}
	if err := notifier.ValidateURL("https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=x"); err != nil {
		t.Fatalf("合法企微地址应通过：%v", err)
	}
}
