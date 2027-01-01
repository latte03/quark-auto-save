package notify

import "context"

// DeliveryFunc replaces the emitter's low-level channel send. Emitters use it
// in the console to route alerts through incident tracking and success digests.
// Alert.Enabled reports whether the user currently subscribes to the event;
// delivery policies still observe disabled outcomes so recovery state cannot
// become stale.
type DeliveryFunc func(context.Context, Alert, Config) []Result

// Alert is one accepted notification before presentation. Key is the
// per-process dedup key; the other metadata lets a delivery policy identify a
// durable incident or add a structured success item without parsing text.
type Alert struct {
	Event       string
	Key         string
	Content     string
	IncidentKey string
	Fingerprint string
	Label       string
	Success     *SuccessNotice
	Enabled     bool
}

// SetDelivery installs a structured delivery policy. It must be called before
// alerts start arriving; a delivery policy bypasses the legacy short batching
// window because it owns its own timing.
func (e *Emitter) SetDelivery(delivery DeliveryFunc) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.delivery = delivery
	e.mu.Unlock()
}
