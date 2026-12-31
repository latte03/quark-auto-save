package server

import (
	"encoding/json"
	"log"
	"os"
	"sync"
	"time"

	"qas-poc/atomicfile"
)

type watchSummary struct {
	At        string   `json:"at,omitempty"`
	Status    string   `json:"status,omitempty"`
	Existing  []string `json:"existing,omitempty"`
	Available []string `json:"available,omitempty"`
	Missing   []string `json:"missing,omitempty"`
	Planned   []string `json:"planned,omitempty"`
	Unaligned []string `json:"unaligned,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

type watchTaskState struct {
	IdentityHash string            `json:"identity_hash,omitempty"`
	Aliases      map[string]string `json:"aliases,omitempty"`
	UnitMode     string            `json:"unit_mode,omitempty"`
	Saved        []map[string]any  `json:"saved,omitempty"`
	Last         *watchSummary     `json:"last,omitempty"`
}

type watchStateFile struct {
	Version int                        `json:"version"`
	Tasks   map[string]*watchTaskState `json:"tasks"`
}

type watchStateStore struct {
	mu        sync.Mutex
	path      string
	data      watchStateFile
	logger    *log.Logger
	loadError error
}

func newWatchStateStore(path string) *watchStateStore {
	store := &watchStateStore{
		path: path,
		data: watchStateFile{Version: 1, Tasks: map[string]*watchTaskState{}},
	}
	raw, err := os.ReadFile(path)
	if err == nil {
		var loaded watchStateFile
		if json.Unmarshal(raw, &loaded) == nil && loaded.Tasks != nil {
			store.data = loaded
			if store.data.Version == 0 {
				store.data.Version = 1
			}
		} else {
			store.loadError = err
			if store.loadError == nil {
				store.loadError = os.ErrInvalid
			}
		}
	} else if !os.IsNotExist(err) {
		store.loadError = err
	}
	return store
}

func (s *watchStateStore) Summary(id string) watchSummary {
	if s == nil || id == "" {
		return watchSummary{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.data.Tasks[id]
	if state == nil || state.Last == nil {
		return watchSummary{}
	}
	return *cloneWatchSummary(state.Last)
}

func (s *watchStateStore) Identity(id string) string {
	if s == nil || id == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if state := s.data.Tasks[id]; state != nil {
		return state.IdentityHash
	}
	return ""
}

func (s *watchStateStore) Alignment(id, identity string) (map[string]string, string) {
	if s == nil || id == "" || identity == "" {
		return nil, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.data.Tasks[id]
	if state == nil || state.IdentityHash != identity {
		return nil, ""
	}
	aliases := make(map[string]string, len(state.Aliases))
	for alias, canonical := range state.Aliases {
		aliases[alias] = canonical
	}
	return aliases, state.UnitMode
}

// SyncIdentity advances aliases after a committed task edit. It is a compare
// and swap under the state lock: an older editor can never roll back the hash
// written by a later edit.
func (s *watchStateStore) SyncIdentity(id, oldHash, newHash string) {
	if s == nil || id == "" || oldHash == newHash {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.data.Tasks[id]
	if state == nil {
		if newHash == "" {
			return
		}
		s.data.Tasks[id] = &watchTaskState{IdentityHash: newHash}
		s.flushLocked()
		return
	}
	switch state.IdentityHash {
	case newHash:
		return
	case oldHash, "":
		state.Aliases = nil
		state.UnitMode = ""
		state.IdentityHash = newHash
		s.flushLocked()
	default:
		if s.logger != nil {
			s.logger.Printf("追更身份同步冲突已忽略：task=%s state=%s old=%s new=%s",
				id, state.IdentityHash, oldHash, newHash)
		}
	}
}

func (s *watchStateStore) SaveLast(id, identity string, summary watchSummary) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.data.Tasks[id]
	if state == nil {
		state = &watchTaskState{}
		s.data.Tasks[id] = state
	}
	if state.IdentityHash == "" && identity != "" {
		state.IdentityHash = identity
	}
	clipWatchSummary(&summary)
	state.Last = cloneWatchSummary(&summary)
	s.flushLocked()
}

func (s *watchStateStore) AddSaved(id string, record map[string]any) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.data.Tasks[id]
	if state == nil {
		state = &watchTaskState{}
		s.data.Tasks[id] = state
	}
	state.Saved = append(state.Saved, record)
	s.flushLocked()
}

func (s *watchStateStore) UpdateSaved(id, fid, file string, canonical bool) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.data.Tasks[id]
	if state == nil {
		return
	}
	for index := len(state.Saved) - 1; index >= 0; index-- {
		if state.Saved[index]["fid"] == fid {
			state.Saved[index]["file"] = file
			state.Saved[index]["canonical"] = canonical
			s.flushLocked()
			return
		}
	}
}

func (s *watchStateStore) SaveSuccess(id, identity string, summary watchSummary, aliases map[string]string, unitMode string) {
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.data.Tasks[id]
	if state == nil {
		state = &watchTaskState{}
		s.data.Tasks[id] = state
	}
	if state.IdentityHash != "" && state.IdentityHash != identity {
		state.Aliases = map[string]string{}
	}
	if state.Aliases == nil {
		state.Aliases = map[string]string{}
	}
	for alias, unit := range aliases {
		if current := state.Aliases[alias]; current == "" {
			state.Aliases[alias] = unit
		}
	}
	if unitMode != "" {
		state.UnitMode = unitMode
	}
	if identity != "" {
		state.IdentityHash = identity
	}
	clipWatchSummary(&summary)
	state.Last = cloneWatchSummary(&summary)
	s.flushLocked()
}

func cloneWatchSummary(source *watchSummary) *watchSummary {
	if source == nil {
		return nil
	}
	out := *source
	out.Existing = append([]string(nil), source.Existing...)
	out.Available = append([]string(nil), source.Available...)
	out.Missing = append([]string(nil), source.Missing...)
	out.Planned = append([]string(nil), source.Planned...)
	out.Unaligned = append([]string(nil), source.Unaligned...)
	out.Notes = append([]string(nil), source.Notes...)
	return &out
}

func clipWatchSummary(summary *watchSummary) {
	if summary == nil {
		return
	}
	clip := func(values *[]string) {
		if len(*values) > 300 {
			*values = (*values)[:300]
		}
	}
	clip(&summary.Existing)
	clip(&summary.Available)
	clip(&summary.Missing)
	clip(&summary.Planned)
	clip(&summary.Unaligned)
	if len(summary.Notes) > 20 {
		summary.Notes = summary.Notes[:20]
	}
}

func (s *watchStateStore) flushLocked() {
	if s.path == "" {
		return
	}
	raw, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		s.logFlushError(err)
		return
	}
	if err := atomicfile.Write(s.path, raw, 0o600); err != nil {
		s.logFlushError(err)
	}
}

func (s *watchStateStore) logFlushError(err error) {
	if s.logger != nil {
		s.logger.Printf("写入追更状态失败: %v", err)
	}
}

func watchNow() string { return time.Now().Format(time.RFC3339) }

func validWatchTaskID(value string) bool {
	if len(value) != 32 {
		return false
	}
	for _, char := range value {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f')) {
			return false
		}
	}
	return true
}
