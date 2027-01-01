package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"qas-poc/atomicfile"
)

const (
	// SuccessDigestMinutesKey selects the success digest cadence. An absent
	// value uses the default; zero disables success digests.
	SuccessDigestMinutesKey     = "SUCCESS_DIGEST_MINUTES"
	DefaultSuccessDigestMinutes = 10
	digestStateVersion          = 3
)

// SuccessNotice is one structured, non-urgent outcome waiting for a digest.
// Target is both the aggregation identity and the default incident-recovery
// target. RecoveryTargets can add related targets, for example a task key when
// a download succeeds for that task's storage root.
type SuccessNotice struct {
	Category        string
	Target          string
	Label           string
	Count           int
	Bytes           int64
	Occurrences     int
	Detail          string
	RecoveryTargets []string
	// SuppressSuccess updates incident state (and can resolve an incident) but
	// does not add a new success item to the next digest. Recovery of an
	// incident that was actually delivered is still summarized.
	SuppressSuccess bool
}

type digestEntry struct {
	Category    string    `json:"category"`
	Target      string    `json:"target"`
	Label       string    `json:"label,omitempty"`
	Count       int       `json:"count"`
	Bytes       int64     `json:"bytes,omitempty"`
	Occurrences int       `json:"occurrences,omitempty"`
	Detail      string    `json:"detail,omitempty"`
	FirstAt     time.Time `json:"first_at"`
	LastAt      time.Time `json:"last_at"`
}

type incidentRecord struct {
	Event        string    `json:"event"`
	Target       string    `json:"target"`
	Fingerprint  string    `json:"fingerprint"`
	Label        string    `json:"label,omitempty"`
	Since        time.Time `json:"since"`
	Notified     bool      `json:"notified"`
	EverNotified bool      `json:"ever_notified"`
}

type digestState struct {
	Version    int                       `json:"version"`
	Pending    []digestEntry             `json:"pending,omitempty"`
	InFlight   []digestEntry             `json:"in_flight,omitempty"`
	RetryAfter time.Time                 `json:"retry_after,omitempty"`
	Incidents  map[string]incidentRecord `json:"incidents,omitempty"`
}

// DigestStore owns the two policies that replaced immediate success pushes and
// repeating failure pushes: successful changes wait for a fixed digest window,
// while the first occurrence or a changed reason of a failure is delivered
// immediately and remembered until the same target recovers.
type DigestStore struct {
	mu       sync.Mutex
	sendMu   sync.Mutex
	path     string
	sender   *Sender
	config   func() Config
	logf     func(string, ...any)
	now      func() time.Time
	after    func(time.Duration, func()) *time.Timer
	state    digestState
	timer    *time.Timer
	timerGen uint64
}

// NewDigestStore loads persisted pending items and active incidents. path may
// be empty for an in-memory store. config is read at delivery time so a
// configuration change takes effect without reconstructing the store.
func NewDigestStore(path string, sender *Sender, config func() Config, logf func(string, ...any)) *DigestStore {
	if sender == nil {
		sender = New(nil)
	}
	if config == nil {
		config = func() Config { return Config{} }
	}
	store := &DigestStore{
		path:   path,
		sender: sender,
		config: config,
		logf:   logf,
		now:    time.Now,
		after:  time.AfterFunc,
		state: digestState{
			Version:   digestStateVersion,
			Incidents: map[string]incidentRecord{},
		},
	}
	store.load()
	return store
}

