package k8s

import (
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/clock"
)

// maxIntervalsPerIP bounds each IP's history. Beyond it the oldest
// tombstones are dropped first.
const maxIntervalsPerIP = 8

// pruneInterval is how often expired tombstones are released.
const pruneInterval = time.Minute

// tenure is one pod's hold on an IP: from its creation until it was seen
// deleted, terminated or without that IP. A zero from is unbounded.
type tenure struct {
	uid   types.UID
	from  time.Time
	until time.Time
	// pod is the live pod; frozen replaces it once the tenure ends, so a
	// tombstone keeps the workload it had.
	pod    *corev1.Pod
	frozen Workload
}

func (t *tenure) ended() bool { return !t.until.IsZero() }

func (t *tenure) contains(at time.Time) bool {
	return (t.from.IsZero() || !at.Before(t.from)) && (!t.ended() || at.Before(t.until))
}

// history records, per IP, which pods held it when. Lookups pick the tenure
// containing an entry's start time, so pod IP reuse and connections that
// outlive their pod are attributed to the right pod.
type history struct {
	clock     clock.PassiveClock
	retention time.Duration
	workload  func(*corev1.Pod) Workload

	mu   sync.RWMutex
	byIP map[string][]*tenure
}

func newHistory(clk clock.PassiveClock, retention time.Duration, workload func(*corev1.Pod) Workload) *history {
	return &history{clock: clk, retention: retention, workload: workload, byIP: map[string][]*tenure{}}
}

// observe records the current state of p, replacing old.
func (h *history) observe(old, p *corev1.Pod) {
	held := heldIPs(p)
	h.mu.Lock()
	defer h.mu.Unlock()
	if old != nil {
		for _, ip := range heldIPs(old) {
			if !slices.Contains(held, ip) {
				h.end(ip, old)
			}
		}
	}
	if terminated(p) {
		h.endAll(p)
		return
	}
	for _, ip := range held {
		if t := h.current(ip, p.UID); t != nil {
			t.pod = p
			continue
		}
		h.byIP[ip] = capped(append(h.byIP[ip], &tenure{uid: p.UID, from: p.CreationTimestamp.Time, pod: p}))
	}
}

// forget ends every tenure of a deleted pod.
func (h *history) forget(p *corev1.Pod) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.endAll(p)
}

func (h *history) endAll(p *corev1.Pod) {
	for _, ip := range heldIPs(p) {
		h.end(ip, p)
	}
}

func (h *history) end(ip string, p *corev1.Pod) {
	t := h.current(ip, p.UID)
	if t == nil {
		return
	}
	t.until = h.clock.Now()
	t.frozen = h.workload(p)
	t.pod = nil
}

func (h *history) current(ip string, uid types.UID) *tenure {
	for _, t := range h.byIP[ip] {
		if t.uid == uid && !t.ended() {
			return t
		}
	}
	return nil
}

// lookup returns the workload that held ip at the given time. Among
// overlapping tenures the one that ended first wins: a successor's creation
// can predate its predecessor's deletion, but it gets the IP only after.
func (h *history) lookup(ip string, at time.Time) (Workload, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	now := h.clock.Now()
	var best *tenure
	for _, t := range h.byIP[ip] {
		if h.expired(t, now) || !t.contains(at) {
			continue
		}
		if best == nil || precedes(t, best) {
			best = t
		}
	}
	switch {
	case best == nil:
		return Workload{}, false
	case best.ended():
		return best.frozen, true
	default:
		return h.workload(best.pod), true
	}
}

func precedes(a, b *tenure) bool {
	switch {
	case a.ended() && b.ended():
		return a.until.Before(b.until)
	case a.ended() != b.ended():
		return a.ended()
	case (a.pod.DeletionTimestamp == nil) != (b.pod.DeletionTimestamp == nil):
		return a.pod.DeletionTimestamp == nil
	default:
		return a.from.After(b.from)
	}
}

func (h *history) expired(t *tenure, now time.Time) bool {
	return t.ended() && now.Sub(t.until) >= h.retention
}

// prune releases expired tombstones.
func (h *history) prune() {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.clock.Now()
	for ip, tenures := range h.byIP {
		kept := tenures[:0]
		for _, t := range tenures {
			if !h.expired(t, now) {
				kept = append(kept, t)
			}
		}
		clear(tenures[len(kept):])
		if len(kept) == 0 {
			delete(h.byIP, ip)
		} else {
			h.byIP[ip] = kept
		}
	}
}

// tombstones counts deleted or terminated pods still held, once per pod
// regardless of how many IPs it had.
func (h *history) tombstones() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	pods := map[types.UID]struct{}{}
	for _, tenures := range h.byIP {
		for _, t := range tenures {
			if t.ended() {
				pods[t.uid] = struct{}{}
			}
		}
	}
	return len(pods)
}

// capped drops the oldest tombstones beyond maxIntervalsPerIP. Live tenures
// are never dropped.
func capped(tenures []*tenure) []*tenure {
	for len(tenures) > maxIntervalsPerIP {
		oldest := -1
		for i, t := range tenures {
			if t.ended() && (oldest < 0 || t.until.Before(tenures[oldest].until)) {
				oldest = i
			}
		}
		if oldest < 0 {
			return tenures
		}
		tenures = append(tenures[:oldest], tenures[oldest+1:]...)
	}
	return tenures
}

// terminated pods have released their IPs even though status still lists
// them.
func terminated(p *corev1.Pod) bool {
	return p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed
}

func heldIPs(p *corev1.Pod) []string {
	keys, _ := podIPs(p)
	return keys
}
