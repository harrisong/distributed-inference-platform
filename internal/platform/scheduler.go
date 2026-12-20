package platform

// Candidates are already ready, compatible and below the concurrency cap.
// Start at the round-robin cursor so equal scores rotate.
func selectWorker(candidates []*member, cursor uint64, strategy string, queueDepth int) *member {
	start := int(cursor % uint64(len(candidates)))
	best := candidates[start]
	if strategy == "" || strategy == "round-robin" {
		return best
	}
	score := func(w *member) float64 {
		if strategy == "least-in-flight" {
			return float64(w.Active)
		}
		ms := w.ServiceMS
		if ms == 0 {
			ms = 100
		}
		share := float64(queueDepth) / float64(len(candidates))
		return (1 + float64(w.Active) + share) * float64(ms)
	}
	for i := 1; i < len(candidates); i++ {
		candidate := candidates[(start+i)%len(candidates)]
		if score(candidate) < score(best) {
			best = candidate
		}
	}
	return best
}
