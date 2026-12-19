package netctl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/adover06/mineport/internal/validate"
)

// Options configure a Controller.
type Options struct {
	AP       APSpec
	Fallback APSpec
	Ethernet EthSpec
	// ShareNAT enables NAT to Ethernet in SHARE mode.
	ShareNAT bool

	StepTimeout    time.Duration // per backend call; default 30s
	VerifyTimeout  time.Duration // waiting for a mode to come up; default 45s
	ConfirmTimeout time.Duration // provisional change deadline; default 120s
	PollInterval   time.Duration // verification polling; default 1s

	// RecoveryFlag: if this file exists, Recover enters FALLBACK and removes it.
	RecoveryFlag string

	// AutoRoadtrip: when the joined Wi-Fi (CLIENT/SHARE) is missing at boot,
	// or has been gone this long while running, switch to ROADTRIP so the box
	// stays reachable on its own network. 0 disables (boot then goes straight
	// to FALLBACK, as before).
	AutoRoadtrip time.Duration

	DryRun bool
	Store  Store
	Log    *slog.Logger
	Now    func() time.Time
}

// Controller serializes network transitions and guarantees that each one
// ends in either the requested mode, the previous mode, or FALLBACK.
type Controller struct {
	b Backend
	o Options

	tx sync.Mutex // held for the duration of a transaction

	mu       sync.Mutex // guards the fields below
	mode     Mode
	lastGood *Request
	pending  *Pending
	timer    *time.Timer
}

func New(b Backend, o Options) (*Controller, error) {
	if o.StepTimeout == 0 {
		o.StepTimeout = 30 * time.Second
	}
	if o.VerifyTimeout == 0 {
		o.VerifyTimeout = 45 * time.Second
	}
	if o.ConfirmTimeout == 0 {
		o.ConfirmTimeout = 120 * time.Second
	}
	if o.PollInterval == 0 {
		o.PollInterval = time.Second
	}
	if o.Store == nil {
		o.Store = &MemStore{}
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if err := validateAP(o.AP); err != nil {
		return nil, fmt.Errorf("ap: %w", err)
	}
	if err := validateAP(o.Fallback); err != nil {
		return nil, fmt.Errorf("fallback ap: %w", err)
	}
	j, err := o.Store.Load()
	if err != nil {
		o.Log.Warn("net journal unreadable; starting fresh", "err", err)
		j = Journal{Mode: ModeUnknown}
	}
	return &Controller{b: b, o: o, mode: j.Mode, lastGood: j.LastGood, pending: j.Pending}, nil
}

func validateAP(a APSpec) error {
	if err := validate.SSID(a.SSID); err != nil {
		return err
	}
	if err := validate.PSK(a.PSK); err != nil {
		return err
	}
	if _, err := validate.IPv4Prefix(a.Address); err != nil {
		return err
	}
	return validate.Channel24(a.Channel)
}

// Mode returns the current committed mode.
func (c *Controller) Mode() Mode {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mode
}

// PendingTx returns the transaction awaiting confirmation, if any.
func (c *Controller) PendingTx() *Pending {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil || c.pending.ConfirmBy.IsZero() {
		return nil
	}
	p := *c.pending
	return &p
}

// Status passes through to the backend.
func (c *Controller) Status(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, c.o.StepTimeout)
	defer cancel()
	return c.b.Status(ctx)
}

// ValidateRequest checks a request without touching anything.
func ValidateRequest(r Request) error {
	if !r.Mode.Valid() {
		return fmt.Errorf("unknown mode %q", r.Mode)
	}
	if r.Mode.NeedsUpstream() {
		if err := validate.SSID(r.SSID); err != nil {
			return err
		}
		if err := validate.OptionalPSK(r.PSK); err != nil {
			return err
		}
	} else if r.SSID != "" || r.PSK != "" {
		return fmt.Errorf("mode %s does not take an SSID or password", r.Mode)
	}
	return nil
}

