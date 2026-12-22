package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"testing"
)

func putConfigForTest(t *testing.T, client *http.Client, base string, payload map[string]any) (int, map[string]any) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPut, base+"/api/config", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Success bool           `json:"success"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	_ = json.Unmarshal(raw, &decoded)
	return response.StatusCode, map[string]any{"success": decoded.Success, "message": decoded.Message, "data": decoded.Data}
}

func TestNetworkListenIPv6DefaultsOffAndExplicitOptIn(t *testing.T) {
	instance, ts := newTestServer(t)
	if instance.ListenIPv6Enabled() {
		t.Fatal("新安装默认必须关闭 IPv6 监听")
	}
	view := instance.store.ConfigView("test", "token")
	network, ok := view["network"].(map[string]any)
	if !ok || network["listen_ipv6"] != false {
		t.Fatalf("默认 ConfigView.network = %v, want listen_ipv6=false", view["network"])
	}

	client := loginClient(t, ts.URL)
	code, payload := putConfigForTest(t, client, ts.URL, map[string]any{
		"network": map[string]any{"listen_ipv6": true},
	})
	if code != http.StatusOK || payload["success"] != true {
		t.Fatalf("开启 IPv6 保存 = %d %v，want 200 success", code, payload)
	}
	data, _ := payload["data"].(map[string]any)
	saved, _ := data["network"].(map[string]any)
	if saved["listen_ipv6"] != true {
		t.Fatalf("保存返回 network = %v", data["network"])
	}
	if !instance.ListenIPv6Enabled() {
		t.Fatal("显式开启后 ListenIPv6Enabled 应为 true（重启进程后生效）")
	}

	// 持久化后在新区块重新加载仍是显式开启值，升级/重启不会丢掉操作者选择。
	reopened, _, err := OpenStore(instance.store.path)
	if err != nil {
		t.Fatal(err)
	}
	if !reopened.ListenIPv6() {
		t.Fatal("重新打开配置后 listen_ipv6 应保持 true")
	}

	// 类型错误要拒绝，且不能把之前的值改坏。
	code, payload = putConfigForTest(t, client, ts.URL, map[string]any{
		"network": map[string]any{"listen_ipv6": "yes"},
	})
	if code != http.StatusBadRequest || payload["success"] != false {
		t.Fatalf("非法 network 类型 = %d %v，want 400", code, payload)
	}
	if !instance.ListenIPv6Enabled() {
		t.Fatal("被拒绝的更新不应改变原 listen_ipv6=true")
	}

	code, payload = putConfigForTest(t, client, ts.URL, map[string]any{
		"network": map[string]any{"listen_ipv6": false},
	})
	if code != http.StatusOK || instance.ListenIPv6Enabled() {
		t.Fatalf("关闭 IPv6 保存 = %d %v / enabled=%v", code, payload, instance.ListenIPv6Enabled())
	}
}

func TestNetworkLegacyConfigGainsOffDefault(t *testing.T) {
	legacy := `{
  "cookie": ["kps=placeholder; sign=placeholder; vcode=placeholder"],
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "0 8,18,20 * * *",
  "tasklist": []
}`
	instance, _ := newTestServerWithConfig(t, legacy)
	if instance.ListenIPv6Enabled() {
		t.Fatal("老配置升级后不能自动带出 IPv6 监听")
	}
	path := instance.store.path
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Network struct {
			ListenIPv6 bool `json:"listen_ipv6"`
		} `json:"network"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("配置落盘不是合法 JSON: %v", err)
	}
	if stored.Network.ListenIPv6 {
		t.Fatalf("老配置升级后应写入 network.listen_ipv6=false: %s", raw)
	}
}
