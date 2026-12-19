package netctl_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adover06/mineport/internal/netctl"
	"github.com/adover06/mineport/internal/netctl/netctltest"
)

const secretPSK = "guestpass1"

type harness struct {
	t     *testing.T
	fake  *netctltest.Fake
	store *netctl.MemStore
	ctl   *netctl.Controller
	logs  *syncBuf
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func opts() netctl.Options {
	return netctl.Options{
		AP:             netctl.APSpec{SSID: "CraftBox", PSK: "craftboxpw", Address: "10.42.1.1/24"},
		Fallback:       netctl.APSpec{SSID: "CraftBox-Recovery", PSK: "recoverypw", Address: "10.42.1.1/24"},
		Ethernet:       netctl.EthSpec{Address: "10.42.0.1/24"},
		ShareNAT:       true,
		StepTimeout:    200 * time.Millisecond,
		VerifyTimeout:  150 * time.Millisecond,
		ConfirmTimeout: 100 * time.Millisecond,
		PollInterval:   5 * time.Millisecond,
	}
}

// newHarness builds a controller whose committed mode is `mode` and whose
// fake backend is in the matching state.
func newHarness(t *testing.T, mode netctl.Mode, tweak ...func(*netctl.Options)) *harness {
	t.Helper()
	h := &harness{t: t, fake: netctltest.NUC(), store: &netctl.MemStore{}, logs: &syncBuf{}}
	o := opts()
	for _, f := range tweak {
		f(&o)
	}
	switch mode {
	case netctl.ModeRoadtrip:
		h.fake.St.Wifi = netctl.WifiStatus{Present: true, Device: "wlp1s0", State: netctl.WifiAP, SSID: "CraftBox", Addr: "10.42.1.1/24"}
	case netctl.ModeClient:
		// matches netctltest.NUC() default
	}
	h.store.Save(netctl.Journal{Mode: mode})
	o.Store = h.store
	o.Log = slog.New(slog.NewJSONHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctl, err := netctl.New(h.fake, o)
	if err != nil {
		t.Fatal(err)
	}
	h.ctl = ctl
	t.Cleanup(func() {
		if strings.Contains(h.logs.String(), secretPSK) {
			t.Errorf("password leaked into logs")
		}
	})
	return h
}

func (h *harness) apply(r netctl.Request) (netctl.Result, error) {
	h.t.Helper()
	return h.ctl.Apply(context.Background(), r)
}

func (h *harness) wantWifi(state netctl.WifiState, ssid string) {
	h.t.Helper()
	st := h.fake.Get()
	if st.Wifi.State != state || st.Wifi.SSID != ssid {
		h.t.Fatalf("wifi = %s %q, want %s %q", st.Wifi.State, st.Wifi.SSID, state, ssid)
	}
}

func (h *harness) journal() netctl.Journal {
	j, _ := h.store.Load()
	return j
}

func TestAPToClientSuccess(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	res, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK})
	if err != nil {
		t.Fatalf("%v (%+v)", err, res)
	}
	if res.Outcome != netctl.OutcomeApplied || h.ctl.Mode() != netctl.ModeClient {
		t.Fatalf("result %+v", res)
	}
	h.wantWifi(netctl.WifiClient, "Airbnb")
	j := h.journal()
	if j.Pending != nil || j.LastGood == nil || j.LastGood.SSID != "Airbnb" || j.LastGood.PSK != "" {
		t.Fatalf("journal %+v", j)
	}
	if !slices.Contains(h.fake.Mutations(), "EnsureEthernet") {
		t.Fatal("ethernet must be kept up in client mode")
	}
}

func TestAPToClientWrongPasswordRollsBackToAP(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	res, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: "wrongpassword"})
	if err == nil {
		t.Fatal("want error")
	}
	if res.Outcome != netctl.OutcomeRolledBack || res.Mode != netctl.ModeRoadtrip || h.ctl.Mode() != netctl.ModeRoadtrip {
		t.Fatalf("result %+v", res)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")
	if h.journal().Pending != nil {
		t.Fatal("pending not cleared")
	}
}

func TestAPToClientNoDHCPRollsBack(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) { f.NoDHCP = true })
	res, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK})
	if !errors.Is(err, netctl.ErrVerifyTimeout) {
		t.Fatalf("err = %v", err)
	}
	if res.Outcome != netctl.OutcomeRolledBack {
		t.Fatalf("%+v", res)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")
}

