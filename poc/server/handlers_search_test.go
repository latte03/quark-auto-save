package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

// panSouSearchFixture is one quark link in PanSou's merged_by_type shape.
const panSouSearchFixture = `{"code":0,"data":{"merged_by_type":{"quark":[
  {"url":"https://pan.quark.cn/s/aaa","note":"黑镜 第七季【简介】1080P 更新中","datetime":"2026-10-26T10:00:00Z","source":"tg"}
]}}}`

// panSouProbe is a fake PanSou that remembers the last query string it received,
// so the tests can assert the exact upstream contract.
type panSouProbe struct {
	mu    sync.Mutex
	calls int
	last  url.Values
}

func (p *panSouProbe) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.calls++
	p.last = r.URL.Query()
	p.mu.Unlock()
	_, _ = w.Write([]byte(panSouSearchFixture))
}

func (p *panSouProbe) snapshot(t *testing.T) (url.Values, int) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	last := url.Values{}
	for key, values := range p.last {
		last[key] = append([]string(nil), values...)
	}
	return last, p.calls
}

func newPanSouProbe(t *testing.T) (*panSouProbe, *httptest.Server) {
	t.Helper()
	probe := &panSouProbe{}
	server := httptest.NewServer(http.HandlerFunc(probe.serve))
	t.Cleanup(server.Close)
	return probe, server
}

// searchConfigWithPanSou builds a config whose only search source is the given
// remote PanSou instance.
//
// mode 必须显式写 remote：auto（缺键）是"内置优先"，这一组用例钉的是远程 HTTP
// 适配器的契约，不能让它们在内置 bridge 可用时悄悄换后端。
func searchConfigWithPanSou(server string) string {
	return `{
  "webui": {"username": "admin", "password": "test-pass"},
  "crontab": "",
  "tasklist": [],
  "source": {
    "cloudsaver": {"enable": false, "server": "", "username": "", "password": "", "token": ""},
    "pansou": {"enable": true, "mode": "remote", "server": "` + server + `"}
  }
}`
}

type searchEnvelope struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		Keyword         string           `json:"keyword"`
		Results         []map[string]any `json:"results"`
		Messages        []string         `json:"messages"`
		Filtered        *int             `json:"filtered"`
		Verify          *bool            `json:"verify"`
		VerifyAvailable *bool            `json:"verify_available"`
		VerifyNote      *string          `json:"verify_note"`
		Mode            string           `json:"mode"`
	} `json:"data"`
}

func getSearch(t *testing.T, client *http.Client, base string, query url.Values) (int, searchEnvelope) {
	t.Helper()
	response, err := client.Get(base + "/api/search?" + query.Encode())
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var payload searchEnvelope
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatalf("decode /api/search (%d): %v", response.StatusCode, err)
	}
	return response.StatusCode, payload
}

// 每个用例用不同 keyword：source 包的缓存在进程内共享，httptest 端口被复用时
// 同 keyword 会命中上一轮答案，关键字唯一即彻底隔离。

// 旧契约：不传新参数时上游收到的查询串必须与 P2-3 之前完全一致，
// 返回值也仍是 {success, data:{keyword, results, messages}}。
func TestSearchWithoutNewParamsKeepsLegacyUpstreamContract(t *testing.T) {
	const keyword = "黑镜-旧契约"
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, searchConfigWithPanSou(panSou.URL))
	client := loginClient(t, ts.URL)

	status, payload := getSearch(t, client, ts.URL, url.Values{"keyword": {keyword}})
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200", status)
	}
	if !payload.Success || payload.Data.Keyword != keyword {
		t.Fatalf("payload = %+v", payload)
	}
	if len(payload.Data.Results) != 1 || len(payload.Data.Messages) != 0 {
		t.Fatalf("results=%v messages=%v", payload.Data.Results, payload.Data.Messages)
	}

	upstream, calls := probe.snapshot(t)
	if calls != 1 {
		t.Fatalf("upstream calls = %d, want 1", calls)
	}
	want := map[string]string{
		"kw":          keyword,
		"cloud_types": "quark",
		"refresh":     "false",
		"res":         "merge",
	}
	for key, value := range want {
		if got := upstream.Get(key); got != value {
			t.Fatalf("upstream %s = %q, want %q (all=%v)", key, got, value, upstream)
		}
	}
	for _, key := range []string{"channels", "plugins", "deep", "verify"} {
		if upstream.Has(key) {
			t.Fatalf("legacy query must not leak %q: %v", key, upstream)
		}
	}
}

