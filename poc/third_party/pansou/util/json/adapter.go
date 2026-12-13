package json

import (
	"bytes"
	stdjson "encoding/json"
	"io"
)

// 本文件补齐调用方需要、但原先没有暴露的能力。
//
// 项目约定：业务代码一律使用 pansou/util/json，不要直接 import encoding/json，
// 以保证序列化行为统一由这里的配置决定（见 json.go 的说明与 no_stdlib_json_test.go
// 的守卫）。但 RawMessage、Number、NewDecoder 这些是业务代码实际会用到的类型与
// 构造函数，封装里没有就会逼着调用方绕开封装，所以在这里补齐，让"只用封装"这条
// 约定在全部调用点都能成立。
//
// [QAS vendor patch 2/8] 解码/编码后端从 sonic 换成标准库 encoding/json（原因见
// json.go 顶部）。本文件因此成为包内"唯一允许 import 标准库 json"的文件，
// 这正是 no_stdlib_json_test.go 白名单里列的那一个。

// codec 是 API 的类型。原先是 sonic.Config，现在是个空结构体：保留成对象只为让
// util/cache/utils.go 的 `json.API.NewEncoder(buf)` / `json.API.NewDecoder(buf)`
// 这类写法继续成立。
type codec struct{}

// Decoder 是标准库解码器。注意：与 sonic v1.14 的 NewDecoder 返回值不同，这里是
// 指针类型（*json.Decoder），这也是上游 6 处调用点 `NewDecoder(r).Decode(&v)`
// 能直接工作的原因（指针同样有 Decode 方法）。
type Decoder = *stdjson.Decoder

// Encoder 是标准库编码器（指针）。
type Encoder = *stdjson.Encoder

// RawMessage 与标准库同名类型语义一致。
type RawMessage = stdjson.RawMessage

// Number 与标准库同名类型一致，且与 UseNumber 配置配套。
type Number = stdjson.Number

// NewDecoder 返回一个从 r 读取的解码器（已开启 UseNumber）。
func NewDecoder(r io.Reader) Decoder {
	return API.NewDecoder(r)
}

// NewEncoder 返回一个写入 w 的编码器。
func NewEncoder(w io.Writer) Encoder {
	return API.NewEncoder(w)
}

// NewDecoder 返回一个从 r 读取、开启了 UseNumber 的解码器。
func (codec) NewDecoder(r io.Reader) Decoder {
	dec := stdjson.NewDecoder(r)
	dec.UseNumber() // 对齐原 sonic 配置的 UseNumber: true
	return dec
}

// NewEncoder 返回一个写入 w 的编码器（标准库默认 EscapeHTML，等价于原配置）。
func (codec) NewEncoder(w io.Writer) Encoder {
	return stdjson.NewEncoder(w)
}

// Marshal 序列化。
func (codec) Marshal(v interface{}) ([]byte, error) {
	return stdjson.Marshal(v)
}

// MarshalIndent 序列化为带缩进的 JSON。
func (codec) MarshalIndent(v interface{}, prefix, indent string) ([]byte, error) {
	return stdjson.MarshalIndent(v, prefix, indent)
}

// Unmarshal 反序列化，数字一律落到 Number（等价于 sonic 的 UseNumber: true）。
//
// 标准库没有"Unmarshal 同时 UseNumber"的开关，只能走 Decoder。与标准库 Unmarshal
// 的唯一可观察差异是：输入尾部多出来的垃圾数据不再报错（Decoder 只读第一个值）。
// 上游调用点都以整块响应体为输入，没有依赖这个检查；util/json 的自带用例
// （TestUseNumberKeepsPrecisionInMap 等）在原状通过。
func (codec) Unmarshal(data []byte, v interface{}) error {
	data = escapeRawControlChars(data)
	dec := stdjson.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return dec.Decode(v)
}

// escapeRawControlChars 把 JSON 字符串字面量里**未转义**的控制字符（< 0x20）改写成
// \u00XX 转义。
//
// 为什么需要它（[QAS vendor patch 2/8 的一部分]）：sonic 的解码器为速度跳过了转义
// 校验，所以"字符串里混着裸换行"这种非法 JSON 它是能解出来的；标准库会报
// `invalid character '\n' in string`。上游确实有调用点依赖这种宽松：plugin/haitunsou
// 先把页面里 JS 单引号字符串的 `\n` 还原成真换行，再把它当 JSON 解（见
// plugin/haitunsou/haitunsou.go 的 decodeJSSingleQuotedString 与它的用例）。为了让
// "哪些输入能被接受"与 sonic 保持一致，这里在做一次预扫描补回转义；没有裸控制字符
// 时（绝大多数输入）不分配新切片，直接原样返回。
func escapeRawControlChars(data []byte) []byte {
	const hexDigits = "0123456789abcdef"

	var out []byte
	inString := false
	escaped := false
	for i := 0; i < len(data); i++ {
		b := data[i]
		if inString && !escaped && b < 0x20 {
			if out == nil {
				out = make([]byte, 0, len(data)+16)
				out = append(out, data[:i]...)
			}
			out = append(out, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			continue
		}
		if out != nil {
			out = append(out, b)
		}
		switch {
		case escaped:
			escaped = false
		case inString && b == '\\':
			escaped = true
		case b == '"':
			inString = !inString
		}
	}
	if out == nil {
		return data
	}
	return out
}
