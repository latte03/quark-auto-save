package server

import (
	"io"
	"path/filepath"

	"qas-poc/notify"
)

// The event batcher remains the fallback for plain emitters and tests. The
// console installs a structured delivery policy, so failures enter durable
// incident tracking and successes enter the periodic digest instead. A
// full-storage failure emits only the disk_low root cause, never the derived
// download_failed event. Variables let tests shrink the legacy batch windows.
var (
	notifyBatchQuiet   = notify.DefaultBatchQuiet
	notifyBatchMaxWait = notify.DefaultBatchMaxWait
)

const notificationStateFileName = "notification_state.json"

// attachEventAlerts binds the download queue to the event alerts of the push
// configuration the console has right now.
//
// The queue lives as long as the process, so the binding is done once at
// startup: a batch restored from downloads.json can fail its prepare (a storage
// space that is not mounted yet) before any task run has happened, and the user
// still needs that alert. run_exec binds again before every real run so a
// configuration change applies to the whole process; the queue owns exactly one
// emitter and a re-bind only refreshes its configuration, so there are never two
// emitters that could push the same event.
//
// The CLI (`qas run`) builds no download queue at all, so it has no batches and
// nothing to bind here; its sign/run notifications keep their own path.
func (s *Server) attachEventAlerts() *notify.Emitter {
	if s.downloads == nil || s.store == nil {
		return nil
	}
	s.downloads.bindAlerts(notify.New(s.alertWriter()), s.store.Push())
	emitter := s.downloads.alertEmitter()
	if s.notifications != nil {
		emitter.SetDelivery(s.notifications.DeliverAlert)
	}
	return emitter
}

// alertWriter is where the event pushes log to. A batch can finish long after
// the run that queued it, so the process log is their home: the run log of that
// run may already be finalized.
func (s *Server) alertWriter() io.Writer {
	if s.logger == nil {
		return io.Discard
	}
	return s.logger.Writer()
}

// FlushNotifications stores the current digest and incident state. Pending
// success items are intentionally not sent early during shutdown.
func (s *Server) FlushNotifications() {
	if s == nil || s.notifications == nil {
		return
	}
	s.notifications.Close()
}

// notificationStatePath exposes the persisted location for diagnostics/tests.
func (s *Server) notificationStatePath() string {
	if s == nil || s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, notificationStateFileName)
}