type step struct {
	desc string
	do   func(ctx context.Context) error
}

// expect is the observable state a mode must reach.
type expect struct {
	wifi         WifiState
	ssid         string
	checkSharing bool
	sharing      bool
}

func (e expect) check(s Status) error {
	if e.wifi != "" {
		if s.Wifi.State != e.wifi || s.Wifi.SSID != e.ssid {
			return fmt.Errorf("wifi is %s %q, want %s %q", s.Wifi.State, s.Wifi.SSID, e.wifi, e.ssid)
		}
		if s.Wifi.Addr == "" {
			return fmt.Errorf("wifi %s %q has no IP address yet", e.wifi, e.ssid)
		}
	}
	if e.checkSharing && s.Sharing != e.sharing {
		return fmt.Errorf("internet sharing is %v, want %v", s.Sharing, e.sharing)
	}
	return nil
}

// plan turns a request into steps and the expected end state. It reads but
// never changes backend state.
func (c *Controller) plan(r Request, st Status) ([]step, expect, []string, error) {
	var steps []step
	var warn []string
	var ex expect
	if r.Mode != ModeFallback && !st.Wifi.Present {
		return nil, ex, nil, ErrWifiUnavailable
	}
	if st.Ethernet.Present {
		steps = append(steps, step{
			fmt.Sprintf("ensure Ethernet %s is up at %s with DHCP for clients", st.Ethernet.Device, c.o.Ethernet.Address),
			func(ctx context.Context) error { return c.b.EnsureEthernet(ctx, c.o.Ethernet) },
		})
	} else {
		warn = append(warn, "no Ethernet interface: direct-cable access is unavailable")
	}
	sharing := r.Mode == ModeShare && c.o.ShareNAT
	switch r.Mode {
	case ModeRoadtrip, ModeFallback:
		ap := c.o.AP
		if r.Mode == ModeFallback {
			ap = c.o.Fallback
			ap.Recovery = true
		}
		steps = append(steps,
			step{"disable Internet sharing to Ethernet", func(ctx context.Context) error { return c.b.SetSharing(ctx, false) }},
		)
		if st.Wifi.Present {
			steps = append(steps, step{
				fmt.Sprintf("start access point %q on %s at %s", ap.SSID, st.Wifi.Device, ap.Address),
				func(ctx context.Context) error { return c.b.StartAP(ctx, ap) },
			})
			ex = expect{wifi: WifiAP, ssid: ap.SSID}
		} else {
			warn = append(warn, "no Wi-Fi interface: fallback is Ethernet-only")
		}
		ex.checkSharing, ex.sharing = true, false
	case ModeClient, ModeShare:
		pw := "open network or saved password"
		if r.PSK != "" {
			pw = "password provided"
		}
		cs := ClientSpec{SSID: r.SSID, PSK: r.PSK}
		steps = append(steps, step{
			fmt.Sprintf("join Wi-Fi %q on %s (%s)", r.SSID, st.Wifi.Device, pw),
			func(ctx context.Context) error { return c.b.JoinWifi(ctx, cs) },
		})
		desc := "disable Internet sharing to Ethernet"
		if sharing {
			desc = "enable Internet sharing (NAT) from Wi-Fi to Ethernet"
		}
		steps = append(steps, step{desc, func(ctx context.Context) error { return c.b.SetSharing(ctx, sharing) }})
		ex = expect{wifi: WifiClient, ssid: r.SSID, checkSharing: true, sharing: sharing}
		if r.Mode == ModeShare && !st.Ethernet.Present {
			warn = append(warn, "SHARE mode without Ethernet shares nothing")
		}
	}
	return steps, ex, warn, nil
}

func describe(steps []step) []string {
	out := make([]string, len(steps))
	for i, s := range steps {
		out[i] = s.desc
	}
	return out
}

