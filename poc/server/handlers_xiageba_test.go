package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"qas-poc/source"
)

func xiagebaTestConfig(upstream string, enabled bool) string {
	return fmt.Sprintf(`{
  "cookie": [],
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "0 8 * * *",
  "tasklist": [],
  "source": {"xiageba": {"enable": %t, "server": %q}}
}`, enabled, upstream)
}

func TestSearchResolveXiageba(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/source/geturl" {
			http.NotFound(w, r)
			return
		}
		var request map[string]string
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request["id"] != "txoqadfxqhkqtb2coha827mp" {
			http.Error(w, `{"message":"文件不存在或已被删除"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"url": "https://pan.quark.cn/s/a3ee9c9a4b45"})
	}))
	defer upstream.Close()

	_, ts := newTestServerWithConfig(t, xiagebaTestConfig(upstream.URL, true))
	client := loginClient(t, ts.URL)
	response, body := postJSON(t, client, ts.URL+"/api/search/resolve", map[string]any{
		"source":    "xiageba",
		"result_id": "txoqadfxqhkqtb2coha827mp",
		"disk_type": "quark",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("resolve = %d: %s", response.StatusCode, body)
	}
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			ShareURL string `json:"shareurl"`
			DiskType string `json:"disk_type"`
			Source   string `json:"source"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Success || payload.Data.ShareURL != "https://pan.quark.cn/s/a3ee9c9a4b45" ||
		payload.Data.DiskType != "quark" || payload.Data.Source != "xiageba" {
		t.Fatalf("resolve payload = %+v", payload)
	}
}

func TestSearchResolveXiagebaRequiresEnabledSource(t *testing.T) {
	_, ts := newTestServer(t)
	client := loginClient(t, ts.URL)
	response, body := postJSON(t, client, ts.URL+"/api/search/resolve", map[string]any{
		"source": "xiageba", "result_id": "abc",
	})
	if response.StatusCode != http.StatusBadRequest || !strings.Contains(string(body), "未启用") {
		t.Fatalf("disabled resolve = %d: %s", response.StatusCode, body)
	}
}

func TestDiscoveryDoubanRewritesProxyImage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/home/douban" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("categoryId") != "tv" || r.URL.Query().Get("page") != "1" {
			t.Errorf("query = %s", r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"list":[{"vod_id":"1","vod_name":"测试剧","vod_pic":"https://img1.doubanio.com/view/photo/s_ratio_poster/public/p1.jpg","vod_subtitle":"中国大陆 / 剧情","vod_douban_score":8.5}],"page":1,"pagecount":2}`))
	}))
	defer upstream.Close()

	_, ts := newTestServerWithConfig(t, xiagebaTestConfig(upstream.URL, true))
	client := loginClient(t, ts.URL)
	response, err := client.Get(ts.URL + "/api/discovery/douban?categoryId=tv&page=1")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			List []struct {
				Pic string `json:"vod_pic"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !payload.Success || len(payload.Data.List) != 1 {
		t.Fatalf("discovery response = %d %+v", response.StatusCode, payload)
	}
	if !strings.Contains(payload.Data.List[0].Pic, "/api/image-proxy?url=") ||
		!strings.Contains(payload.Data.List[0].Pic, "doubanio.com") {
		t.Fatalf("rewritten pic = %q", payload.Data.List[0].Pic)
	}
}

func TestSearchXiagebaPrecheckFiltersBadWithoutFalseVerifyNote(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/source/search":
			_, _ = w.Write([]byte(`{"data":[
				{"id":"valid-id","title":"有效候选","menu":"S01E01","createdAt":"2026-12-30T12:00:00Z","type":"quark"},
				{"id":"bad-id","title":"失效候选","menu":"S01E02","createdAt":"2026-12-29T12:00:00Z","type":"quark"}
			]}`))
		case "/api/source/check":
			_, _ = w.Write([]byte(`{"success":true,"statuses":{"valid-id":"valid","bad-id":"invalid"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	_, ts := newTestServerWithConfig(t, xiagebaTestConfig(upstream.URL, true))
	client := loginClient(t, ts.URL)
	response, err := client.Get(ts.URL + "/api/search?keyword=xiageba-precheck-test&verify=1")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Results    []source.Result `json:"results"`
			Filtered   int             `json:"filtered"`
			Verify     bool            `json:"verify"`
			VerifyNote string          `json:"verify_note"`
		} `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !payload.Success || len(payload.Data.Results) != 1 ||
		payload.Data.Results[0].ResultID != "valid-id" || payload.Data.Filtered != 1 || !payload.Data.Verify {
		t.Fatalf("search payload = %d %+v", response.StatusCode, payload)
	}
	if payload.Data.VerifyNote != "" {
		t.Fatalf("prechecked source should not report verifier unavailable: %q", payload.Data.VerifyNote)
	}
}
