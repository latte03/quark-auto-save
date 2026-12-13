package media

import (
	"os"
	"path/filepath"
	"testing"
)

// probe 与 serve 必须落在同一个 @appdata 目录，所以 CLI 要能说清"目录是哪来的"。
func TestAppdataDirDetailReportsOrigin(t *testing.T) {
	t.Setenv("QAS_APPDATA", "")
	t.Setenv("TRIM_PKGVAR", "")

	if got := AppdataDirDetail("/explicit"); got.Dir != "/explicit" || got.Origin != OriginOverride {
		t.Fatalf("-appdata 应优先：%+v", got)
	}

	t.Setenv("TRIM_PKGVAR", "/vol1/@appdata/deepseek.harness")
	got := AppdataDirDetail("")
	if got.Dir != "/vol1/@appdata/deepseek.harness" || got.Origin != OriginEnvTrim {
		t.Fatalf("TRIM_PKGVAR 应生效：%+v", got)
	}
	if got.EnvValue != got.Dir {
		t.Fatalf("EnvValue 应回填命中的值：%+v", got)
	}

	t.Setenv("QAS_APPDATA", "/vol1/@appdata/qas-console")
	if got := AppdataDirDetail(""); got.Dir != "/vol1/@appdata/qas-console" || got.Origin != OriginEnvQAS {
		t.Fatalf("QAS_APPDATA 应优先于 TRIM_PKGVAR：%+v", got)
	}

	t.Setenv("QAS_APPDATA", "")
	t.Setenv("TRIM_PKGVAR", "")
	if got := AppdataDirDetail("", "", "/serve/data"); got.Dir != "/serve/data" || got.Origin != OriginServer {
		t.Fatalf("fallback 应报 serve -data：%+v", got)
	}
	if got := AppdataDir("", "", "/serve/data"); got != "/serve/data" {
		t.Fatalf("AppdataDir 应与 Detail 同序，得到 %q", got)
	}
}

func TestLooksLikeQASAppdata(t *testing.T) {
	cases := map[string]bool{
		"/vol1/@appdata/qas":                  true,
		"/vol1/@appdata/qas-console":          true,
		"/vol1/@appdata/qas-console/../qas":   true,
		"/vol1/@appdata/deepseek.harness":     false,
		"/vol1/@appdata/trim.photos":          false,
		"":                                    false,
		"/":                                   false,
		"/vol1/@appdata/qas-console/trailing": false,
	}
	for dir, want := range cases {
		if got := LooksLikeQASAppdata(dir); got != want {
			t.Fatalf("LooksLikeQASAppdata(%q) = %v，期望 %v", dir, got, want)
		}
	}
}

// 索引文件本身仍按 appdata/media-index/<hash>.json 落盘：这层没变，只是调用方
// 现在能先问清楚 appdata 从哪来。
func TestIndexPathUnchangedByOriginHelpers(t *testing.T) {
	t.Setenv("QAS_APPDATA", "")
	t.Setenv("TRIM_PKGVAR", "/pkgar")
	root, err := CanonicalRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join("/pkgar", "media-index", RootKey(root)+".json")
	if got := IndexPath(AppdataDir(""), root); got != want {
		t.Fatalf("IndexPath = %q，期望 %q", got, want)
	}
	if dir := AppdataDir("", ""); dir != "/pkgar" {
		t.Fatalf("AppdataDir = %q，期望 /pkgar", dir)
	}
	if _, err := os.Stat(want); err == nil {
		t.Fatal("IndexPath 不该创建任何文件")
	}
}