func newTxID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Apply performs a mode change transaction. The caller's ctx only bounds
// how long Apply waits to start; once started, the transaction (including
// any rollback) runs to completion even if the caller goes away — the
// browser that requested a Wi-Fi change is often the first thing to lose
// connectivity.
func (c *Controller) Apply(ctx context.Context, r Request) (Result, error) {
	if err := ValidateRequest(r); err != nil {
		return Result{To: r.Mode, Error: err.Error()}, err
	}
	if !c.tx.TryLock() {
		return Result{To: r.Mode, Error: ErrBusy.Error()}, ErrBusy
	}
	defer c.tx.Unlock()
	ctx = context.WithoutCancel(ctx)

	from := c.Mode()
	res := Result{TxID: newTxID(), From: from, To: r.Mode, Mode: from}
	log := c.o.Log.With("tx", res.TxID, "from", from, "to", r.Mode)

	if c.PendingTx() != nil {
		err := errors.New("confirm or wait for the previous change before making another")
		res.Error = err.Error()
		return res, err
	}

	st, err := c.statusCtx(ctx)
	if err != nil {
		res.Error = "reading network status: " + err.Error()
		return res, err
	}
	steps, ex, warn, err := c.plan(r, st)
	res.Steps, res.Warnings = describe(steps), warn
	if err != nil {
		res.Error = err.Error()
		log.Warn("net transition rejected", "err", err)
		return res, err
	}
	if c.o.DryRun {
		res.Outcome = OutcomeDryRun
		log.Info("net transition dry-run", "steps", res.Steps)
		return res, nil
	}

	snap, err := c.snapshotCtx(ctx)
	if err != nil {
		res.Error = "snapshot failed, nothing changed: " + err.Error()
		log.Error("net snapshot failed; aborting before any change", "err", err)
		return res, err
	}
	snap.Mode = from
	p := &Pending{TxID: res.TxID, From: from, To: stripSecret(r), Snapshot: snap, Started: c.o.Now()}
	if err := c.persist(func(j *Journal) { j.Pending = p }); err != nil {
		res.Error = "cannot write journal, nothing changed: " + err.Error()
		log.Error("net journal write failed; aborting before any change", "err", err)
		return res, err
	}

	log.Info("net transition start", "steps", res.Steps)
	if err := c.runAndVerify(ctx, log, steps, ex); err != nil {
		log.Error("net transition failed; rolling back", "err", err)
		res.Error = err.Error()
		res.Outcome, res.Mode = c.rollback(ctx, log, snap)
		return res, err
	}

	if r.Provisional {
		deadline := c.o.Now().Add(c.o.ConfirmTimeout)
		p.ConfirmBy = deadline
		c.mu.Lock()
		c.pending = p
		c.mode = r.Mode
		c.mu.Unlock()
		_ = c.persist(func(j *Journal) { j.Pending = p; j.Mode = r.Mode })
		c.armTimer(p.TxID, snap)
		res.Outcome, res.Mode, res.ConfirmBy = OutcomePending, r.Mode, deadline
		log.Info("net transition awaiting confirmation", "confirm_by", deadline)
		return res, nil
	}
	c.commit(r)
	res.Outcome, res.Mode = OutcomeApplied, r.Mode
	log.Info("net transition applied")
	return res, nil
}

func stripSecret(r Request) Request {
	r.PSK = ""
	return r
}

func (c *Controller) statusCtx(ctx context.Context) (Status, error) {
	ctx, cancel := context.WithTimeout(ctx, c.o.StepTimeout)
	defer cancel()
	return c.b.Status(ctx)
}

func (c *Controller) snapshotCtx(ctx context.Context) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, c.o.StepTimeout)
	defer cancel()
	return c.b.Snapshot(ctx)
}