func (s *DigestStore) load() {
	if s == nil || s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if !os.IsNotExist(err) && s.logf != nil {
			s.logf("读取通知摘要状态失败，本次使用空状态: %v", err)
		}
		return
	}
	var loaded digestState
	if err := json.Unmarshal(raw, &loaded); err != nil {
		if s.logf != nil {
			s.logf("通知摘要状态损坏，本次使用空状态: %v", err)
		}
		return
	}
	changed := false
	if loaded.Version < digestStateVersion {
		for key, incident := range loaded.Incidents {
			if loaded.Version < 2 {
				// Version 1 only persisted incidents after they were delivered.
				incident.Notified = true
			}
			incident.EverNotified = incident.EverNotified || incident.Notified
			loaded.Incidents[key] = incident
		}
		loaded.Version = digestStateVersion
		changed = true
	}
	if loaded.Incidents == nil {
		loaded.Incidents = map[string]incidentRecord{}
	}
	if len(loaded.InFlight) > 0 {
		// The previous process stopped after taking the digest out of Pending
		// but before recording its delivery. Put it back before scheduling.
		s.state = loaded
		s.mergeEntriesLocked(loaded.InFlight)
		s.state.InFlight = nil
		s.state.RetryAfter = time.Time{}
		changed = true
		loaded = s.state
	}
	s.state = loaded
	if changed {
		s.persistLocked()
	}
	if len(s.state.Pending) > 0 {
		s.scheduleLocked(s.dueLocked())
	}
}

// DeliverAlert routes an alert accepted by an Emitter.
func (s *DigestStore) DeliverAlert(ctx context.Context, alert Alert, _ Config) []Result {
	if s == nil {
		return nil
	}
	if alert.Event == EventDownloadDone && alert.Success != nil {
		return s.recordSuccess(*alert.Success, alert.Enabled)
	}
	target := alert.IncidentKey
	if strings.TrimSpace(target) == "" {
		target = alert.Key
	}
	return s.recordFailure(alert.Event, target, alert.Fingerprint, alert.Label, alert.Content, alert.Enabled)
}

// RecordFailure delivers a new or changed incident immediately. The same
// event, target and fingerprint remains silent until RecordSuccess clears the
// target or a different fingerprint arrives.
func (s *DigestStore) RecordFailure(event, target, fingerprint, label, content string) []Result {
	return s.recordFailure(event, target, fingerprint, label, content, true)
}

func (s *DigestStore) recordFailure(event, target, fingerprint, label, content string, enabled bool) []Result {
	if s == nil || strings.TrimSpace(content) == "" {
		return nil
	}
	event = strings.TrimSpace(event)
	target = strings.TrimSpace(target)
	if target == "" {
		target = event
	}
	if strings.TrimSpace(fingerprint) == "" {
		fingerprint = strings.TrimSpace(content)
	}
	now := s.now()
	key := event + "\x00" + target

	s.mu.Lock()
	existing, exists := s.state.Incidents[key]
	if exists && existing.Fingerprint == fingerprint && (existing.Notified || !enabled) {
		if existing.Notified && !existing.EverNotified {
			existing.EverNotified = true
			s.state.Incidents[key] = existing
			s.persistLocked()
		}
		s.mu.Unlock()
		return nil
	}
	everNotified := false
	if exists {
		everNotified = existing.EverNotified || existing.Notified
	}
	s.state.Incidents[key] = incidentRecord{
		Event:        event,
		Target:       target,
		Fingerprint:  fingerprint,
		Label:        strings.TrimSpace(label),
		Since:        now,
		Notified:     false,
		EverNotified: everNotified,
	}
	s.clipLocked()
	s.persistLocked()
	cfg := s.config()
	s.mu.Unlock()
	if !enabled {
		return nil
	}

	title := eventDisplayTitle(event)
	if title == "" {
		title = TitlePrefix
	}
	results := s.sender.Send(context.Background(), cfg, title, strings.TrimSpace(content))
	delivered := false
	for _, result := range results {
		if result.Err == nil {
			delivered = true
			break
		}
	}
	if delivered {
		s.mu.Lock()
		if current, ok := s.state.Incidents[key]; ok && current.Fingerprint == fingerprint {
			current.Notified = true
			current.EverNotified = true
			s.state.Incidents[key] = current
			s.persistLocked()
		}
		s.mu.Unlock()
	} else {
		s.mu.Lock()
		if current, ok := s.state.Incidents[key]; ok && current.Fingerprint == fingerprint {
			current.Notified = false
			s.state.Incidents[key] = current
			s.persistLocked()
		}
		s.mu.Unlock()
	}
	return results
}

