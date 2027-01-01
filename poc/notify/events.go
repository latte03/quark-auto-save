package notify

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Event-granularity alerts. push_config.events selects which of them may be
// pushed; success outcomes are also gated by their feature switch and success
// digest cadence. The structured delivery path still records disabled outcomes
// so incident recovery is independent of notification preferences.
const (
	EventDownloadDone   = "download_done"
	EventDownloadFailed = "download_failed"
	EventDiskLow        = "disk_low"
	EventTaskFailed     = "task_failed"
	EventSignFailed     = "sign_failed"
)

// eventTitles are the push titles of the built-in events. A title is part of
// the event's meaning, so it lives next to the event name instead of being
// repeated by every caller.
var eventTitles = map[string]string{
	EventDownloadDone:   TitlePrefix + "下载完成",
	EventDownloadFailed: TitlePrefix + "下载失败",
	EventDiskLow:        TitlePrefix + "磁盘空间不足",
	EventTaskFailed:     TitlePrefix + "任务失败",
}

// EventNames lists the known events in display order.
func EventNames() []string {
	return []string{EventDownloadDone, EventDownloadFailed, EventDiskLow, EventTaskFailed}
}

// EventTitle is the push title of an event, and "" for an unknown name.
func EventTitle(event string) string { return eventTitles[event] }

// eventSet is the resolved form of push_config.events.
type eventSet struct {
	all bool
	on  map[string]struct{}
}

func (s eventSet) has(event string) bool {
	if s.all {
		return true
	}
	_, ok := s.on[event]
	return ok
}

// resolveEvents reads push_config.events. A missing or empty list enables every
// event (the behavior before events existed, so an existing config keeps
// pushing); unknown names are ignored; and a list that names no known event
// falls back to "every event" so a typo cannot silently mute every alert. A
// comma-separated string is accepted too, which keeps an env-style value usable.
func (c Config) resolveEvents() (eventSet, []string) {
	value, ok := c["events"]
	if !ok || value == nil {
		return eventSet{all: true}, nil
	}
	var names []string
	switch typed := value.(type) {
	case []string:
		names = typed
	case []any:
		for _, item := range typed {
			if text, ok := item.(string); ok {
				names = append(names, text)
			}
		}
	case string:
		names = strings.Split(typed, ",")
	default:
		// A shape we do not understand must not mute the alerts.
		return eventSet{all: true}, nil
	}
	set := eventSet{on: map[string]struct{}{}}
	var unknown []string
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, known := eventTitles[name]; !known {
			unknown = append(unknown, name)
			continue
		}
		set.on[name] = struct{}{}
	}
	if len(set.on) == 0 {
		return eventSet{all: true}, unknown
	}
	return set, unknown
}

// EnabledEvents lists the events push_config.events lets through, in EventNames
// order, so the run log can show which alerts are armed.
func (c Config) EnabledEvents() []string {
	set, _ := c.resolveEvents()
	names := make([]string, 0, len(eventTitles))
	for _, name := range EventNames() {
		if set.has(name) {
			names = append(names, name)
		}
	}
	return names
}

// unknownEventWarned keeps the "unknown event name" line a once-per-process
// notice: a config typo must be visible, but not on every pushed event.
var unknownEventWarned atomic.Bool

// Emitter pushes event-granularity alerts. It is the single place that combines
// the channel configuration with the push_config.events filter, so every event
// path behaves the same way. A nil Emitter silently disables all alerts, which
// lets callers skip their own nil checks.
//
// One emitter may outlive a single run (the console binds it once at startup and
// refreshes it before every run), so the configuration and the dedup memory are
// guarded by mu: a refresh while the download worker is pushing is safe.
type Emitter struct {
	Sender *Sender

	mu     sync.Mutex
	cfg    Config
	events eventSet
	seen   map[string]struct{}
	// delivery routes accepted alerts to a higher-level policy, such as the
	// success digest and incident tracker. A plain emitter keeps the legacy
	// immediate/batched send path.
	delivery DeliveryFunc

	// Message merging. quiet and maxWait are fixed at construction; zero
	// windows keep the immediate push of a plain emitter.
	quiet   time.Duration
	maxWait time.Duration
	// batch holds queued pushes until the merge timer fires; timerGen lets a
	// stale timer ignore itself after the batch was drained or rescheduled.
	batch    []BatchItem
	firstAt  time.Time
	timer    *time.Timer
	timerGen uint64
}