func (c *Controller) runAndVerify(ctx context.Context, log *slog.Logger, steps []step, ex expect) error {
	for i, s := range steps {
		sctx, cancel := context.WithTimeout(ctx, c.o.StepTimeout)
		err := s.do(sctx)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				err = fmt.Errorf("timed out: %w", err)
			}
			return fmt.Errorf("step %d (%s): %w", i+1, s.desc, err)
		}
		log.Debug("net step done", "step", s.desc)
	}
	return c.verify(ctx, ex)
}

// verify polls backend status until ex holds or VerifyTimeout elapses.
func (c *Controller) verify(ctx context.Context, ex expect) error {
	ctx, cancel := context.WithTimeout(ctx, c.o.VerifyTimeout)
	defer cancel()
	t := time.NewTicker(c.o.PollInterval)
	defer t.Stop()
	var last error
	for {
		st, err := c.b.Status(ctx)
		if err == nil {
			if last = ex.check(st); last == nil {
				return nil
			}
		} else {
			last = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %v", ErrVerifyTimeout, last)
		case <-t.C:
		}
	}
}

// rollback restores snap; if that fails, it enters FALLBACK.
func (c *Controller) rollback(ctx context.Context, log *slog.Logger, snap Snapshot) (Outcome, Mode) {
	err := c.restore(ctx, snap)
	if err == nil {
		log.Warn("net rollback succeeded", "mode", snap.Mode)
		c.mu.Lock()
		c.mode, c.pending = snap.Mode, nil
		c.mu.Unlock()
		_ = c.persist(func(j *Journal) { j.Mode, j.Pending = snap.Mode, nil })
		return OutcomeRolledBack, snap.Mode
	}
	log.Error("net rollback failed; entering FALLBACK", "err", err)
	if ferr := c.fallback(ctx, log); ferr != nil {
		return OutcomeFallbackFailed, ModeFallback
	}
	return OutcomeFallback, ModeFallback
}

func (c *Controller) restore(ctx context.Context, snap Snapshot) error {
	var ex expect
	switch snap.Wifi {
	case WifiAP, WifiClient:
		ex = expect{wifi: snap.Wifi, ssid: snap.SSID, checkSharing: true, sharing: snap.Sharing}
	default:
		// We can't verify that an "off"/unknown state is reachable, so treat
		// it as unrestorable and let fallback guarantee an AP.
		return fmt.Errorf("%w: wifi was %q", ErrUnrestorable, snap.Wifi)
	}
	rctx, cancel := context.WithTimeout(ctx, c.o.StepTimeout)
	err := c.b.Restore(rctx, snap)
	cancel()
	if err != nil {
		return fmt.Errorf("restore: %w", err)
	}
	return c.verify(ctx, ex)
}

// fallback brings up the recovery AP and Ethernet. It is the last line of
// defence and tries every step even if earlier ones fail.
func (c *Controller) fallback(ctx context.Context, log *slog.Logger) error {
	st, _ := c.statusCtx(ctx)
	steps, ex, _, _ := c.plan(Request{Mode: ModeFallback}, st)
	var errs []error
	for _, s := range steps {
		sctx, cancel := context.WithTimeout(ctx, c.o.StepTimeout)
		if err := s.do(sctx); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.desc, err))
		}
		cancel()
	}
	if err := c.verify(ctx, ex); err != nil {
		errs = append(errs, err)
	}
	c.mu.Lock()
	c.mode, c.pending = ModeFallback, nil
	c.mu.Unlock()
	_ = c.persist(func(j *Journal) { j.Mode, j.Pending = ModeFallback, nil })
	if len(errs) > 0 {
		err := fmt.Errorf("%w: %w", ErrFallbackFailed, errors.Join(errs...))
		log.Error("net FALLBACK FAILED; Ethernet/physical recovery required", "err", err)
		return err
	}
	log.Warn("net FALLBACK active", "ssid", c.o.Fallback.SSID)
	return nil
}