// RecordSuccess queues a non-urgent success item and clears any active
// incidents that this success proves recovered. It returns nil because the
// digest is sent by the timer or an explicit Flush.
func (s *DigestStore) RecordSuccess(item SuccessNotice) []Result {
	return s.recordSuccess(item, !item.SuppressSuccess)
}

func (s *DigestStore) recordSuccess(item SuccessNotice, enabled bool) []Result {
	if s == nil {
		return nil
	}
	item.Category = strings.TrimSpace(item.Category)
	item.Target = strings.TrimSpace(item.Target)
	if item.Category == "" || item.Target == "" {
		return nil
	}
	now := s.now()
	targets := recoveryTargetSet(item)

	s.mu.Lock()
	recovered := s.clearIncidentsLocked(targets)
	interval := s.config().SuccessDigestInterval()
	changed := len(recovered) > 0
	if interval > 0 {
		if enabled {
			occurrences := item.Occurrences
			if occurrences <= 0 {
				occurrences = 1
			}
			if item.Count > 0 || item.Bytes > 0 || strings.TrimSpace(item.Detail) != "" {
				s.addEntryLocked(item.Category, item.Target, item.Label, item.Count, item.Bytes, occurrences, item.Detail, now)
				changed = true
			}
		}
		for _, incident := range recovered {
			if !incident.EverNotified && !incident.Notified {
				continue
			}
			label := incident.Label
			if label == "" {
				label = incident.Target
			}
			detail := strings.TrimPrefix(eventDisplayTitle(incident.Event), TitlePrefix)
			if detail == "" {
				detail = incident.Event
			}
			s.addEntryLocked("recovery", incident.Target, label, 1, 0, 1, detail, now)
		}
	} else if interval <= 0 {
		changed = changed || len(s.state.Pending) > 0 || !s.state.RetryAfter.IsZero() || s.timer != nil
		s.state.Pending = nil
		s.state.RetryAfter = time.Time{}
		s.timerGen++
		if s.timer != nil {
			s.timer.Stop()
			s.timer = nil
		}
	}
	if changed {
		s.clipLocked()
		s.persistLocked()
		if interval > 0 && len(s.state.Pending) > 0 {
			s.scheduleLocked(s.dueLocked())
		}
	}
	s.mu.Unlock()
	return nil
}

func (s *DigestStore) clearIncidentsLocked(targets map[string]bool) []incidentRecord {
	var recovered []incidentRecord
	for key, incident := range s.state.Incidents {
		if targets[incident.Target] {
			recovered = append(recovered, incident)
			delete(s.state.Incidents, key)
		}
	}
	return recovered
}

func eventDisplayTitle(event string) string {
	if event == EventSignFailed {
		return TitlePrefix + "签到失败"
	}
	return EventTitle(event)
}

func recoveryTargetSet(item SuccessNotice) map[string]bool {
	out := map[string]bool{item.Target: true}
	for _, target := range item.RecoveryTargets {
		target = strings.TrimSpace(target)
		if target != "" {
			out[target] = true
		}
	}
	return out
}

func (s *DigestStore) addEntryLocked(category, target, label string, count int, bytes int64, occurrences int, detail string, at time.Time) {
	if occurrences <= 0 {
		occurrences = 1
	}
	s.mergeEntryLocked(digestEntry{
		Category:    category,
		Target:      target,
		Label:       label,
		Count:       count,
		Bytes:       bytes,
		Occurrences: occurrences,
		Detail:      detail,
		FirstAt:     at,
		LastAt:      at,
	})
}

func (s *DigestStore) mergeEntriesLocked(entries []digestEntry) {
	for _, entry := range entries {
		if entry.Occurrences <= 0 {
			entry.Occurrences = 1
		}
		s.mergeEntryLocked(entry)
	}
}