func TestClientToAP(t *testing.T) {
	h := newHarness(t, netctl.ModeClient)
	res, err := h.apply(netctl.Request{Mode: netctl.ModeRoadtrip})
	if err != nil || res.Outcome != netctl.OutcomeApplied {
		t.Fatalf("%+v %v", res, err)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")
	if h.fake.Get().Sharing {
		t.Fatal("sharing must be off in ROADTRIP")
	}
}

func TestShareModeEnablesNAT(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	res, err := h.apply(netctl.Request{Mode: netctl.ModeShare, SSID: "Cafe"})
	if err != nil || res.Mode != netctl.ModeShare || !h.fake.Get().Sharing {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestWifiUnavailableChangesNothing(t *testing.T) {
	h := newHarness(t, netctl.ModeClient)
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi = netctl.WifiStatus{Present: false, State: netctl.WifiUnavailable} })
	for _, m := range []netctl.Mode{netctl.ModeRoadtrip, netctl.ModeClient} {
		r := netctl.Request{Mode: m}
		if m == netctl.ModeClient {
			r.SSID = "Airbnb"
		}
		if _, err := h.apply(r); !errors.Is(err, netctl.ErrWifiUnavailable) {
			t.Fatalf("%s: err = %v", m, err)
		}
	}
	if m := h.fake.Mutations(); len(m) != 0 {
		t.Fatalf("mutations: %v", m)
	}
}

func TestFallbackWithoutWifiIsEthernetOnly(t *testing.T) {
	h := newHarness(t, netctl.ModeClient)
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi = netctl.WifiStatus{Present: false, State: netctl.WifiUnavailable} })
	res, err := h.apply(netctl.Request{Mode: netctl.ModeFallback})
	if err != nil || res.Mode != netctl.ModeFallback {
		t.Fatalf("%+v %v", res, err)
	}
	if slices.Contains(h.fake.Mutations(), "StartAP") {
		t.Fatal("must not start AP without wifi")
	}
}

func TestEthernetUnavailableStillWorks(t *testing.T) {
	h := newHarness(t, netctl.ModeClient)
	h.fake.Set(func(f *netctltest.Fake) { f.St.Ethernet = netctl.EthStatus{} })
	res, err := h.apply(netctl.Request{Mode: netctl.ModeRoadtrip})
	if err != nil || res.Outcome != netctl.OutcomeApplied {
		t.Fatalf("%+v %v", res, err)
	}
	if len(res.Warnings) == 0 || slices.Contains(h.fake.Mutations(), "EnsureEthernet") {
		t.Fatalf("warnings %v, mutations %v", res.Warnings, h.fake.Mutations())
	}
}

func TestMalformedInputRejectedBeforeAnyCall(t *testing.T) {
	cases := []netctl.Request{
		{Mode: "BOGUS"},
		{Mode: netctl.ModeClient},
		{Mode: netctl.ModeClient, SSID: strings.Repeat("x", 33)},
		{Mode: netctl.ModeClient, SSID: "bad\nssid"},
		{Mode: netctl.ModeClient, SSID: "ok", PSK: "short"},
		{Mode: netctl.ModeClient, SSID: "ok", PSK: "bad\x00password"},
		{Mode: netctl.ModeShare, SSID: "ok", PSK: strings.Repeat("p", 64)},
		{Mode: netctl.ModeRoadtrip, SSID: "unexpected"},
	}
	for _, r := range cases {
		h := newHarness(t, netctl.ModeRoadtrip)
		if _, err := h.apply(r); err == nil {
			t.Errorf("%+v accepted", r)
		}
		if len(h.fake.Calls) != 0 {
			t.Errorf("%+v: backend called %v", r, h.fake.Calls)
		}
	}
}

func TestCommandFailureRollsBack(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) { f.Fail["SetSharing"] = errors.New("nmcli: exit 4: boom") })
	res, err := h.apply(netctl.Request{Mode: netctl.ModeShare, SSID: "Airbnb", PSK: secretPSK})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if res.Outcome != netctl.OutcomeRolledBack {
		t.Fatalf("%+v", res)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")
}

func TestStepTimeoutRollsBack(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) { f.Hang["JoinWifi"] = true })
	start := time.Now()
	res, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
	if res.Outcome != netctl.OutcomeRolledBack {
		t.Fatalf("%+v", res)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("timeout not enforced")
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")
}

