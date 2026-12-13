package notify

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
)

// Event-granularity alerts. push_config.events selects which of them are
// pushed; the run summary switch (QUARK_RUN_NOTIFY) is separate and does not
// depend on this list, and neither does the daily sign push.
const (
	EventDownloadDone   = "download_done"
	EventDownloadFailed = "download_failed"
	EventDiskLow        = "disk_low"
	EventTaskFailed     = "task_failed"
)

// eventTitles are the push titles of the built-in events. A title is part of
// the event's meaning, so it lives next to the event name instead of being
// repeated by every caller.
var eventTitles = map[string]string{
	EventDownloadDone:   "【夸克自动转存】下载完成",
	EventDownloadFailed: "【夸克自动转存】下载失败",
	EventDiskLow:        "【夸克自动转存】磁盘空间不足",
	EventTaskFailed:     "【夸克自动转存】任务失败",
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
}

// NewEmitter binds an emitter to one push configuration.
func NewEmitter(sender *Sender, cfg Config) *Emitter {
	events, unknown := cfg.resolveEvents()
	warnUnknownEvents(sender, unknown)
	return &Emitter{Sender: sender, cfg: cfg, events: events, seen: map[string]struct{}{}}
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
func (e *Emitter) Emit(ctx context.Context, event, key, content string) []Result {
	if e == nil || strings.TrimSpace(content) == "" {
		return nil
	}
	cfg, ok := e.accept(event, key)
	if !ok {
		return nil
	}
	sender := e.Sender
	if sender == nil {
		sender = New(nil)
	}
	title := EventTitle(event)
	if title == "" {
		title = "【夸克自动转存】"
	}
	return sender.Send(ctx, cfg, title, content)
}

// accept checks the event filter and records (event, key) in one critical
// section, and returns the configuration the push must use. Recording before the
// channel calls means two concurrent emits of one subject cannot both get
// through.
func (e *Emitter) accept(event, key string) (Config, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.events.has(event) {
		return nil, false
	}
	if key != "" {
		if e.seen == nil {
			e.seen = map[string]struct{}{}
		}
		token := event + "\x00" + key
		if _, ok := e.seen[token]; ok {
			return nil, false
		}
		// The map only remembers what must not repeat; after a very long-lived
		// process, dropping the oldest entries changes nothing because their
		// batches are long gone.
		if len(e.seen) >= 512 {
			e.seen = map[string]struct{}{}
		}
		e.seen[token] = struct{}{}
	}
	return e.cfg, true
}