func (s *DigestStore) mergeEntryLocked(incoming digestEntry) {
	for index := range s.state.Pending {
		entry := &s.state.Pending[index]
		if entry.Category != incoming.Category || entry.Target != incoming.Target {
			continue
		}
		entry.Count += incoming.Count
		entry.Bytes += incoming.Bytes
		entry.Occurrences += incoming.Occurrences
		if entry.Occurrences <= 0 {
			entry.Occurrences = 1
		}
		if entry.Label == "" {
			entry.Label = incoming.Label
		}
		if incoming.Detail != "" && (entry.Detail == "" || incoming.LastAt.After(entry.LastAt)) {
			entry.Detail = incoming.Detail
		}
		if incoming.FirstAt.Before(entry.FirstAt) || entry.FirstAt.IsZero() {
			entry.FirstAt = incoming.FirstAt
		}
		if incoming.LastAt.After(entry.LastAt) || entry.LastAt.IsZero() {
			entry.LastAt = incoming.LastAt
		}
		return
	}
	s.state.Pending = append(s.state.Pending, incoming)
}

func (s *DigestStore) clipLocked() {
	if len(s.state.Pending) > 512 {
		sort.SliceStable(s.state.Pending, func(i, j int) bool {
			return s.state.Pending[i].LastAt.After(s.state.Pending[j].LastAt)
		})
		s.state.Pending = s.state.Pending[:512]
	}
	if len(s.state.Incidents) > 2048 {
		type item struct {
			key string
			at  time.Time
		}
		items := make([]item, 0, len(s.state.Incidents))
		for key, incident := range s.state.Incidents {
			items = append(items, item{key: key, at: incident.Since})
		}
		sort.Slice(items, func(i, j int) bool { return items[i].at.After(items[j].at) })
		for _, item := range items[2048:] {
			delete(s.state.Incidents, item.key)
		}
	}
}

func (s *DigestStore) persistLocked() {
	if s.path == "" {
		return
	}
	raw, err := json.MarshalIndent(&s.state, "", "  ")
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err == nil {
		err = atomicfile.Write(s.path, raw, 0o600)
	}
	if err != nil && s.logf != nil {
		s.logf("保存通知摘要状态失败: %v", err)
	}
}

func nextDigestBoundary(at time.Time, interval time.Duration) time.Time {
	if interval <= 0 {
		return at
	}
	zone := at.Location()
	local := at.In(zone)
	base := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, zone)
	elapsed := local.Sub(base)
	start := base.Add(elapsed - elapsed%interval)
	return start.Add(interval)
}

func (s *DigestStore) dueLocked() time.Time {
	if len(s.state.Pending) == 0 {
		return time.Time{}
	}
	due := nextDigestBoundary(earliestPendingAt(s.state.Pending), s.config().SuccessDigestInterval())
	if s.state.RetryAfter.After(due) {
		return s.state.RetryAfter
	}
	return due
}

func earliestPendingAt(items []digestEntry) time.Time {
	if len(items) == 0 {
		return time.Time{}
	}
	earliest := items[0].FirstAt
	for _, entry := range items[1:] {
		if entry.FirstAt.Before(earliest) {
			earliest = entry.FirstAt
		}
	}
	return earliest
}

func (s *DigestStore) scheduleLocked(due time.Time) {
	if due.IsZero() {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	delay := due.Sub(s.now())
	if delay < 0 {
		delay = 0
	}
	s.timerGen++
	generation := s.timerGen
	s.timer = s.after(delay, func() { s.timerFired(generation) })
}

func (s *DigestStore) timerFired(generation uint64) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.mu.Lock()
	if generation != s.timerGen {
		s.mu.Unlock()
		return
	}
	s.timer = nil
	if len(s.state.Pending) == 0 {
		s.mu.Unlock()
		return
	}
	interval := s.config().SuccessDigestInterval()
	if interval <= 0 {
		s.state.Pending = nil
		s.state.RetryAfter = time.Time{}
		s.persistLocked()
		s.mu.Unlock()
		return
	}
	due := s.dueLocked()
	if s.now().Before(due) {
		s.scheduleLocked(due)
		s.mu.Unlock()
		return
	}
	items := s.state.Pending
	s.state.Pending = nil
	s.state.InFlight = items
	s.state.RetryAfter = time.Time{}
	s.persistLocked()
	s.mu.Unlock()
	s.sendInFlight(context.Background(), items, due.Add(-interval), due)
}

