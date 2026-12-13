package json

import (
	"strings"
	"testing"
)

// 本文件是 QAS vendor 补丁的守卫（见 third_party/pansou/VENDOR.md patch 2/4）：
// 标准库解码器不校验转义，而 sonic 不校验"字符串里的裸控制字符"，两边可接受的输入
// 集合不同。escapeRawControlChars 负责把差集补回来，这里把三种边界钉住。

func TestEscapeRawControlCharsKeepsValidInput(t *testing.T) {
	cases := []string{
		`{"a":1}`,
		`{"a":"已经转义的\n换行","b":[1,2,{"c":"引号\"里"}]}`,
		"{\n\t\"a\": \"多行缩进的结构\"\n}",
		`{"emoji":"😀😀"}`,
	}
	for _, input := range cases {
		got := escapeRawControlChars([]byte(input))
		if string(got) != input {
			t.Errorf("合法输入被改写了：\n  原: %q\n  改: %q", input, string(got))
		}
	}
}

func TestEscapeRawControlCharsFixesBareNewlineInString(t *testing.T) {
	input := "{\"title\":\"第一行\n第二行\"}"
	fixed := string(escapeRawControlChars([]byte(input)))
	if fixed != `{"title":"第一行\u000a第二行"}` {
		t.Fatalf("裸换行未被转义：%q", fixed)
	}

	// 修完之后必须真的能解出同样的内容（这正是 haitunsou 依赖的路径）。
	var payload struct {
		Title string `json:"title"`
	}
	if err := Unmarshal([]byte(input), &payload); err != nil {
		t.Fatalf("Unmarshal 失败: %v", err)
	}
	if payload.Title != "第一行\n第二行" {
		t.Errorf("Title = %q，期望还原成带真换行的原文", payload.Title)
	}
}

// 字符串外的空白是合法 JSON 的一部分，不能被转义；转义符后面的字符也不能被当成
// 字符串状态切换。
func TestEscapeRawControlCharsStopsAtStringBoundary(t *testing.T) {
	input := "{\"a\":\"x\\\"y\",\n\"b\":\"z\"}"
	got := string(escapeRawControlChars([]byte(input)))
	if got != input {
		t.Fatalf("字符串外的换行被误转义：%q", got)
	}
	if strings.Count(got, `\u00`) != 0 {
		t.Fatalf("不该产生任何转义：%q", got)
	}
}
