// Package dnsevict replaces a pod whose network came up broken. Such a pod
// never resolves a name, and restarting its container keeps the same network,
// so the only cure is a new pod. The kubelet evicts a pod that overfills a
// size-limited emptyDir, which needs no permission on the Kubernetes API.
package dnsevict

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// MinGap bounds evictions per unit, so that a cluster-wide DNS outage
	// cannot keep replacing the same pods.
	MinGap = time.Hour
	// fillBytes only has to exceed the volume's sizeLimit.
	fillBytes = 16 << 20

	lookupTimeout = 10 * time.Second
)

// Logger takes one event and its fields.
type Logger interface {
	Info(event string, fields map[string]any)
	Warn(event string, fields map[string]any)
	Error(event string, fields map[string]any)
}

// Watch evicts the pod when no lookup has been answered since it began.
type Watch struct {
	// Dir is the size-limited volume to overfill.
	Dir string
	// Record is a file that outlives the pod and holds the last eviction.
	Record string
	// Hosts are the names the unit depends on.
	Hosts []string
	After time.Duration
	Every time.Duration
	Log   Logger

	// Lookup, Now and Tick are the real ones outside tests.
	Lookup func(context.Context, string) error
	Now    func() time.Time
	Tick   func(time.Duration) <-chan time.Time
}

// Hosts picks the names worth looking up from addresses, which may be bare
// hosts or URLs. An IP address needs no lookup.
func Hosts(addresses ...string) []string {
	var hosts []string
	for _, a := range addresses {
		if strings.Contains(a, "://") {
			u, err := url.Parse(a)
			if err != nil {
				continue
			}
			a = u.Hostname()
		}
		if a != "" && net.ParseIP(a) == nil {
			hosts = append(hosts, a)
		}
	}
	return hosts
}

// Run watches until a lookup is answered, the pod has been told to go, or ctx
// ends. One answer disarms it for the life of the process: a unit that has
// worked is never evicted.
func (w Watch) Run(ctx context.Context) {
	if w.Lookup == nil {
		w.Lookup = func(ctx context.Context, host string) error {
			_, err := net.DefaultResolver.LookupHost(ctx, host)
			return err
		}
	}
	if w.Now == nil {
		w.Now = time.Now
	}
	if w.Tick == nil {
		w.Tick = time.After
	}
	if len(w.Hosts) == 0 {
		w.Log.Warn("dns_evict_off", map[string]any{"reason": "no host name to look up"})
		return
	}
	start := w.Now()
	held := false
	for {
		err := w.lookup(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		if waited := w.Now().Sub(start); waited >= w.After {
			last, ok := w.lastEviction()
			switch {
			case ok && w.Now().Sub(last) < MinGap:
				if !held {
					held = true
					w.Log.Warn("dns_evict_held", map[string]any{"last_eviction": last.UTC().Format(time.RFC3339), "error": err.Error()})
				}
			default:
				w.evict(waited, err)
				return
			}
		}
		select {
		case <-w.Tick(w.Every):
		case <-ctx.Done():
			return
		}
	}
}

// lookup returns nil when any host got an answer. "No such host" is an answer:
// it shows the resolver was reached.
func (w Watch) lookup(ctx context.Context) error {
	var failed error
	for _, host := range w.Hosts {
		c, cancel := context.WithTimeout(ctx, lookupTimeout)
		err := w.Lookup(c, host)
		cancel()
		var dns *net.DNSError
		if err == nil || errors.As(err, &dns) && dns.IsNotFound {
			return nil
		}
		failed = err
	}
	return failed
}

func (w Watch) lastEviction() (time.Time, bool) {
	b, err := os.ReadFile(w.Record)
	if err != nil {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(b)))
	return t, err == nil
}

func (w Watch) evict(waited time.Duration, cause error) {
	// Recorded first and never skipped: without the record nothing limits how
	// often the next pod would do this.
	if err := writeSynced(w.Record, []byte(w.Now().UTC().Format(time.RFC3339)+"\n")); err != nil {
		w.Log.Error("dns_evict_unrecorded", map[string]any{"error": err.Error()})
		return
	}
	w.Log.Error("dns_evict", map[string]any{
		"reason":   "no lookup has been answered since the process started; overfilling a volume so the kubelet replaces the pod",
		"waited_s": int(waited.Seconds()),
		"hosts":    w.Hosts,
		"error":    cause.Error(),
	})
	if err := writeSynced(filepath.Join(w.Dir, "evict-me"), make([]byte, fillBytes)); err != nil {
		w.Log.Error("dns_evict_failed", map[string]any{"error": err.Error()})
	}
}

func writeSynced(path string, b []byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Sync(), f.Close())
}