// Flush sends all pending success items immediately. Production uses it only
// for tests or explicit operator action; the timer normally calls it at the
// configured boundary.
func (s *DigestStore) Flush(ctx context.Context) []Result {
	if s == nil {
		return nil
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	s.mu.Lock()
	if len(s.state.Pending) == 0 {
		s.mu.Unlock()
		return nil
	}
	interval := s.config().SuccessDigestInterval()
	s.timerGen++
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if interval <= 0 {
		s.state.Pending = nil
		s.state.RetryAfter = time.Time{}
		s.persistLocked()
		s.mu.Unlock()
		return nil
	}
	items := s.state.Pending
	due := nextDigestBoundary(earliestPendingAt(items), interval)
	s.state.Pending = nil
	s.state.InFlight = items
	s.state.RetryAfter = time.Time{}
	s.persistLocked()
	s.mu.Unlock()
	return s.sendInFlight(ctx, items, due.Add(-interval), due)
}

// Close stops the pending timer and stores the current state. Pending items are
// deliberately not flushed early: a graceful restart must not split one digest
// window into two messages.
func (s *DigestStore) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.timerGen++
	s.persistLocked()
	s.mu.Unlock()
}

// Reconfigure reschedules a pending digest after the cadence setting changes.
// It never sends early; it only shortens or extends the wait to match the new
// fixed window.
func (s *DigestStore) Reconfigure() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	interval := s.config().SuccessDigestInterval()
	if len(s.state.Pending) == 0 {
		return
	}
	if interval <= 0 {
		s.state.Pending = nil
		s.state.RetryAfter = time.Time{}
		s.timerGen++
		if s.timer != nil {
			s.timer.Stop()
			s.timer = nil
		}
		s.persistLocked()
		return
	}
	if limit := nextDigestBoundary(s.now(), interval); s.state.RetryAfter.After(limit) {
		s.state.RetryAfter = limit
		s.persistLocked()
	}
	s.scheduleLocked(s.dueLocked())
}

func (s *DigestStore) sendDigest(ctx context.Context, items []digestEntry, start, end time.Time) []Result {
	if len(items) == 0 {
		return nil
	}
	title, body := RenderDigest(items, start, end)
	cfg := s.config()
	if s.logf != nil {
		s.logf("===============推送通知===============")
	}
	results := s.sender.Send(ctx, cfg, title, body)
	if s.logf != nil {
		if summary := Summarize(results); summary != "" {
			s.logf("%s", summary)
		}
	}
	return results
}

func (s *DigestStore) sendInFlight(ctx context.Context, items []digestEntry, start, end time.Time) []Result {
	results := s.sendDigest(ctx, items, start, end)
	delivered := false
	for _, result := range results {
		if result.Err == nil {
			delivered = true
			break
		}
	}

	now := s.now()
	s.mu.Lock()
	s.state.InFlight = nil
	interval := s.config().SuccessDigestInterval()
	if delivered {
		s.state.RetryAfter = time.Time{}
	} else {
		// At-least-once delivery: keep the items durable until a channel
		// confirms success. A crash during the send leaves InFlight on disk and
		// load() puts it back into Pending for the next process.
		s.mergeEntriesLocked(items)
		if interval > 0 {
			s.state.RetryAfter = nextDigestBoundary(now, interval)
		} else {
			s.state.Pending = nil
			s.state.RetryAfter = time.Time{}
		}
	}
	s.clipLocked()
	s.persistLocked()
	if interval > 0 && len(s.state.Pending) > 0 {
		s.scheduleLocked(s.dueLocked())
	}
	s.mu.Unlock()
	return results
}