func (c *Controller) commit(r Request) {
	r = stripSecret(r)
	r.Provisional = false
	c.mu.Lock()
	c.mode, c.pending = r.Mode, nil
	if r.Mode != ModeFallback {
		c.lastGood = &r
	}
	lg := c.lastGood
	c.mu.Unlock()
	_ = c.persist(func(j *Journal) { j.Mode, j.Pending, j.LastGood = r.Mode, nil, lg })
}

func (c *Controller) persist(f func(*Journal)) error {
	c.mu.Lock()
	j := Journal{Mode: c.mode, LastGood: c.lastGood, Pending: c.pending}
	c.mu.Unlock()
	f(&j)
	err := c.o.Store.Save(j)
	if err != nil {
		c.o.Log.Error("net journal save failed", "err", err)
	}
	return err
}

func (c *Controller) armTimer(txID string, snap Snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(c.o.ConfirmTimeout, func() { c.expire(txID, snap) })
}

// expire reverts an unconfirmed provisional change.
func (c *Controller) expire(txID string, snap Snapshot) {
	c.tx.Lock()
	defer c.tx.Unlock()
	c.mu.Lock()
	stillPending := c.pending != nil && c.pending.TxID == txID
	c.mu.Unlock()
	if !stillPending {
		return
	}
	log := c.o.Log.With("tx", txID)
	log.Warn("net change not confirmed in time; reverting")
	c.rollback(context.Background(), log, snap)
}

// Confirm commits a provisional change. Calling it proves the admin can
// still reach CraftBox over the new configuration.
func (c *Controller) Confirm(txID string) (Result, error) {
	c.tx.Lock()
	defer c.tx.Unlock()
	c.mu.Lock()
	p := c.pending
	if p == nil || p.ConfirmBy.IsZero() || p.TxID != txID {
		c.mu.Unlock()
		return Result{TxID: txID}, ErrNoPending
	}
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.mu.Unlock()
	c.commit(p.To)
	c.o.Log.Info("net transition confirmed", "tx", txID, "mode", p.To.Mode)
	return Result{TxID: txID, From: p.From, To: p.To.Mode, Mode: p.To.Mode, Outcome: OutcomeConfirmed}, nil
}

// Recover runs once at daemon start. It handles, in order:
//  1. the physical recovery flag → FALLBACK;
//  2. an unfinished/unconfirmed transaction from before a crash → rollback;
//  3. a committed mode that is not actually up → re-apply, else FALLBACK.
func (c *Controller) Recover(ctx context.Context) Result {
	c.tx.Lock()
	defer c.tx.Unlock()
	ctx = context.WithoutCancel(ctx)
	res := Result{TxID: newTxID(), From: c.Mode()}
	log := c.o.Log.With("tx", res.TxID, "phase", "recover")

	if c.o.RecoveryFlag != "" {
		if _, err := os.Stat(c.o.RecoveryFlag); err == nil {
			log.Warn("recovery flag present; entering FALLBACK", "flag", c.o.RecoveryFlag)
			if err := os.Remove(c.o.RecoveryFlag); err != nil {
				log.Error("could not remove recovery flag", "err", err)
			}
			return c.recoverFallback(ctx, log, res)
		}
	}

	c.mu.Lock()
	p := c.pending
	c.mu.Unlock()
	if p != nil {
		log.Warn("unfinished transaction found at startup; rolling back", "pending_tx", p.TxID, "to", p.To.Mode)
		res.Outcome, res.Mode = c.rollback(ctx, log, p.Snapshot)
		return res
	}

	mode := c.Mode()
	if !mode.Valid() {
		// CraftBox has never committed a mode (fresh install). Don't touch a
		// network we didn't configure: the admin may be connected through it.
		log.Info("no committed network mode; leaving network untouched")
		res.Outcome, res.Mode = OutcomeUnmanaged, mode
		return res
	}
	st, err := c.statusCtx(ctx)
	if err == nil {
		if _, ex, _, perr := c.plan(c.requestFor(mode), st); perr == nil && c.verify(ctx, ex) == nil {
			res.Outcome, res.Mode = OutcomeApplied, mode
			log.Info("network state OK at startup", "mode", mode)
			return res
		}
	}
	if mode.NeedsUpstream() && c.o.AutoRoadtrip > 0 {
		log.Warn("saved Wi-Fi not available at startup; switching to ROADTRIP", "mode", mode)
		if r, ok := c.autoRoadtripLocked(ctx, log, res); ok {
			return r
		}
	}
	log.Warn("committed mode not active at startup; entering FALLBACK", "mode", mode)
	return c.recoverFallback(ctx, log, res)
}

