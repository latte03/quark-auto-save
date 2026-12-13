package json

// [QAS vendor patch 1/8] 本文件原本是 bytedance/sonic 的配置入口：
//
//	var API = sonic.ConfigDefault
//	func init() { API = sonic.Config{UseNumber: true, EscapeHTML: true, SortMapKeys: false}.Froze() }
//
// 换成标准库的原因（详见 third_party/pansou/VENDOR.md）：sonic v1.14.0 依赖 runtime
// 的内部结构 GoMapIterator，go ≥ 1.26 已把它移走，于是在 go1.27 上只要有任何包
// import 到 gin 的 sonic 分支/本包，整个 pansou 都编不过：
//
//	# github.com/bytedance/sonic/internal/rt
//	.../sonic@v1.14.0/internal/rt/stubs.go:33:22: undefined: GoMapIterator
//
// 上游业务代码一律走 pansou/util/json（util/json/no_stdlib_json_test.go 就是这条
// 约定的机械守卫），所以只换本包两个文件即可解耦，任何一个插件的业务代码都没动。
//
// 保留的东西（有调用点在用，删了就编不过）：
//   - 包级 Marshal/Unmarshal/MarshalString/UnmarshalString/MarshalIndent；
//   - 入口对象 API：util/cache/utils.go 直接写 json.API.NewEncoder/json.API.NewDecoder。
//
// 语义对齐：
//   - UseNumber: true      → adapter.go 里所有 Decode 路径先 Decoder.UseNumber()；
//   - EscapeHTML: true     → 标准库默认即转义 < > &；
//   - SortMapKeys: false   → 标准库总是按 key 排序，只影响输出字节顺序，反序列化无差别。
//
// 注意：编码/解码的实现全部在 adapter.go，那个文件是 no_stdlib_json_test.go 里
// 唯一允许 import 标准库 json 的白名单，本文件不导入它。

// API 是编码/解码入口，占据原先 sonic 配置实例的位置。
var API codec

// Marshal 使用本包统一配置序列化对象到JSON
func Marshal(v interface{}) ([]byte, error) {
	return API.Marshal(v)
}

// Unmarshal 使用本包统一配置反序列化JSON到对象
func Unmarshal(data []byte, v interface{}) error {
	return API.Unmarshal(data, v)
}

// MarshalString 序列化对象到JSON字符串
func MarshalString(v interface{}) (string, error) {
	bytes, err := API.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(bytes), nil
}

// UnmarshalString 反序列化JSON字符串到对象
func UnmarshalString(str string, v interface{}) error {
	return API.Unmarshal([]byte(str), v)
}

// MarshalIndent 序列化对象到格式化的JSON
func MarshalIndent(v interface{}, prefix, indent string) ([]byte, error) {
	return API.MarshalIndent(v, prefix, indent)
}