func TestRollbackFailureEntersFallback(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) { f.Fail["Restore"] = errors.New("profile vanished") })
	res, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: "wrongpassword"})
	if err == nil || res.Outcome != netctl.OutcomeFallback || h.ctl.Mode() != netctl.ModeFallback {
		t.Fatalf("%+v %v", res, err)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox-Recovery")
	if h.journal().Mode != netctl.ModeFallback {
		t.Fatal("journal not updated")
	}
}

func TestFallbackFailureIsReported(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) {
		f.Fail["Restore"] = errors.New("restore broken")
		f.Fail["StartAP"] = errors.New("radio dead")
	})
	res, _ := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: "wrongpassword"})
	if res.Outcome != netctl.OutcomeFallbackFailed {
		t.Fatalf("%+v", res)
	}
	// Ethernet must still have been attempted as the lifeline.
	muts := h.fake.Mutations()
	if n := strings.Count(strings.Join(muts, ","), "EnsureEthernet"); n < 2 {
		t.Fatalf("fallback skipped ethernet: %v", muts)
	}
}

func TestUnrestorableSnapshotEntersFallback(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi.State = netctl.WifiOff; f.St.Wifi.SSID = "" })
	res, _ := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: "wrongpassword"})
	if res.Outcome != netctl.OutcomeFallback {
		t.Fatalf("%+v", res)
	}
}

func TestSnapshotFailureAbortsBeforeChange(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) { f.Fail["Snapshot"] = errors.New("nm down") })
	if _, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK}); err == nil {
		t.Fatal("want error")
	}
	if m := h.fake.Mutations(); len(m) != 0 {
		t.Fatalf("mutations: %v", m)
	}
}

func TestJournalFailureAbortsBeforeChange(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.store.FailSave = errors.New("disk full")
	if _, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK}); err == nil {
		t.Fatal("want error")
	}
	if m := h.fake.Mutations(); len(m) != 0 {
		t.Fatalf("mutations: %v", m)
	}
}

func TestCallerCancellationDoesNotAbortTransaction(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // browser already gone
	res, err := h.ctl.Apply(ctx, netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK})
	if err != nil || res.Outcome != netctl.OutcomeApplied {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestConcurrentChangeIsBusy(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) { f.Hang["JoinWifi"] = true })
	done := make(chan struct{})
	go func() {
		h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK})
		close(done)
	}()
	time.Sleep(30 * time.Millisecond)
	if _, err := h.apply(netctl.Request{Mode: netctl.ModeRoadtrip}); !errors.Is(err, netctl.ErrBusy) {
		t.Fatalf("err = %v", err)
	}
	<-done
}

func TestProvisionalConfirm(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip, func(o *netctl.Options) { o.ConfirmTimeout = time.Second })
	res, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK, Provisional: true})
	if err != nil || res.Outcome != netctl.OutcomePending || res.ConfirmBy.IsZero() {
		t.Fatalf("%+v %v", res, err)
	}
	if p := h.ctl.PendingTx(); p == nil || p.TxID != res.TxID {
		t.Fatal("pending tx not exposed")
	}
	if _, err := h.apply(netctl.Request{Mode: netctl.ModeRoadtrip}); err == nil {
		t.Fatal("new change must wait for confirmation")
	}
	if _, err := h.ctl.Confirm("wrong-id"); !errors.Is(err, netctl.ErrNoPending) {
		t.Fatalf("err = %v", err)
	}
	c, err := h.ctl.Confirm(res.TxID)
	if err != nil || c.Outcome != netctl.OutcomeConfirmed || h.ctl.Mode() != netctl.ModeClient {
		t.Fatalf("%+v %v", c, err)
	}
	if j := h.journal(); j.Pending != nil || j.LastGood.SSID != "Airbnb" {
		t.Fatalf("journal %+v", j)
	}
	time.Sleep(50 * time.Millisecond)
	h.wantWifi(netctl.WifiClient, "Airbnb")
}

