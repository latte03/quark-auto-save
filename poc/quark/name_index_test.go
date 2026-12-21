package quark

import (
	"fmt"
	"testing"
)

func TestNameIndexExistenceSemantics(t *testing.T) {
	cases := []struct {
		name      string
		filename  string
		filenames []string
		ignoreExt bool
		want      string
	}{
		{
			name:      "exact match",
			filename:  "Show.E01.mkv",
			filenames: []string{"Other.mkv", "Show.E01.mkv"},
			want:      "Show.E01.mkv",
		},
		{
			name:      "exact is case sensitive",
			filename:  "Show.E01.mkv",
			filenames: []string{"Show.E01.MKV"},
			want:      "",
		},
		{
			name:      "ignore extension returns original listing name",
			filename:  "Show.E01.mkv",
			filenames: []string{"Other.mkv", "Show.E01.MKV"},
			ignoreExt: true,
			want:      "Show.E01.MKV",
		},
		{
			name:      "ignore extension keeps first duplicate stem",
			filename:  "Show.E01.mkv",
			filenames: []string{"Show.E01.MKV", "Show.E01.mp4"},
			ignoreExt: true,
			want:      "Show.E01.MKV",
		},
		{
			name:      "ignore extension keeps multi-dot stem",
			filename:  "archive.tar.gz",
			filenames: []string{"archive.tar.rar"},
			ignoreExt: true,
			want:      "archive.tar.rar",
		},
		{
			name:      "leading dot is not an extension",
			filename:  "a.mkv",
			filenames: []string{".a.mkv"},
			ignoreExt: true,
			want:      "",
		},
		{
			name:      "digit width must match",
			filename:  "Show.{II}.mkv",
			filenames: []string{"Show.5.mkv", "Show.05.mkv"},
			want:      "Show.05.mkv",
		},
		{
			name:      "digit width mismatch",
			filename:  "Show.{I}.mkv",
			filenames: []string{"Show.005.mkv"},
			want:      "",
		},
		{
			name:      "digit first match and ignore extension original name",
			filename:  "Show.{I}.mkv",
			filenames: []string{"Show.5.MKV", "Show.05.mkv"},
			ignoreExt: true,
			want:      "Show.5.MKV",
		},
		{
			name:      "two digit placeholders",
			filename:  "Part-{I}-{I}.mkv",
			filenames: []string{"Part-1-20.mkv", "Part-2-3.mkv"},
			want:      "Part-2-3.mkv",
		},
		{
			name:      "digit pattern remains a prefix match",
			filename:  "Show.{I}.mkv",
			filenames: []string{"Show.5.mkv.extra"},
			want:      "Show.5.mkv.extra",
		},
		{
			name:      "empty listing",
			filename:  "anything.mkv",
			filenames: nil,
			want:      "",
		},
	}

	magic := NewMagic(nil)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			idx := NewNameIndex(tc.filenames)
			got := idx.Exists(tc.filename, tc.ignoreExt)
			if got != tc.want {
				t.Fatalf("NameIndex.Exists(%q, ignoreExt=%v) = %q, want %q", tc.filename, tc.ignoreExt, got, tc.want)
			}

			// The matching decision must stay identical to the legacy helper.
			legacy := magic.Exists(tc.filename, tc.filenames, tc.ignoreExt)
			if (got == "") != (legacy == "") {
				t.Fatalf("collision decision differs: index=%q legacy=%q", got, legacy)
			}
			if got != "" {
				wantLegacy := got
				if tc.ignoreExt {
					// Legacy parity fixtures pin the stripped candidate, while
					// NameIndex returns the original name needed by resave.
					wantLegacy = splitExt(got)
				}
				if legacy != wantLegacy {
					t.Fatalf("legacy result = %q, want %q for index match %q", legacy, wantLegacy, got)
				}
			}
		})
	}
}

func TestNameIndexLargeListingAndSnapshot(t *testing.T) {
	const count = 1500
	names := make([]string, 0, count+1)
	for i := 1; i <= count; i++ {
		names = append(names, fmt.Sprintf("Show.S01E%04d.MKV", i))
	}
	names = append(names, "Show.S01E0001.mkv")
	idx := NewNameIndex(names)

	if got := idx.Exists("Show.S01E1499.MKV", false); got != "Show.S01E1499.MKV" {
		t.Fatalf("exact last = %q", got)
	}
	if got := idx.Exists("Show.S01E1499.mkv", false); got != "" {
		t.Fatalf("exact case mismatch = %q", got)
	}
	if got := idx.Exists("Show.S01E1499.mkv", true); got != "Show.S01E1499.MKV" {
		t.Fatalf("ignore-ext = %q", got)
	}
	if got := idx.Exists("Show.S01E0001.mkv", false); got != "Show.S01E0001.mkv" {
		t.Fatalf("exact duplicate suffix variant = %q", got)
	}
	if got := idx.Exists("Show.S01E0001.mkv", true); got != "Show.S01E0001.MKV" {
		t.Fatalf("duplicate stem should keep first = %q", got)
	}
	if got := idx.Exists("Show.S01E{IIII}.MKV", false); got != "Show.S01E0001.MKV" {
		t.Fatalf("digit index first = %q", got)
	}

	// The index owns its snapshot; later caller mutations do not change it.
	names[0] = "mutated.mkv"
	if got := idx.Exists("Show.S01E0001.MKV", false); got != "Show.S01E0001.MKV" {
		t.Fatalf("index changed after input mutation: %q", got)
	}
}

func TestNameIndexCachesDigitPatternsAndIndependentOfMagicState(t *testing.T) {
	idx := NewNameIndex([]string{"Show.5.mkv", "Show.05.mkv"})
	if got := idx.Exists("Show.{I}.mkv", false); got != "Show.5.mkv" {
		t.Fatalf("one digit = %q", got)
	}
	if len(idx.patterns) != 1 {
		t.Fatalf("compiled patterns = %d, want 1", len(idx.patterns))
	}
	if got := idx.Exists("Show.{I}.mkv", false); got != "Show.5.mkv" {
		t.Fatalf("one digit repeat = %q", got)
	}
	if len(idx.patterns) != 1 {
		t.Fatalf("repeat recompiled pattern: %d", len(idx.patterns))
	}
	if got := idx.Exists("Show.{II}.mkv", false); got != "Show.05.mkv" {
		t.Fatalf("two digits = %q", got)
	}
	if len(idx.patterns) != 2 {
		t.Fatalf("compiled patterns = %d, want 2", len(idx.patterns))
	}

	// Building or sorting numbering state on Magic must not affect an index.
	magic := NewMagic(nil)
	if err := magic.SetDirFileList([]ShareFile{{FileName: "Show.5.mkv"}}, "Show.{I}.mkv"); err != nil {
		t.Fatal(err)
	}
	magic.SortFileList([]*ShareFile{{FileNameRe: "Show.{I}.mkv"}})
	if got := idx.Exists("Show.05.mkv", false); got != "Show.05.mkv" {
		t.Fatalf("index affected by magic state: %q", got)
	}

	var nilIndex *NameIndex
	if got := nilIndex.Exists("Show.5.mkv", false); got != "" {
		t.Fatalf("nil index = %q", got)
	}
	var zero NameIndex
	if got := zero.Exists("Show.5.mkv", false); got != "" {
		t.Fatalf("zero index = %q", got)
	}
	if got := zero.Exists("Show.{I}.mkv", false); got != "" {
		t.Fatalf("zero index digit = %q", got)
	}
}
