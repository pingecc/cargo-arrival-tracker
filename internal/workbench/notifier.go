package workbench

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"arrivaltracker/internal/config"
)

const (
	wecomMaxImageBytes = 2 << 20
	wecomMinInterval   = 3 * time.Second
)

// Notifier 企微群机器人发送器。
type Notifier struct {
	client  *http.Client
	allowed map[string]bool

	mu       sync.Mutex
	lastSent map[string]time.Time
}

// NewNotifier 构造发送器。
func NewNotifier(settings *config.Settings) *Notifier {
	if settings == nil {
		settings = config.Get()
	}
	allowed := map[string]bool{}
	for _, host := range settings.WeComAllowedHosts {
		if trimmed := strings.ToLower(strings.TrimSpace(host)); trimmed != "" {
			allowed[trimmed] = true
		}
	}
	if len(allowed) == 0 {
		allowed["qyapi.weixin.qq.com"] = true
	}
	return &Notifier{
		client:   &http.Client{Timeout: 12 * time.Second},
		allowed:  allowed,
		lastSent: map[string]time.Time{},
	}
}

// ValidateURL 校验 webhook 地址，限制企微主机，避免被当成任意 SSRF 出口。
func (n *Notifier) ValidateURL(raw string) error {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return Invalid("webhook 地址不能为空")
	}
	if len(cleaned) > 2048 {
		return Invalid("webhook 地址过长")
	}
	parsed, err := url.Parse(cleaned)
	if err != nil {
		return Invalid("webhook 地址格式不正确")
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return Invalid("webhook 地址缺少主机名")
	}
	loopback := host == "127.0.0.1" || host == "localhost" || host == "::1"
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && loopback) {
		return Invalid("webhook 地址必须使用 HTTPS")
	}
	if !n.allowed[host] {
		return Invalid("webhook 主机 %s 不在允许列表内（WECOM_ALLOWED_HOSTS）", host)
	}
	if !loopback && !strings.HasPrefix(parsed.Path, "/cgi-bin/webhook/send") {
		return Invalid("webhook 地址必须是企微群机器人地址（/cgi-bin/webhook/send）")
	}
	if !loopback && strings.TrimSpace(parsed.Query().Get("key")) == "" {
		return Invalid("webhook 地址缺少 key 参数")
	}
	return nil
}

// SendMarkdown 发送 markdown 消息。
func (n *Notifier) SendMarkdown(ctx context.Context, webhook *Webhook, content string) error {
	if webhook == nil {
		return fmt.Errorf("webhook 不存在")
	}
	if err := n.ValidateURL(webhook.URL); err != nil {
		return err
	}
	payload := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]string{"content": content},
	}
	return n.post(ctx, webhook, payload)
}

// SendImage 发送图片消息（base64 + md5）。
func (n *Notifier) SendImage(ctx context.Context, webhook *Webhook, data []byte) error {
	if webhook == nil {
		return fmt.Errorf("webhook 不存在")
	}
	if len(data) == 0 {
		return fmt.Errorf("截图为空")
	}
	if len(data) > wecomMaxImageBytes {
		return fmt.Errorf("截图超过企微 2MB 限制")
	}
	if err := n.ValidateURL(webhook.URL); err != nil {
		return err
	}
	sum := md5.Sum(data)
	payload := map[string]any{
		"msgtype": "image",
		"image": map[string]string{
			"base64": base64.StdEncoding.EncodeToString(data),
			"md5":    hex.EncodeToString(sum[:]),
		},
	}
	return n.post(ctx, webhook, payload)
}

// SendTest 发送一条测试消息。
func (n *Notifier) SendTest(ctx context.Context, webhook *Webhook) error {
	return n.SendMarkdown(ctx, webhook, BuildTestMessage(NowText()))
}

func (n *Notifier) post(ctx context.Context, webhook *Webhook, payload any) error {
	if err := n.wait(ctx, webhook.ID+"|"+webhook.URL); err != nil {
		return err
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化企微消息失败：%w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, webhook.URL, bytes.NewReader(encoded))
	if err != nil {
		return fmt.Errorf("构造企微请求失败：%w", err)
	}
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	response, err := n.client.Do(request)
	if err != nil {
		return fmt.Errorf("发送企微消息失败：%w", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("企微返回 HTTP %d：%s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	var reply struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return fmt.Errorf("企微响应不是合法 JSON：%s", strings.TrimSpace(string(body)))
	}
	if reply.ErrCode != 0 {
		return fmt.Errorf("企微返回错误 %d：%s", reply.ErrCode, reply.ErrMsg)
	}
	n.markSent(webhook.ID + "|" + webhook.URL)
	return nil
}

func (n *Notifier) wait(ctx context.Context, key string) error {
	n.mu.Lock()
	last := n.lastSent[key]
	n.mu.Unlock()
	if last.IsZero() {
		return nil
	}
	wait := wecomMinInterval - time.Since(last)
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (n *Notifier) markSent(key string) {
	n.mu.Lock()
	n.lastSent[key] = time.Now()
	n.mu.Unlock()
}
