package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Model struct {
	ID string `json:"id"`
}

// ListModels fetches the current catalog without sending any diagnostic data.
func (c *Client) ListModels(ctx context.Context) ([]Model, error) {
	key := strings.TrimSpace(c.Key)
	if key == "" {
		return nil, errors.New("请先填写 DeepSeek API Key")
	}
	if len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
		return nil, errors.New("API Key 格式无效")
	}
	endpoint := strings.TrimRight(c.Endpoint, "/")
	if endpoint == "" {
		endpoint = Endpoint
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/models", nil)
	if err != nil {
		return nil, errors.New("AI 服务地址无效")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, context.DeadlineExceeded
		}
		return nil, errors.New("连接 DeepSeek 失败，请检查网络后重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		hint := "获取模型列表失败"
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			hint = "DeepSeek 拒绝了当前 API Key，请检查凭据"
		case http.StatusTooManyRequests:
			hint = "获取模型列表过于频繁，请稍后重试"
		}
		return nil, fmt.Errorf("%s（HTTP %d）", hint, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法读取 DeepSeek 模型列表")
	}
	var wire struct {
		Data []Model `json:"data"`
	}
	if len(body) > MaxResponseBytes || json.Unmarshal(body, &wire) != nil || wire.Data == nil {
		return nil, errors.New("DeepSeek 返回的模型列表无效")
	}
	models := make([]Model, 0, len(wire.Data))
	seen := make(map[string]bool, len(wire.Data))
	for _, m := range wire.Data {
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" || len(m.ID) > 128 || seen[m.ID] || strings.ContainsAny(m.ID, " \t\r\n") {
			continue
		}
		seen[m.ID] = true
		models = append(models, m)
	}
	return models, nil
}