// NewEmitter binds an emitter to one push configuration.
func NewEmitter(sender *Sender, cfg Config) *Emitter {
	events, unknown := cfg.resolveEvents()
	warnUnknownEvents(sender, unknown)
	return &Emitter{Sender: sender, cfg: cfg, events: events, seen: map[string]struct{}{}}
}

// NewBatchedEmitter is NewEmitter with message merging: pushes that arrive
// within quiet of the previous one are collected and sent together as one
// message; maxWait caps how long the first buffered push is held while new
// pushes keep arriving. Zero windows mean immediate pushing (NewEmitter).
func NewBatchedEmitter(sender *Sender, cfg Config, quiet, maxWait time.Duration) *Emitter {
	emitter := NewEmitter(sender, cfg)
	if quiet < 0 {
		quiet = 0
	}
	if maxWait < 0 {
		maxWait = 0
	}
	emitter.quiet = quiet
	emitter.maxWait = maxWait
	return emitter
}

// batching reports whether pushes are buffered for merging.
func (e *Emitter) batching() bool {
	return e.quiet > 0 || e.maxWait > 0
}

// Rebind replaces the push configuration of a long-lived emitter: the console
// re-reads its config before every run, and an emitter that kept the boot
// configuration would push to a channel the user has already removed. The dedup
// memory is deliberately kept, so re-binding cannot make the same subject alert
// a second time.
func (e *Emitter) Rebind(cfg Config) {
	if e == nil {
		return
	}
	events, unknown := cfg.resolveEvents()
	warnUnknownEvents(e.Sender, unknown)
	e.mu.Lock()
	e.cfg = cfg
	e.events = events
	e.mu.Unlock()
}

// warnUnknownEvents reports unknown push_config.events values once per process:
// a typo there would otherwise look like "the alerts are broken".
func warnUnknownEvents(sender *Sender, unknown []string) {
	if len(unknown) == 0 || unknownEventWarned.Swap(true) {
		return
	}
	logger := sender
	if logger == nil {
		logger = New(nil)
	}
	logger.logf("push_config.events 含未知事件 %s（已忽略，可用事件：%s）",
		strings.Join(unknown, "、"), strings.Join(EventNames(), "、"))
}

// Enabled reports whether push_config.events lets this event through.
func (e *Emitter) Enabled(event string) bool {
	if e == nil {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.events.has(event)
}

// Emit pushes one alert when the event is enabled. key is the dedup identity of
// the subject (a batch id, a task inside a run): the same subject raises the
// same event only once, so a batch that keeps hitting a full storage space
// cannot send the same alert on every retry. An empty key means "always push",
// and empty content is refused because a channel push without a body is noise.
//
// On a batched emitter the accepted alert is queued and sent later together
// with the other buffered pushes, so Emit returns nil; the event filter and
// the dedup memory are still applied when Emit is called.
func (e *Emitter) Emit(ctx context.Context, event, key, content string) []Result {
	return e.EmitAlert(ctx, Alert{Event: event, Key: key, Content: content})
}

// EmitAlert is Emit with structured routing metadata. The event filter and
// dedup memory are applied before the legacy send path. A configured delivery
// policy also observes disabled events, with Alert.Enabled false, so it can
// clear or track incident state without sending a message.
func (e *Emitter) EmitAlert(ctx context.Context, alert Alert) []Result {
	if e == nil || (strings.TrimSpace(alert.Content) == "" && alert.Success == nil) {
		return nil
	}
	cfg, delivery, ok := e.accept(alert.Event, alert.Key)
	if !ok {
		return nil
	}
	if delivery != nil {
		alert.Content = strings.TrimSpace(alert.Content)
		events, _ := cfg.resolveEvents()
		alert.Enabled = events.has(alert.Event)
		return delivery(ctx, alert, cfg)
	}
	if strings.TrimSpace(alert.Content) == "" {
		return nil
	}
	title := EventTitle(alert.Event)
	if title == "" {
		title = TitlePrefix
	}
	if e.batching() {
		e.enqueue(title, alert.Content)
		return nil
	}
	sender := e.Sender
	if sender == nil {
		sender = New(nil)
	}
	return sender.Send(ctx, cfg, title, alert.Content)
}

// enqueue buffers one push and schedules the merge timer for the earliest
// flush time: quiet after this push, but never later than maxWait after the
// first buffered push.
func (e *Emitter) enqueue(title, content string) {
	now := time.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.batch) == 0 {
		e.firstAt = now
	}
	e.batch = append(e.batch, BatchItem{Title: title, Content: content})
	deadline := now.Add(e.quiet)
	if e.maxWait > 0 {
		if limit := e.firstAt.Add(e.maxWait); limit.Before(deadline) {
			deadline = limit
		}
	}
	delay := deadline.Sub(now)
	if delay < 0 {
		delay = 0
	}
	e.timerGen++
	generation := e.timerGen
	if e.timer != nil {
		e.timer.Stop()
	}
	e.timer = time.AfterFunc(delay, func() { e.timerFired(generation) })
}

