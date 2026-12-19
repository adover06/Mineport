// Package sysinfo provides read-only host and interface discovery.
package sysinfo

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type Kind string

const (
	KindWifi     Kind = "wifi"
	KindEthernet Kind = "ethernet"
	KindVirtual  Kind = "virtual"
	KindLoopback Kind = "loopback"
)

// Interface describes one network interface as seen in sysfs.
type Interface struct {
	Name      string   `json:"name"`
	Kind      Kind     `json:"kind"`
	MAC       string   `json:"mac"`
	Driver    string   `json:"driver,omitempty"`
	OperState string   `json:"operstate"`
	Carrier   bool     `json:"carrier"`
	Addrs     []string `json:"addrs,omitempty"`
}

// Discoverer reads interface information. SysfsRoot defaults to
// /sys/class/net; tests point it at a fixture tree.
type Discoverer struct {
	SysfsRoot string
	// Addrs returns CIDR addresses for an interface; defaults to net package.
	Addrs func(name string) []string
}

func (d Discoverer) root() string {
	if d.SysfsRoot == "" {
		return "/sys/class/net"
	}
	return d.SysfsRoot
}

func readTrim(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Interfaces lists all interfaces, sorted by name.
func (d Discoverer) Interfaces() ([]Interface, error) {
	ents, err := os.ReadDir(d.root())
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", d.root(), err)
	}
	addrs := d.Addrs
	if addrs == nil {
		addrs = netAddrs
	}
	var out []Interface
	for _, e := range ents {
		name := e.Name()
		dir := filepath.Join(d.root(), name)
		it := Interface{
			Name:      name,
			MAC:       readTrim(filepath.Join(dir, "address")),
			OperState: readTrim(filepath.Join(dir, "operstate")),
			Carrier:   readTrim(filepath.Join(dir, "carrier")) == "1",
		}
		if drv, err := os.Readlink(filepath.Join(dir, "device", "driver")); err == nil {
			it.Driver = filepath.Base(drv)
		}
		_, devErr := os.Stat(filepath.Join(dir, "device"))
		hasDevice := devErr == nil
		_, wErr := os.Stat(filepath.Join(dir, "wireless"))
		_, pErr := os.Stat(filepath.Join(dir, "phy80211"))
		switch {
		case readTrim(filepath.Join(dir, "type")) == "772":
			it.Kind = KindLoopback
		case wErr == nil || pErr == nil:
			it.Kind = KindWifi
		case hasDevice && readTrim(filepath.Join(dir, "type")) == "1":
			it.Kind = KindEthernet
		default:
			it.Kind = KindVirtual
		}
		it.Addrs = addrs(name)
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func netAddrs(name string) []string {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return nil
	}
	as, err := ifc.Addrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range as {
		out = append(out, a.String())
	}
	return out
}

// Select picks the interface of the given kind, preferring a pinned MAC.
// It returns an error if a pinned MAC is configured but absent: silently
// using another NIC would be surprising.
func Select(ifs []Interface, kind Kind, pinnedMAC string) (Interface, error) {
	if pinnedMAC != "" {
		for _, it := range ifs {
			if strings.EqualFold(it.MAC, pinnedMAC) {
				if it.Kind != kind {
					return Interface{}, fmt.Errorf("interface %s (%s) is %s, not %s", it.Name, pinnedMAC, it.Kind, kind)
				}
				return it, nil
			}
		}
		return Interface{}, fmt.Errorf("no %s interface with MAC %s", kind, pinnedMAC)
	}
	for _, it := range ifs {
		if it.Kind == kind {
			return it, nil
		}
	}
	return Interface{}, fmt.Errorf("no %s interface found", kind)
}