// autoRoadtripLocked brings up CraftBox's own AP and commits ROADTRIP. The
// caller holds c.tx. On failure nothing is committed and ok is false.
func (c *Controller) autoRoadtripLocked(ctx context.Context, log *slog.Logger, res Result) (Result, bool) {
	req := Request{Mode: ModeRoadtrip}
	st, err := c.statusCtx(ctx)
	if err != nil {
		log.Error("auto road trip: status failed", "err", err)
		return res, false
	}
	steps, ex, _, err := c.plan(req, st)
	if err != nil {
		log.Error("auto road trip: cannot plan", "err", err)
		return res, false
	}
	if err := c.runAndVerify(ctx, log, steps, ex); err != nil {
		log.Error("auto road trip failed", "err", err)
		return res, false
	}
	c.commit(req)
	res.To, res.Mode, res.Outcome = ModeRoadtrip, ModeRoadtrip, OutcomeApplied
	res.Steps = describe(steps)
	res.Warnings = append(res.Warnings, "switched to road trip mode because the saved Wi-Fi was not available")
	log.Warn("auto road trip: now in ROADTRIP")
	return res, true
}

// Watch runs until ctx ends. While the committed mode joins a Wi-Fi network
// (CLIENT/SHARE) and no change is pending, it switches to ROADTRIP once the
// network has been unreachable for AutoRoadtrip. It never switches back by
// itself: rejoining a network is always the owner's choice.
func (c *Controller) Watch(ctx context.Context, every time.Duration) {
	if c.o.AutoRoadtrip <= 0 || c.o.DryRun {
		return
	}
	var lostSince time.Time
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !c.Mode().NeedsUpstream() || c.PendingTx() != nil {
			lostSince = time.Time{}
			continue
		}
		st, err := c.statusCtx(ctx)
		if err == nil && st.Wifi.State == WifiClient && st.Wifi.Addr != "" {
			lostSince = time.Time{}
			continue
		}
		now := c.o.Now()
		if lostSince.IsZero() {
			lostSince = now
			c.o.Log.Warn("joined Wi-Fi lost; will switch to road trip if it doesn't come back", "after", c.o.AutoRoadtrip)
			continue
		}
		if now.Sub(lostSince) < c.o.AutoRoadtrip {
			continue
		}
		if !c.tx.TryLock() {
			continue // a change is running; look again next tick
		}
		res := Result{TxID: newTxID(), From: c.Mode()}
		log := c.o.Log.With("tx", res.TxID, "phase", "watch")
		if _, ok := c.autoRoadtripLocked(context.WithoutCancel(ctx), log, res); !ok {
			// Couldn't start the AP either: the recovery AP is the last resort.
			c.recoverFallback(context.WithoutCancel(ctx), log, res)
		}
		c.tx.Unlock()
		lostSince = time.Time{}
	}
}

func (c *Controller) recoverFallback(ctx context.Context, log *slog.Logger, res Result) Result {
	res.To = ModeFallback
	if err := c.fallback(ctx, log); err != nil {
		res.Outcome, res.Error = OutcomeFallbackFailed, err.Error()
	} else {
		res.Outcome = OutcomeFallback
	}
	res.Mode = ModeFallback
	return res
}

func (c *Controller) requestFor(m Mode) Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastGood != nil && c.lastGood.Mode == m {
		return *c.lastGood
	}
	return Request{Mode: m}
}
