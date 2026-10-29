package k8s

import (
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/cache"
	clocktesting "k8s.io/utils/clock/testing"

	"github.com/deepworx/auspex/internal/config"
)

var epoch = time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

const retention = 10 * time.Minute

func historyPod(name string, created time.Time, ips ...string) *corev1.Pod {
	p := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: "shop", Name: name, UID: types.UID(name), CreationTimestamp: metav1.NewTime(created),
	}}
	for _, ip := range ips {
		p.Status.PodIPs = append(p.Status.PodIPs, corev1.PodIP{IP: ip})
	}
	return p
}

func withPhase(p *corev1.Pod, phase corev1.PodPhase) *corev1.Pod {
	p = p.DeepCopy()
	p.Status.Phase = phase
	return p
}

func deleting(p *corev1.Pod) *corev1.Pod {
	p = p.DeepCopy()
	p.DeletionTimestamp = new(metav1.NewTime(epoch))
	return p
}

// historyEvents drives the history as the Directory's feed does.
type historyEvents struct {
	d   *Directory
	clk *clocktesting.FakeClock
}

func (e historyEvents) observe(old, p *corev1.Pod) { e.d.history.observe(old, p) }
func (e historyEvents) forget(p *corev1.Pod)       { e.d.history.forget(p) }
func (e historyEvents) step(d time.Duration)       { e.clk.Step(d) }
func (e historyEvents) prune()                     { e.d.history.prune() }

// tombstone delivers p's deletion with its final state unknown, as an
// informer does after missing the delete event.
func (e historyEvents) tombstone(p *corev1.Pod) {
	e.d.Delete(cache.DeletedFinalStateUnknown{Key: p.Namespace + "/" + p.Name, Obj: p})
}

type lookup struct {
	ip   string
	at   time.Duration // relative to epoch
	want string        // pod name, or "" for no tenure
}

