package app

import (
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// The per-link guard of ADR 0049, "Order of checks and limits". It holds, for each link that exists:
// the open budget, the passcode verification budget, the wrong-passcode count and the lock that follows
// it, and the per-day set of addresses whose reads were audited.
//
// It is keyed by the share id and not by an address, a token or a caller, and an entry is created only
// after a row was found for the presented token. That is the whole point: the guard holds at most one
// entry per existing row, so it is never flushed under load, and no stream of new addresses or random
// tokens can reset a link's lock or its failure count. rateLimiter could not do this job: it drops its
// whole table under a flood of distinct keys, and its only operation counts every call whereas a lock
// must count failures alone.
//
// A restart clears the guard. That only shortens a lock or repeats an audit row (to the same daily
// ceiling); an outside caller cannot cause one. The clock is a parameter of the constructor so a test
// needs no sleep.
type shareGuard struct {
	mu    sync.Mutex
	now   func() time.Time
	links map[int64]*shareLinkState
}

type shareLinkState struct {
	openStart   time.Time
	opens       int
	verifyStart time.Time
	verifies    int
	failTimes   []time.Time // the last wrong-passcode instants, at most the configured maximum
	lockedUntil time.Time
	lockAudited string // the panel day a share.lock row was last written for

	readDay      string
	readAddrs    map[string]struct{}
	readOverflow bool

	touched time.Time
}

func newShareGuard(now func() time.Time) *shareGuard {
	if now == nil {
		now = time.Now
	}
	return &shareGuard{now: now, links: map[int64]*shareLinkState{}}
}

// state returns the link's entry, creating it. The caller holds mu, and must have found the row first.
func (g *shareGuard) state(id int64, now time.Time) *shareLinkState {
	st := g.links[id]
	if st == nil {
		st = &shareLinkState{}
		g.links[id] = st
	}
	st.touched = now
	return st
}

// allowOpen counts one open against the link's per-minute budget (step 3 of the open order) and reports
// whether it fits. It is a fixed window, like rateLimiter: up to twice the budget can pass across a
// boundary, which is acceptable for a ceiling whose job is to bound work, not to meter.
func (g *shareGuard) allowOpen(id int64, limit int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	st := g.state(id, now)
	if st.openStart.IsZero() || !now.Before(st.openStart.Add(time.Minute)) {
		st.openStart, st.opens = now, 0
	}
	if st.opens >= limit {
		return false
	}
	st.opens++
	return true
}

// allowVerify counts one passcode verification against the fixed budget that bounds bcrypt work.
func (g *shareGuard) allowVerify(id int64) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	st := g.state(id, now)
	if st.verifyStart.IsZero() || !now.Before(st.verifyStart.Add(time.Minute)) {
		st.verifyStart, st.verifies = now, 0
	}
	if st.verifies >= shareVerifyPerMinute {
		return false
	}
	st.verifies++
	return true
}

// locked reports whether the link is locked now, and for how much longer.
func (g *shareGuard) locked(id int64) (bool, time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.links[id]
	if st == nil {
		return false, 0
	}
	now := g.now()
	if now.Before(st.lockedUntil) {
		return true, st.lockedUntil.Sub(now)
	}
	return false, 0
}

// fail counts one wrong passcode. The failures are kept as instants, at most max of them, and a failure
// counts for window after it happened: max wrong passcodes inside any window of that length lock the
// link for one window, however a fixed boundary would have cut them, and a lock refuses a correct
// passcode as well. newlyLocked is true for the failure that took the lock.
func (g *shareGuard) fail(id int64, max int, window time.Duration) (newlyLocked bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	st := g.state(id, now)
	kept := st.failTimes[:0]
	for _, t := range st.failTimes {
		if now.Before(t.Add(window)) {
			kept = append(kept, t)
		}
	}
	kept = append(kept, now)
	if len(kept) > max {
		kept = kept[len(kept)-max:]
	}
	st.failTimes = kept
	if len(kept) >= max && !now.Before(st.lockedUntil) {
		st.lockedUntil = now.Add(window)
		return true
	}
	return false
}

// failures is the number of failures remembered, for tests and diagnostics.
func (g *shareGuard) failures(id int64) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if st := g.links[id]; st != nil {
		return len(st.failTimes)
	}
	return 0
}

// auditLockOnce is true the first time it is asked for a link on a panel day: the share.lock row is
// written once per link per day however often the link locks.
func (g *shareGuard) auditLockOnce(id int64, day string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.state(id, g.now())
	if st.lockAudited == day {
		return false
	}
	st.lockAudited = day
	return true
}

// auditRead decides whether a served open writes a share.read row: once per link per address per panel
// day, for at most shareReadAddressCeiling distinct addresses, then one overflow row and no more that
// day. The state is bounded by the number of links, which is why it lives here.
func (g *shareGuard) auditRead(id int64, addr, day string) (write, overflow bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.state(id, g.now())
	if st.readDay != day {
		st.readDay, st.readAddrs, st.readOverflow = day, map[string]struct{}{}, false
	}
	if _, seen := st.readAddrs[addr]; seen {
		return false, false
	}
	if len(st.readAddrs) < shareReadAddressCeiling {
		st.readAddrs[addr] = struct{}{}
		return true, false
	}
	if !st.readOverflow {
		st.readOverflow = true
		return true, true
	}
	return false, false
}

// forget drops a link's entry. It is called when a link ends (revoked, or found expired on an open) and
// when its row is deleted, so the guard never outlives the row it belongs to for long.
func (g *shareGuard) forget(ids ...int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, id := range ids {
		delete(g.links, id)
	}
}

// prune drops entries nothing has touched for two days and that are not locked: what is left behind
// when a row is removed by retention rather than by a request.
func (g *shareGuard) prune() {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	for id, st := range g.links {
		if now.Sub(st.touched) > 48*time.Hour && !now.Before(st.lockedUntil) {
			delete(g.links, id)
		}
	}
}

func (g *shareGuard) size() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.links)
}

// shareRuntime is the in-memory state of the feature, created on first use so a Server built by a test
// needs no constructor change. compare is the passcode check; tests replace it to count calls.
type shareRuntime struct {
	once       sync.Once
	guard      *shareGuard
	openRate   *rateLimiter // per client address, flood damping only (step 1)
	createRate *rateLimiter // per account
	createMu   sync.Mutex   // serialises the live-link count and the insert, so the cap is exact
	compare    func(hash, passcode []byte) error
}

func (s *Server) shareState() *shareRuntime {
	rt := &s.shareRT
	rt.once.Do(func() {
		rt.guard = newShareGuard(s.shareNow)
		rt.openRate = newRateLimiter()
		rt.createRate = newRateLimiter()
		if rt.compare == nil {
			rt.compare = bcrypt.CompareHashAndPassword
		}
	})
	return rt
}

// shareNow is the clock of the feature. A test sets shareClock before the first request.
func (s *Server) shareNow() time.Time {
	if s.shareClock != nil {
		return s.shareClock()
	}
	return time.Now()
}

// shareAddrKey is the key an address counts under: an IPv4 address as it is, an IPv6 address by its /64,
// so one subscriber cannot spend the per-address budget or the audit ceiling by rotating the low bits.
func shareAddrKey(addr string) string {
	ip := net.ParseIP(addr)
	if ip == nil {
		return addr
	}
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}
