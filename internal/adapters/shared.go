package adapters

import (
	"context"
	"net/url"
	"time"
)

// SharedClient 面向包外的轻量 HTTP 客户端封装（供 track-trace 等模块复用）。
type SharedClient struct {
	inner   *httpClient
	timeout time.Duration
}

// NewSharedClient 构造共享客户端。
func NewSharedClient(timeout time.Duration, headers map[string]string) *SharedClient {
	return &SharedClient{inner: newPooledClient(timeout, headers), timeout: timeout}
}

// SharedResponse 已读取好的响应。
type SharedResponse struct {
	Status int
	Text   string
	URL    string
}

// PostForm 发送表单 POST。
func (c *SharedClient) PostForm(
	ctx context.Context,
	target string,
	form url.Values,
	headers map[string]string,
	timeout time.Duration,
) (*SharedResponse, error) {
	response, err := c.inner.postForm(ctx, target, form, headers, timeout)
	if err != nil {
		return nil, err
	}
	return &SharedResponse{Status: response.status, Text: response.text, URL: response.url}, nil
}

// Get 发送 GET 请求。
func (c *SharedClient) Get(
	ctx context.Context,
	target string,
	params url.Values,
	headers map[string]string,
	timeout time.Duration,
) (*SharedResponse, error) {
	response, err := c.inner.get(ctx, target, params, headers, timeout)
	if err != nil {
		return nil, err
	}
	return &SharedResponse{Status: response.status, Text: response.text, URL: response.url}, nil
}

// PostJSON 发送 JSON POST。
func (c *SharedClient) PostJSON(
	ctx context.Context,
	target string,
	payload any,
	headers map[string]string,
	timeout time.Duration,
) (*SharedResponse, error) {
	response, err := c.inner.postJSON(ctx, target, payload, headers, timeout)
	if err != nil {
		return nil, err
	}
	return &SharedResponse{Status: response.status, Text: response.text, URL: response.url}, nil
}
