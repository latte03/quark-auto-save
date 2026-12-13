package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func doGet(t *testing.T, url string, headers map[string]string) (int, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	_ = json.NewDecoder(response.Body).Decode(&payload)
	return response.StatusCode, payload.Message
}

// 「未登录」这三个字曾把"客户端没配凭据"和"token 过期/改过密码"混成一种，
// 用户没法判断该改哪里。三种情况必须回不同的状态与文案。
func TestAuthDistinguishesMissingAndInvalidCredentials(t *testing.T) {
	instance, ts := newTestServer(t)

	status, message := doGet(t, ts.URL+"/api/tasks", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("没带凭据应 401，得到 %d：%s", status, message)
	}
	if !strings.Contains(message, "没有带凭据") {
		t.Fatalf("没带凭据的文案要点明缺什么，得到 %q", message)
	}

	status, message = doGet(t, ts.URL+"/api/tasks", map[string]string{"Authorization": "Bearer wrong-token"})
	if status != http.StatusUnauthorized {
		t.Fatalf("错的 token 应 401，得到 %d：%s", status, message)
	}
	if !strings.Contains(message, "凭证无效") {
		t.Fatalf("token 不匹配的文案要说明是 token 不对，得到 %q", message)
	}

	username, password := instance.store.WebUI()
	status, message = doGet(t, ts.URL+"/api/tasks", map[string]string{
		"Authorization": "Bearer " + instance.apiToken(username, password),
	})
	if status != http.StatusOK {
		t.Fatalf("正确 token 应 200，得到 %d：%s", status, message)
	}
}

// 配置里还没有 WebUI 账号密码时是"正在初始化"，不是鉴权失败：回 503 + Retry-After，
// 客户端才应该重试而不是判定 token 失效。
func TestAuthNotReadyReturns503(t *testing.T) {
	instance, ts := newTestServer(t)
	if err := instance.store.cfg.SetKey("webui", map[string]string{"username": "admin"}); err != nil {
		t.Fatal(err)
	}

	request, err := http.NewRequest(http.MethodGet, ts.URL+"/api/tasks", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(response.Body).Decode(&payload)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("未初始化应 503，得到 %d：%s", response.StatusCode, payload.Message)
	}
	if !strings.Contains(payload.Message, "初始化") {
		t.Fatalf("503 文案要说清是初始化中，得到 %q", payload.Message)
	}
	if response.Header.Get("Retry-After") == "" {
		t.Fatal("503 应带 Retry-After")
	}
}