// timerFired flushes the buffer unless the timer was superseded or the batch
// was already drained.
func (e *Emitter) timerFired(generation uint64) {
	e.mu.Lock()
	if generation != e.timerGen || len(e.batch) == 0 {
		e.mu.Unlock()
		return
	}
	items, cfg := e.takeBatchLocked()
	e.mu.Unlock()
	e.sendBatch(context.Background(), cfg, items)
}

// Drain removes and returns the buffered pushes without sending them, so a
// caller (the run summary) can fold them into its own message. The pending
// merge timer is stopped; a plain emitter has nothing buffered.
func (e *Emitter) Drain() []BatchItem {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.takeBatchLockedItems()
}

// Flush sends everything buffered right now as one message. A plain emitter
// has nothing buffered and returns nil.
func (e *Emitter) Flush(ctx context.Context) []Result {
	if e == nil || !e.batching() {
		return nil
	}
	e.mu.Lock()
	items, cfg := e.takeBatchLocked()
	e.mu.Unlock()
	return e.sendBatch(ctx, cfg, items)
}

// takeBatchLocked removes the buffer and disarms the timer. Caller holds e.mu.
func (e *Emitter) takeBatchLocked() ([]BatchItem, Config) {
	return e.takeBatchLockedItems(), e.cfg
}

// takeBatchLockedItems removes the buffer and disarms the timer. Caller holds e.mu.
func (e *Emitter) takeBatchLockedItems() []BatchItem {
	items := e.batch
	e.batch = nil
	e.firstAt = time.Time{}
	e.timerGen++
	if e.timer != nil {
		e.timer.Stop()
		e.timer = nil
	}
	return items
}

// sendBatch merges the items into one message and pushes it.
func (e *Emitter) sendBatch(ctx context.Context, cfg Config, items []BatchItem) []Result {
	if len(items) == 0 {
		return nil
	}
	title, body := MergeBatch(items)
	sender := e.Sender
	if sender == nil {
		sender = New(nil)
	}
	return sender.Send(ctx, cfg, title, body)
}

// accept snapshots the configuration and delivery policy in one critical
// section. Legacy sends enforce the event filter and dedup here. A structured
// delivery policy also receives disabled events (with Enabled=false) so state
// can clear, while enabled events still use the per-process dedup key before
// reaching the durable policy.
func (e *Emitter) accept(event, key string) (Config, DeliveryFunc, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	enabled := e.events.has(event)
	if e.delivery != nil {
		if !enabled {
			return e.cfg, e.delivery, true
		}
		if !e.rememberLocked(event, key) {
			return nil, nil, false
		}
		return e.cfg, e.delivery, true
	}
	if !enabled {
		return nil, nil, false
	}
	if !e.rememberLocked(event, key) {
		return nil, nil, false
	}
	return e.cfg, nil, true
}

func (e *Emitter) rememberLocked(event, key string) bool {
	if key == "" {
		return true
	}
	if e.seen == nil {
		e.seen = map[string]struct{}{}
	}
	token := event + "\x00" + key
	if _, ok := e.seen[token]; ok {
		return false
	}
	// The map only remembers what must not repeat; after a very long-lived
	// process, dropping the oldest entries changes nothing because their
	// batches are long gone.
	if len(e.seen) >= 512 {
		e.seen = map[string]struct{}{}
	}
	e.seen[token] = struct{}{}
	return true
}
