package platform

import "testing"

func TestScheduling(t *testing.T) {
	fast := &member{Registration: Registration{ServiceMS: 10}, Active: 3}
	idle := &member{Registration: Registration{ServiceMS: 35}}
	pool := []*member{fast, idle}
	for _, test := range []struct {
		strategy string
		cursor   uint64
		queue    int
		want     *member
	}{{"round-robin", 0, 0, fast}, {"round-robin", 1, 0, idle}, {"least-in-flight", 0, 8, idle}, {"estimated-load", 0, 0, idle}, {"estimated-load", 1, 8, fast}} {
		if got := selectWorker(pool, test.cursor, test.strategy, test.queue); got != test.want {
			t.Errorf("incorrect selection for %+v", test)
		}
	}
}
