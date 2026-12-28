package server

import (
	"io"

	"qas-poc/notify"
)

// The event batcher merges pushes that arrive close together into one message:
// the download batches of a run usually finish within seconds of each other,
// and a full-storage failure raises disk_low plus download_failed at once.
// Variables rather than constants so tests can shrink the windows.
var (
	notifyBatchQuiet   = notify.DefaultBatchQuiet
	notifyBatchMaxWait = notify.DefaultBatchMaxWait
)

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
	return s.downloads.alertEmitter()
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