// 新参数：显式传入时必须原样透传给 PanSou，refresh 覆盖旧的 deep 语义。
func TestSearchForwardsOptionalParamsToPanSou(t *testing.T) {
	const keyword = "黑镜-透传"
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, searchConfigWithPanSou(panSou.URL))
	client := loginClient(t, ts.URL)

	status, payload := getSearch(t, client, ts.URL, url.Values{
		"keyword":     {keyword},
		"channels":    {"tg"},
		"plugins":     {"p1,p2"},
		"cloud_types": {"quark,uc"},
		"refresh":     {"1"},
	})
	if status != http.StatusOK || !payload.Success || len(payload.Data.Results) != 1 {
		t.Fatalf("status = %d payload = %+v", status, payload)
	}

	upstream, _ := probe.snapshot(t)
	want := map[string]string{
		"kw":          keyword,
		"channels":    "tg",
		"plugins":     "p1,p2",
		"cloud_types": "quark,uc",
		"refresh":     "true",
	}
	for key, value := range want {
		if got := upstream.Get(key); got != value {
			t.Fatalf("upstream %s = %q, want %q (all=%v)", key, got, value, upstream)
		}
	}
}

// 无校验器时（没配 Cookie、内置 pansou 也没运行）verify=1 只应"什么都不做"：
// 结果原样返回，但必须自报 verify_available=false，让前端别声称已校验。
//
// 这与"有校验器时真的过滤"是两件事：过滤生效的用例在 pansou_runtime_test.go
// （TestVerifyDropsBadQuarkLinksViaGetStoken / TestVerifyUsesBridgeCheckForNonQuarkLinks /
// TestVerifyNetworkFailureFallsBackToUnfiltered）。
func TestSearchVerifyWithoutCheckerLeavesResultsUntouched(t *testing.T) {
	const keyword = "黑镜-verify-无校验器"
	probe, panSou := newPanSouProbe(t)
	_, ts := newTestServerWithConfig(t, searchConfigWithPanSou(panSou.URL))
	client := loginClient(t, ts.URL)

	plainStatus, plain := getSearch(t, client, ts.URL, url.Values{"keyword": {keyword}})
	verifyStatus, verified := getSearch(t, client, ts.URL, url.Values{"keyword": {keyword}, "verify": {"1"}})
	if plainStatus != http.StatusOK {
		t.Fatalf("plain status = %d, want 200", plainStatus)
	}
	if verifyStatus != http.StatusOK {
		t.Fatalf("verify=1 status = %d, want 200（没有校验器也不许报错）", verifyStatus)
	}
	if len(verified.Data.Results) != len(plain.Data.Results) {
		t.Fatalf("无校验器时不该改动结果：%d vs %d",
			len(verified.Data.Results), len(plain.Data.Results))
	}
	if verified.Data.VerifyAvailable == nil || *verified.Data.VerifyAvailable {
		t.Fatalf("verify_available = %v, want false（没校验器就别声称已校验）", verified.Data.VerifyAvailable)
	}
	if verified.Data.Filtered == nil || *verified.Data.Filtered != 0 {
		t.Fatalf("filtered = %v, want 0", verified.Data.Filtered)
	}
	if verified.Data.Verify != nil && *verified.Data.Verify {
		t.Fatalf("verify = true, want false（本次没有执行校验）")
	}
	if len(verified.Data.Messages) != 0 {
		t.Fatalf("verify=1 messages = %v（退化提示只走 verify_note）", verified.Data.Messages)
	}
	// verify 不进缓存键（过滤在缓存之后），第二次请求应命中缓存、不再打上游。
	if _, calls := probe.snapshot(t); calls != 1 {
		t.Fatalf("upstream calls = %d, want 1（verify 不影响上游请求，也不进缓存键）", calls)
	}
}

// 未配置搜索源时的引导文案：列出当前支持的全部搜索源。
func TestSearchWithoutSourcesKeepsGuidanceCopy(t *testing.T) {
	_, ts := newTestServer(t)
	client := loginClient(t, ts.URL)

	status, payload := getSearch(t, client, ts.URL, url.Values{"keyword": {"test"}})
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", status)
	}
	const want = "未配置搜索源，请先到「设置 → 搜索源」启用 PanSou、CloudSaver 或下歌吧"
	if payload.Message != want {
		t.Fatalf("message = %q, want %q", payload.Message, want)
	}
}
