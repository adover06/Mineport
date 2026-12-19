package sysinfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeSysfs builds a /sys/class/net tree mirroring the real NUC.
func fakeSysfs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	devs := t.TempDir()
	mk := func(name, mac, typ, oper, carrier, driver string, wireless bool) {
		d := filepath.Join(root, name)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "address"), []byte(mac+"\n"), 0o644)
		os.WriteFile(filepath.Join(d, "type"), []byte(typ+"\n"), 0o644)
		os.WriteFile(filepath.Join(d, "operstate"), []byte(oper+"\n"), 0o644)
		os.WriteFile(filepath.Join(d, "carrier"), []byte(carrier+"\n"), 0o644)
		if driver != "" {
			dev := filepath.Join(devs, name)
			drv := filepath.Join(devs, "drivers", driver)
			os.MkdirAll(dev, 0o755)
			os.MkdirAll(drv, 0o755)
			os.Symlink(drv, filepath.Join(dev, "driver"))
			os.Symlink(dev, filepath.Join(d, "device"))
		}
		if wireless {
			os.MkdirAll(filepath.Join(d, "wireless"), 0o755)
		}
	}
	mk("lo", "00:00:00:00:00:00", "772", "unknown", "1", "", false)
	mk("eno1", "f4:4d:30:65:25:b4", "1", "down", "0", "e1000e", false)
	mk("wlp1s0", "00:c2:c6:f2:2b:dc", "1", "up", "1", "iwlwifi", true)
	mk("wg0", "", "65534", "unknown", "1", "", false)
	mk("docker0", "26:77:a3:e3:c7:74", "1", "down", "0", "", false)
	return root
}

func TestDiscoverClassifiesNUCInterfaces(t *testing.T) {
	d := Discoverer{SysfsRoot: fakeSysfs(t), Addrs: func(n string) []string {
		if n == "wlp1s0" {
			return []string{"192.168.2.20/24"}
		}
		return nil
	}}
	ifs, err := d.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Kind{"lo": KindLoopback, "eno1": KindEthernet, "wlp1s0": KindWifi, "wg0": KindVirtual, "docker0": KindVirtual}
	for _, it := range ifs {
		if want[it.Name] != it.Kind {
			t.Errorf("%s: kind %s, want %s", it.Name, it.Kind, want[it.Name])
		}
	}
	w, err := Select(ifs, KindWifi, "")
	if err != nil || w.Name != "wlp1s0" || w.Driver != "iwlwifi" || !w.Carrier || len(w.Addrs) != 1 {
		t.Fatalf("wifi = %+v, %v", w, err)
	}
	e, err := Select(ifs, KindEthernet, "")
	if err != nil || e.Name != "eno1" || e.Carrier {
		t.Fatalf("eth = %+v, %v", e, err)
	}
}

func TestSelectPinnedMAC(t *testing.T) {
	ifs := []Interface{
		{Name: "enp2s0", Kind: KindEthernet, MAC: "aa:aa:aa:aa:aa:aa"},
		{Name: "eno1", Kind: KindEthernet, MAC: "f4:4d:30:65:25:b4"},
	}
	e, err := Select(ifs, KindEthernet, "F4:4D:30:65:25:B4")
	if err != nil || e.Name != "eno1" {
		t.Fatalf("%+v %v", e, err)
	}
	if _, err := Select(ifs, KindEthernet, "bb:bb:bb:bb:bb:bb"); err == nil {
		t.Fatal("missing pinned MAC must error, not fall back silently")
	}
	if _, err := Select(ifs, KindWifi, "aa:aa:aa:aa:aa:aa"); err == nil || !strings.Contains(err.Error(), "not wifi") {
		t.Fatalf("kind mismatch: %v", err)
	}
	if _, err := Select(nil, KindWifi, ""); err == nil {
		t.Fatal("want error when no wifi")
	}
}

func TestProbeFromFakeProc(t *testing.T) {
	proc := t.TempDir()
	os.WriteFile(filepath.Join(proc, "uptime"), []byte("3600.50 100.00\n"), 0o644)
	os.WriteFile(filepath.Join(proc, "loadavg"), []byte("0.42 0.30 0.20 1/200 1234\n"), 0o644)
	os.WriteFile(filepath.Join(proc, "meminfo"), []byte("MemTotal:       16000000 kB\nMemFree: 1 kB\nMemAvailable:   14000000 kB\n"), 0o644)
	os.WriteFile(filepath.Join(proc, "stat"), []byte("cpu  100 0 100 800 0 0 0 0 0 0\ncpu0 1 1 1 1\n"), 0o644)
	p := &Prober{ProcRoot: proc, DiskPaths: []string{"/"}}
	h := p.Probe()
	if h.Uptime != 3600*time.Second+500*time.Millisecond || h.Load1 != 0.42 {
		t.Fatalf("%+v", h)
	}
	if h.MemTotal != 16000000*1024 || h.MemAvail != 14000000*1024 {
		t.Fatalf("mem %+v", h)
	}
	if len(h.Disk) != 1 || h.Disk[0].Total == 0 {
		t.Fatalf("disk %+v", h.Disk)
	}
	// second sample: 100 more busy jiffies, 100 more idle -> 50%
	os.WriteFile(filepath.Join(proc, "stat"), []byte("cpu  200 0 100 900 0 0 0 0 0 0\n"), 0o644)
	p.lastAt = time.Now().Add(-time.Second) // samples are normally ≥ 0.5 s apart
	h2 := p.Probe()
	if h2.CPUPercent < 49.9 || h2.CPUPercent > 50.1 {
		t.Fatalf("cpu %% = %v", h2.CPUPercent)
	}
	// An immediate re-probe (another browser tab) reuses it instead of 0%.
	if h3 := p.Probe(); h3.CPUPercent != h2.CPUPercent {
		t.Fatalf("back-to-back probe = %v, want %v", h3.CPUPercent, h2.CPUPercent)
	}
}

func TestHumanBytes(t *testing.T) {
	if HumanBytes(512) != "512 B" || HumanBytes(16*1<<30) != "16.0 GiB" {
		t.Fatal(HumanBytes(16 * 1 << 30))
	}
}
