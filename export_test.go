package agentkit

// StartJoined is how many callers have waited for the start in flight of
// the deferred server labelled label, and zero with none in flight.
func StartJoined(k *Kit, label string) int {
	for _, dv := range k.deferredMCP {
		if dv.label != label {
			continue
		}
		dv.mu.Lock()
		defer dv.mu.Unlock()
		if dv.flight == nil {
			return 0
		}
		return dv.flight.joined
	}
	return 0
}
