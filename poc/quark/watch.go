package quark

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
)

// WatchSpec describes a media-follow task. Empty fields use runtime defaults;
// they are intentionally not materialised into old config files.
type WatchSpec struct {
	Kind             string `json:"kind,omitempty"`
	Title            string `json:"title,omitempty"`
	Year             string `json:"year,omitempty"`
	Season           int    `json:"season,omitempty"`
	Keywords         string `json:"keywords,omitempty"`
	Aliases          string `json:"aliases,omitempty"`
	IncludeWords     string `json:"include_words,omitempty"`
	ExcludeWords     string `json:"exclude_words,omitempty"`
	QualityPref      string `json:"quality_pref,omitempty"`
	ExpectedEpisodes int    `json:"expected_episodes,omitempty"`
	DurationMinutes  int    `json:"duration_minutes,omitempty"`
	Pubdate          string `json:"pubdate,omitempty"`
	CadenceDays      int    `json:"cadence_days,omitempty"`
	SkipUnits        string `json:"skip_units,omitempty"`
	MaxCandidates    int    `json:"max_candidates,omitempty"`
	MaxSaves         int    `json:"max_saves,omitempty"`
	AutoSave         *bool  `json:"auto_save,omitempty"`
}

func (w *WatchSpec) Empty() bool {
	if w == nil {
		return true
	}
	return w.Kind == "" && w.Title == "" && w.Year == "" && w.Season == 0 &&
		w.Keywords == "" && w.Aliases == "" && w.IncludeWords == "" &&
		w.ExcludeWords == "" && w.QualityPref == "" && w.ExpectedEpisodes == 0 &&
		w.DurationMinutes == 0 && w.Pubdate == "" && w.CadenceDays == 0 &&
		w.SkipUnits == "" && w.MaxCandidates == 0 && w.MaxSaves == 0 &&
		w.AutoSave == nil
}

func (w *WatchSpec) EffectiveKind() string {
	if w == nil || strings.TrimSpace(w.Kind) == "" {
		return "tv"
	}
	return strings.ToLower(strings.TrimSpace(w.Kind))
}

func (w *WatchSpec) EffectiveSeason() int {
	if w == nil || w.Season == 0 {
		return 1
	}
	return w.Season
}

func (w *WatchSpec) EffectiveTitle(taskName string) string {
	if w != nil && strings.TrimSpace(w.Title) != "" {
		return strings.TrimSpace(w.Title)
	}
	return strings.TrimSpace(taskName)
}

func (w *WatchSpec) EffectiveQuality() string {
	if w == nil || strings.TrimSpace(w.QualityPref) == "" {
		return "auto"
	}
	return strings.ToLower(strings.TrimSpace(w.QualityPref))
}

func (w *WatchSpec) MaxCandidateCount() int {
	if w == nil || w.MaxCandidates <= 0 {
		return 4
	}
	return w.MaxCandidates
}

func (w *WatchSpec) MaxSaveCount() int {
	if w == nil || w.MaxSaves <= 0 {
		return 30
	}
	return w.MaxSaves
}

func (w *WatchSpec) AutoSaveEnabled() bool {
	return w != nil && w.AutoSave != nil && *w.AutoSave
}

func splitWatchWords(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == '\n'
	})
	seen := map[string]bool{}
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.TrimSpace(field)
		key := strings.ToLower(field)
		if field == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, field)
	}
	return out
}

func (w *WatchSpec) SubjectNames(taskName string) []string {
	names := []string{w.EffectiveTitle(taskName)}
	if w != nil {
		names = append(names, splitWatchWords(w.Aliases)...)
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, name := range names {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, strings.TrimSpace(name))
	}
	return out
}

func (w *WatchSpec) SearchTerms(taskName string) []string {
	var terms []string
	if w != nil && strings.TrimSpace(w.Keywords) != "" {
		terms = splitWatchWords(w.Keywords)
	} else {
		terms = w.SubjectNames(taskName)
	}
	if len(terms) > 3 {
		terms = terms[:3]
	}
	return terms
}

// EffectiveIdentity is hashed to decide whether learned aliases belong to the
// current subject. Search-only keywords are deliberately excluded.
func (w *WatchSpec) EffectiveIdentity(taskName string) string {
	aliases := []string(nil)
	year, pubdate := "", ""
	if w != nil {
		aliases = splitWatchWords(w.Aliases)
		year, pubdate = strings.TrimSpace(w.Year), strings.TrimSpace(w.Pubdate)
		sort.SliceStable(aliases, func(i, j int) bool {
			left, right := strings.ToLower(aliases[i]), strings.ToLower(aliases[j])
			if left == right {
				return aliases[i] < aliases[j]
			}
			return left < right
		})
	}
	identity := struct {
		Kind    string `json:"kind"`
		Title   string `json:"title"`
		Aliases string `json:"aliases"`
		Year    string `json:"year"`
		Season  int    `json:"season"`
		Pubdate string `json:"pubdate"`
	}{
		Kind: w.EffectiveKind(), Title: w.EffectiveTitle(taskName),
		Aliases: strings.Join(aliases, ","),
		Year:    year, Season: w.EffectiveSeason(), Pubdate: pubdate,
	}
	if w == nil {
		identity.Kind = "tv"
		identity.Title = strings.TrimSpace(taskName)
		identity.Season = 1
		identity.Aliases = ""
	}
	encoded, _ := json.Marshal(identity)
	sum := sha256.Sum256(encoded)
	return "sha256:" + hex.EncodeToString(sum[:])
}
