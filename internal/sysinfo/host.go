package sysinfo

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Host holds a point-in-time snapshot of host resources.
type Host struct {
	Hostname   string        `json:"hostname"`
	Uptime     time.Duration `json:"uptime_ns"`
	CPUs       int           `json:"cpus"`
	CPUPercent float64       `json:"cpu_percent"`
	Load1      float64       `json:"load1"`
	MemTotal   uint64        `json:"mem_total"`
	MemAvail   uint64        `json:"mem_available"`
	Disk       []Disk        `json:"disk"`
}

type Disk struct {
	Path  string `json:"path"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
}

// Prober reads host stats from procfs. ProcRoot defaults to /proc.
type Prober struct {
	ProcRoot  string
	DiskPaths []string

	mu       sync.Mutex
	lastIdle uint64
	lastAll  uint64
	lastAt   time.Time
	lastPct  float64
}

// minCPUWindow: CPU % is the busy share since the previous sample. Several
// callers probing within a few ms would see ~0 elapsed jiffies and report
// 0%, so samples closer together than this reuse the last result.
const minCPUWindow = 500 * time.Millisecond

func (p *Prober) proc(name string) string {
	r := p.ProcRoot
	if r == "" {
		r = "/proc"
	}
	return filepath.Join(r, name)
}

// Probe gathers what it can; missing sources (e.g. on macOS) leave zeros.
func (p *Prober) Probe() Host {
	h := Host{CPUs: runtime.NumCPU()}
	h.Hostname, _ = os.Hostname()
	if b, err := os.ReadFile(p.proc("uptime")); err == nil {
		h.Uptime = parseUptime(string(b))
	}
	if b, err := os.ReadFile(p.proc("loadavg")); err == nil {
		if f := strings.Fields(string(b)); len(f) > 0 {
			h.Load1, _ = strconv.ParseFloat(f[0], 64)
		}
	}
	if f, err := os.Open(p.proc("meminfo")); err == nil {
		h.MemTotal, h.MemAvail = parseMeminfo(f)
		f.Close()
	}
	if b, err := os.ReadFile(p.proc("stat")); err == nil {
		if idle, all, ok := parseCPU(string(b)); ok {
			p.mu.Lock()
			if !p.lastAt.IsZero() && time.Since(p.lastAt) < minCPUWindow {
				h.CPUPercent = p.lastPct
			} else {
				if p.lastAll != 0 && all > p.lastAll {
					busy := float64((all-p.lastAll)-(idle-p.lastIdle)) / float64(all-p.lastAll)
					p.lastPct = 100 * busy
				}
				h.CPUPercent = p.lastPct
				p.lastIdle, p.lastAll, p.lastAt = idle, all, time.Now()
			}
			p.mu.Unlock()
		}
	}
	for _, path := range p.DiskPaths {
		var st syscall.Statfs_t
		if err := syscall.Statfs(path, &st); err == nil {
			bs := uint64(st.Bsize)
			h.Disk = append(h.Disk, Disk{Path: path, Total: uint64(st.Blocks) * bs, Free: uint64(st.Bavail) * bs})
		}
	}
	return h
}

func parseUptime(s string) time.Duration {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0
	}
	sec, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0
	}
	return time.Duration(sec * float64(time.Second))
}

func parseMeminfo(f *os.File) (total, avail uint64) {
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = v * 1024
		case "MemAvailable:":
			avail = v * 1024
		}
	}
	return
}

// parseCPU returns idle (idle+iowait) and total jiffies from /proc/stat.
func parseCPU(s string) (idle, all uint64, ok bool) {
	line, _, _ := strings.Cut(s, "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return 0, 0, false
	}
	for i, v := range f[1:] {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		all += n
		if i == 3 || i == 4 {
			idle += n
		}
	}
	return idle, all, true
}

// HumanBytes formats a byte count, e.g. 15.2 GiB.
func HumanBytes(b uint64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := uint64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(b)/float64(div), "KMGTPE"[exp])
}