// RenderDigest turns aggregated success/recovery entries into one compact
// message. Detail lines are capped so a large burst cannot exceed common push
// channel limits.
func RenderDigest(items []digestEntry, start, end time.Time) (title, body string) {
	title = TitlePrefix + "成功摘要"
	if !start.IsZero() && !end.IsZero() {
		title += " · " + digestRange(start, end)
	}
	if len(items) == 0 {
		return title, ""
	}
	order := []string{"save", "download", "sign", "recovery"}
	names := map[string]string{
		"save":     "转存",
		"download": "下载",
		"sign":     "签到",
		"recovery": "已恢复",
	}
	var b strings.Builder
	for _, category := range order {
		var entries []digestEntry
		totalCount := 0
		totalBytes := int64(0)
		totalOccurrences := 0
		for _, entry := range items {
			if entry.Category != category {
				continue
			}
			entries = append(entries, entry)
			totalCount += entry.Count
			totalBytes += entry.Bytes
			occurrences := entry.Occurrences
			if occurrences <= 0 {
				occurrences = 1
			}
			totalOccurrences += occurrences
		}
		if len(entries) == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%s（", names[category])
		switch category {
		case "save":
			fmt.Fprintf(&b, "%d 个任务，共 %d 项", len(entries), totalCount)
		case "download":
			fmt.Fprintf(&b, "%d 个批次，完成 %d 个文件", totalOccurrences, totalCount)
			if totalBytes > 0 {
				fmt.Fprintf(&b, "，%s", formatDigestBytes(totalBytes))
			}
		case "sign":
			fmt.Fprintf(&b, "%d 个账号新签成功", len(entries))
		case "recovery":
			fmt.Fprintf(&b, "%d 项", totalCount)
		}
		b.WriteString("）\n")
		limit := len(entries)
		if limit > 12 {
			limit = 12
		}
		for _, entry := range entries[:limit] {
			label := strings.TrimSpace(entry.Label)
			if label == "" {
				label = strings.TrimSpace(entry.Target)
			}
			fmt.Fprintf(&b, "- %s", label)
			switch category {
			case "save":
				if entry.Count > 0 {
					fmt.Fprintf(&b, "：%d 项", entry.Count)
				}
				if entry.Detail != "" {
					fmt.Fprintf(&b, "（%s）", strings.ReplaceAll(entry.Detail, "\n", " "))
				}
			case "download":
				if entry.Count > 0 {
					fmt.Fprintf(&b, "：%d 个文件", entry.Count)
				}
				if entry.Bytes > 0 {
					fmt.Fprintf(&b, "（%s）", formatDigestBytes(entry.Bytes))
				}
			case "sign", "recovery":
				if entry.Detail != "" {
					fmt.Fprintf(&b, "：%s", strings.ReplaceAll(entry.Detail, "\n", " "))
				}
			}
			b.WriteString("\n")
		}
		if len(entries) > limit {
			fmt.Fprintf(&b, "- 另有 %d 项\n", len(entries)-limit)
		}
	}
	body = strings.TrimSpace(strings.TrimRight(b.String(), "\n"))
	body = capDigestBody(body, 3600)
	return title, body
}

func digestRange(start, end time.Time) string {
	start = start.Local()
	end = end.Local()
	if start.Year() == end.Year() && start.YearDay() == end.YearDay() {
		return start.Format("15:04") + "–" + end.Format("15:04")
	}
	return start.Format("01-02 15:04") + "–" + end.Format("01-02 15:04")
}

func capDigestBody(body string, limit int) string {
	runes := []rune(body)
	if len(runes) <= limit {
		return body
	}
	suffix := []rune("\n…（内容过长，已截断）")
	if limit <= len(suffix) {
		return string(suffix)
	}
	return strings.TrimRight(string(runes[:limit-len(suffix)]), "\n") + string(suffix)
}

func formatDigestBytes(size int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value := float64(size)
	index := 0
	for value >= 1024 && index < len(units)-1 {
		value /= 1024
		index++
	}
	if index == 0 {
		return fmt.Sprintf("%d %s", size, units[index])
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}