func TestHistory(t *testing.T) {
	t.Parallel()
	a := historyPod("a", epoch.Add(-time.Hour), "10.244.1.5", "fd00:244::5")
	b := historyPod("b", epoch, "10.244.1.5", "fd00:244::5")
	unbounded := historyPod("unbounded", time.Time{}, "10.244.1.5")
	cases := []struct {
		name       string
		events     func(historyEvents)
		lookups    []lookup
		tombstones int
	}{
		{
			name:   "live pod holds its IPs from creation",
			events: func(e historyEvents) { e.observe(nil, a) },
			lookups: []lookup{
				{"10.244.1.5", -2 * time.Hour, ""},
				{"10.244.1.5", -time.Hour, "a"},
				{"fd00:244::5", time.Hour, "a"},
				{"10.244.1.6", 0, ""},
			},
		},
		{
			name:    "pod without creation time holds its IPs since ever",
			events:  func(e historyEvents) { e.observe(nil, unbounded) },
			lookups: []lookup{{"10.244.1.5", -1000 * time.Hour, "unbounded"}},
		},
		{
			name: "deleted pod holds its IPs until seen deleted",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.forget(a)
			},
			lookups: []lookup{
				{"10.244.1.5", -time.Second, "a"},
				{"fd00:244::5", -time.Second, "a"},
				{"10.244.1.5", 0, ""},
			},
			tombstones: 1,
		},
		{
			name: "tombstone with unknown final state forgets like a delete",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.tombstone(a)
			},
			lookups: []lookup{
				{"10.244.1.5", -time.Second, "a"},
				{"10.244.1.5", 0, ""},
			},
			tombstones: 1,
		},
		{
			name: "forgetting an unknown pod is a no-op",
			events: func(e historyEvents) {
				e.forget(a)
				e.tombstone(b)
			},
		},
		{
			name: "terminated pod releases its IPs",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.step(time.Minute)
				e.observe(a, withPhase(a, corev1.PodSucceeded))
			},
			lookups: []lookup{
				{"10.244.1.5", 0, "a"},
				{"10.244.1.5", time.Minute, ""},
			},
			tombstones: 1,
		},
		{
			name: "pod releases an IP it no longer lists",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.step(time.Minute)
				e.observe(a, historyPod("a", a.CreationTimestamp.Time, "10.244.1.5"))
			},
			lookups: []lookup{
				{"fd00:244::5", 0, "a"},
				{"fd00:244::5", time.Minute, ""},
				{"10.244.1.5", time.Minute, "a"},
			},
			tombstones: 1,
		},
		{
			name: "reused IP resolves by start time",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.observe(nil, b)
				e.step(time.Minute)
				e.forget(a)
			},
			lookups: []lookup{
				{"10.244.1.5", -30 * time.Minute, "a"},
				{"fd00:244::5", 30 * time.Second, "a"},
				{"10.244.1.5", time.Minute, "b"},
				{"fd00:244::5", time.Hour, "b"},
			},
			tombstones: 1,
		},
		{
			name: "of two live pods the one not being deleted holds the IP",
			events: func(e historyEvents) {
				e.observe(nil, deleting(a))
				e.observe(nil, b)
			},
			lookups: []lookup{{"10.244.1.5", time.Second, "b"}},
		},
		{
			name: "of two live pods the newer holds the IP",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.observe(nil, b)
			},
			lookups: []lookup{
				{"10.244.1.5", -time.Second, "a"},
				{"10.244.1.5", time.Second, "b"},
			},
		},
		{
			name: "tombstone stops resolving once retention has passed",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.forget(a)
				e.step(retention - time.Second)
			},
			lookups:    []lookup{{"10.244.1.5", -time.Second, "a"}},
			tombstones: 1,
		},
		{
			name: "expired tombstone stops resolving before it is pruned",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.forget(a)
				e.step(retention)
			},
			lookups:    []lookup{{"10.244.1.5", -time.Second, ""}},
			tombstones: 1,
		},
		{
			name: "prune releases expired tombstones only",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.forget(a)
				e.step(time.Minute)
				e.observe(nil, b)
				e.forget(b)
				e.step(retention - time.Minute)
				e.prune()
			},
			lookups: []lookup{
				{"10.244.1.5", -time.Second, ""},
				{"10.244.1.5", 30 * time.Second, "b"},
			},
			tombstones: 1,
		},
		{
			name: "prune keeps live pods",
			events: func(e historyEvents) {
				e.observe(nil, a)
				e.step(100 * retention)
				e.prune()
			},
			lookups: []lookup{{"10.244.1.5", 0, "a"}},
		},
		{
			name: "oldest tombstones beyond the per-IP cap are dropped",
			events: func(e historyEvents) {
				for i := range maxIntervalsPerIP + 1 {
					p := historyPod(fmt.Sprintf("p%d", i), epoch.Add(time.Duration(i)*time.Second), "10.244.1.5")
					e.step(time.Second)
					e.observe(nil, p)
					e.forget(p)
				}
				e.observe(nil, historyPod("live", epoch.Add(time.Hour), "10.244.1.5"))
			},
			lookups: []lookup{
				{"10.244.1.5", 0, ""},
				{"10.244.1.5", 1 * time.Second, ""},
				{"10.244.1.5", 2 * time.Second, "p2"},
				{"10.244.1.5", 8 * time.Second, "p8"},
				{"10.244.1.5", time.Hour, "live"},
			},
			tombstones: maxIntervalsPerIP - 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clk := clocktesting.NewFakeClock(epoch)
			cfg := config.Default().Kubernetes
			cfg.TombstoneRetention = retention
			d := NewDirectory(cfg, clk)

			tc.events(historyEvents{d: d, clk: clk})

			for _, l := range tc.lookups {
				w, ok := d.history.lookup(l.ip, epoch.Add(l.at))
				if got := w.Pod; got != l.want || ok != (l.want != "") {
					t.Errorf("lookup(%s, epoch%+v) = %q, %t; want %q", l.ip, l.at, got, ok, l.want)
				}
			}
			if got := d.history.tombstones(); got != tc.tombstones {
				t.Errorf("tombstones = %d, want %d", got, tc.tombstones)
			}
		})
	}
}

// A tombstone keeps the workload its pod had when it ended, including the
// labels it was trimmed to, even after its owner and namespace are gone.
func TestTombstoneKeepsWorkloadAtDeletion(t *testing.T) {
	t.Parallel()
	clk := clocktesting.NewFakeClock(epoch)
	cfg := config.Default().Kubernetes
	cfg.PodLabels = []string{"team"}
	cfg.NamespaceLabels = []string{"tier"}
	d := NewDirectory(cfg, clk)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop", Labels: map[string]string{"tier": "prod"}}}
	p := historyPod("a", epoch.Add(-time.Hour), "10.244.1.5")
	p.Labels = map[string]string{"team": "shop", "pod-template-hash": "7d9c"}
	p.OwnerReferences = []metav1.OwnerReference{{APIVersion: "apps/v1", Kind: "StatefulSet", Name: "frontend", Controller: new(true)}}
	d.Upsert(ns)
	d.Upsert(p)

	d.Delete(cache.DeletedFinalStateUnknown{Key: "shop/a", Obj: p})
	d.Delete(ns)

	w, _ := d.history.lookup("10.244.1.5", epoch.Add(-time.Second))
	if w.OwnerName != "frontend" || w.PodLabels["team"] != "shop" || len(w.PodLabels) != 1 || w.NamespaceLabels["tier"] != "prod" {
		t.Errorf("tombstone workload = %+v", w)
	}
}