func TestProvisionalExpiresAndReverts(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	res, err := h.apply(netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK, Provisional: true})
	if err != nil || res.Outcome != netctl.OutcomePending {
		t.Fatalf("%+v %v", res, err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for h.ctl.Mode() != netctl.ModeRoadtrip && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.ctl.Mode() != netctl.ModeRoadtrip {
		t.Fatalf("mode = %s; unconfirmed change was not reverted", h.ctl.Mode())
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")
	if _, err := h.ctl.Confirm(res.TxID); !errors.Is(err, netctl.ErrNoPending) {
		t.Fatal("late confirm must fail")
	}
}

func TestDryRunChangesNothingAndHidesPassword(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip, func(o *netctl.Options) { o.DryRun = true })
	res, err := h.apply(netctl.Request{Mode: netctl.ModeShare, SSID: "Airbnb", PSK: secretPSK})
	if err != nil || res.Outcome != netctl.OutcomeDryRun || len(res.Steps) < 3 {
		t.Fatalf("%+v %v", res, err)
	}
	if m := h.fake.Mutations(); len(m) != 0 {
		t.Fatalf("mutations: %v", m)
	}
	joined := strings.Join(res.Steps, "\n")
	if strings.Contains(joined, secretPSK) || !strings.Contains(joined, `"Airbnb"`) {
		t.Fatalf("steps: %s", joined)
	}
}

func TestRecoverRollsBackInterruptedTransaction(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	// Simulate a crash after JoinWifi: the journal has a pending tx and the
	// radio is half-configured.
	h.store.Save(netctl.Journal{Mode: netctl.ModeRoadtrip, Pending: &netctl.Pending{
		TxID: "dead", From: netctl.ModeRoadtrip, To: netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb"},
		Snapshot: netctl.Snapshot{Mode: netctl.ModeRoadtrip, Wifi: netctl.WifiAP, SSID: "CraftBox", Profiles: map[string]string{"addr": "10.42.1.1/24"}},
	}})
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi.State = netctl.WifiConnecting; f.St.Wifi.SSID = "Airbnb" })
	ctl, _ := netctl.New(h.fake, withStore(h.store))
	res := ctl.Recover(context.Background())
	if res.Outcome != netctl.OutcomeRolledBack || ctl.Mode() != netctl.ModeRoadtrip {
		t.Fatalf("%+v", res)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")
}

func TestRecoverFlagForcesFallback(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "craftbox-recover")
	os.WriteFile(flag, nil, 0o644)
	h := newHarness(t, netctl.ModeClient, func(o *netctl.Options) { o.RecoveryFlag = flag })
	res := h.ctl.Recover(context.Background())
	if res.Outcome != netctl.OutcomeFallback {
		t.Fatalf("%+v", res)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox-Recovery")
	if _, err := os.Stat(flag); !os.IsNotExist(err) {
		t.Fatal("flag must be consumed so the next boot is normal")
	}
}

func TestRecoverLeavesUnmanagedNetworkAlone(t *testing.T) {
	h := newHarness(t, netctl.ModeUnknown)
	res := h.ctl.Recover(context.Background())
	if res.Outcome != netctl.OutcomeUnmanaged || len(h.fake.Mutations()) != 0 {
		t.Fatalf("%+v %v", res, h.fake.Mutations())
	}
}

func TestRecoverHealthyModeIsNoop(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	res := h.ctl.Recover(context.Background())
	if res.Outcome != netctl.OutcomeApplied || len(h.fake.Mutations()) != 0 {
		t.Fatalf("%+v %v", res, h.fake.Mutations())
	}
}

func TestRecoverBrokenModeEntersFallback(t *testing.T) {
	h := newHarness(t, netctl.ModeRoadtrip)
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi.State = netctl.WifiOff; f.St.Wifi.SSID = "" })
	res := h.ctl.Recover(context.Background())
	if res.Outcome != netctl.OutcomeFallback {
		t.Fatalf("%+v", res)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox-Recovery")
}

func TestFileStoreNeverContainsPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "net.json")
	f := netctltest.NUC()
	o := opts()
	o.Store = netctl.FileStore{Path: path}
	ctl, err := netctl.New(f, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctl.Apply(context.Background(), netctl.Request{Mode: netctl.ModeClient, SSID: "Airbnb", PSK: secretPSK}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	fi, _ := os.Stat(path)
	if bytes.Contains(b, []byte(secretPSK)) || fi.Mode().Perm() != 0o600 {
		t.Fatalf("journal %o: %s", fi.Mode().Perm(), b)
	}
	// Reload: controller state survives restart.
	ctl2, _ := netctl.New(f, o)
	if ctl2.Mode() != netctl.ModeClient {
		t.Fatalf("mode after reload = %s", ctl2.Mode())
	}
}

func TestNewRejectsBadAPConfig(t *testing.T) {
	o := opts()
	o.AP.PSK = "short"
	if _, err := netctl.New(netctltest.NUC(), o); err == nil {
		t.Fatal("want error")
	}
}

func withStore(s netctl.Store) netctl.Options {
	o := opts()
	o.Store = s
	o.Log = slog.New(slog.NewTextHandler(bytes.NewBuffer(nil), nil))
	return o
}

func TestRecoverMissingWifiGoesRoadtrip(t *testing.T) {
	h := newHarness(t, netctl.ModeClient, func(o *netctl.Options) { o.AutoRoadtrip = time.Minute })
	// Boot in the car: the home network isn't there.
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi.State = netctl.WifiConnecting; f.St.Wifi.Addr = "" })
	res := h.ctl.Recover(context.Background())
	if res.Outcome != netctl.OutcomeApplied || res.Mode != netctl.ModeRoadtrip || h.ctl.Mode() != netctl.ModeRoadtrip {
		t.Fatalf("%+v", res)
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")
}

func TestRecoverRoadtripFailureFallsBack(t *testing.T) {
	h := newHarness(t, netctl.ModeClient, func(o *netctl.Options) { o.AutoRoadtrip = time.Minute })
	h.fake.Set(func(f *netctltest.Fake) {
		f.St.Wifi.State = netctl.WifiConnecting
		f.St.Wifi.Addr = ""
	})
	// The AP can't start: Recover must still end in FALLBACK (whose own AP
	// fails too here, but Ethernet is configured and the outcome is honest).
	h.fake.Set(func(f *netctltest.Fake) { f.Fail["StartAP"] = errors.New("boom") })
	res := h.ctl.Recover(context.Background())
	if res.Mode != netctl.ModeFallback {
		t.Fatalf("%+v", res)
	}
}

func TestRecoverWithoutAutoRoadtripKeepsOldBehaviour(t *testing.T) {
	h := newHarness(t, netctl.ModeClient)
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi.State = netctl.WifiConnecting; f.St.Wifi.Addr = "" })
	if res := h.ctl.Recover(context.Background()); res.Outcome != netctl.OutcomeFallback {
		t.Fatalf("%+v", res)
	}
}

func TestWatchSwitchesToRoadtripAfterLoss(t *testing.T) {
	var mu sync.Mutex
	now := time.Unix(1000, 0)
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	h := newHarness(t, netctl.ModeClient, func(o *netctl.Options) { o.AutoRoadtrip = 3 * time.Minute; o.Now = clock })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.ctl.Watch(ctx, 5*time.Millisecond)

	// A short blip: lost, then back before 3 minutes. No switch.
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi.State = netctl.WifiConnecting; f.St.Wifi.Addr = "" })
	time.Sleep(30 * time.Millisecond)
	advance(2 * time.Minute)
	time.Sleep(30 * time.Millisecond)
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi.State = netctl.WifiClient; f.St.Wifi.Addr = "192.168.2.20/24" })
	time.Sleep(30 * time.Millisecond)
	advance(5 * time.Minute)
	time.Sleep(30 * time.Millisecond)
	if h.ctl.Mode() != netctl.ModeClient {
		t.Fatal("switched on a short blip")
	}

	// Gone for good: switch after 3 minutes.
	h.fake.Set(func(f *netctltest.Fake) { f.St.Wifi.State = netctl.WifiOff; f.St.Wifi.Addr = ""; f.St.Wifi.SSID = "" })
	time.Sleep(30 * time.Millisecond)
	advance(time.Minute)
	time.Sleep(30 * time.Millisecond)
	if h.ctl.Mode() != netctl.ModeClient {
		t.Fatal("switched too early")
	}
	advance(3 * time.Minute)
	deadline := time.Now().Add(2 * time.Second)
	for h.ctl.Mode() != netctl.ModeRoadtrip && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.ctl.Mode() != netctl.ModeRoadtrip {
		t.Fatalf("mode %s, want ROADTRIP", h.ctl.Mode())
	}
	h.wantWifi(netctl.WifiAP, "CraftBox")

	// Never switches back by itself, even if the old network returns.
	advance(time.Hour)
	time.Sleep(30 * time.Millisecond)
	if h.ctl.Mode() != netctl.ModeRoadtrip {
		t.Fatal("switched back automatically")
	}
}
