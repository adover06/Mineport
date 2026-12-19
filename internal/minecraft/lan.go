package minecraft

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"syscall"
	"time"
)

// LAN discovery: Minecraft clients listen on 224.0.2.60:4445 for
// "[MOTD]…[/MOTD][AD]port[/AD]" packets and list the sender under
// "Scanning for games on your local network". A dedicated server doesn't
// send these itself, so craftboxd does, on every LAN-facing interface.
const (
	lanGroup    = "224.0.2.60:4445"
	lanInterval = 1500 * time.Millisecond
)

// LANMessage builds the announcement payload. Brackets would confuse the
// client's parser, so they are stripped from the MOTD.
func LANMessage(motd string, port int) []byte {
	motd = strings.NewReplacer("[", "(", "]", ")", "\n", " ").Replace(motd)
	if motd == "" {
		motd = "CraftBox"
	}
	return []byte(fmt.Sprintf("[MOTD]%s[/MOTD][AD]%d[/AD]", motd, port))
}

// announceIface reports whether an interface should carry announcements:
// up, multicast-capable, not loopback, not a container bridge.
func announceIface(it net.Interface) bool {
	if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagMulticast == 0 || it.Flags&net.FlagLoopback != 0 {
		return false
	}
	for _, p := range []string{"docker", "br-", "veth", "wg"} {
		if strings.HasPrefix(it.Name, p) {
			return false
		}
	}
	return true
}

// AnnounceLAN sends LAN discovery packets while ready() is true, until ctx
// ends. motd() is read on each round so setting changes show up.
func AnnounceLAN(ctx context.Context, port int, ready func() bool, motd func() string, log *slog.Logger) {
	t := time.NewTicker(lanInterval)
	defer t.Stop()
	group, _ := net.ResolveUDPAddr("udp4", lanGroup)
	warned := map[string]bool{} // log each interface's first failure only
	announcing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if !ready() {
			announcing = false
			continue
		}
		if !announcing {
			log.Info("announcing server on the LAN", "port", port)
			announcing = true
		}
		msg := LANMessage(motd(), port)
		ifs, err := net.Interfaces()
		if err != nil {
			if !warned[""] {
				warned[""] = true
				log.Warn("LAN announce: cannot list interfaces", "err", err)
			}
			continue
		}
		for _, it := range ifs {
			if !announceIface(it) {
				continue
			}
			addrs, _ := it.Addrs()
			for _, a := range addrs {
				ipn, ok := a.(*net.IPNet)
				if !ok || ipn.IP.To4() == nil {
					continue
				}
				if err := sendFrom(ctx, ipn.IP.To4(), group, msg); err != nil && !warned[it.Name] {
					warned[it.Name] = true
					log.Warn("LAN announce failed", "iface", it.Name, "err", err)
				}
			}
		}
	}
}

// sendFrom sends one multicast datagram out of the interface owning src.
func sendFrom(ctx context.Context, src net.IP, group *net.UDPAddr, msg []byte) error {
	var src4 [4]byte
	copy(src4[:], src)
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		err := c.Control(func(fd uintptr) {
			serr = syscall.SetsockoptInet4Addr(int(fd), syscall.IPPROTO_IP, syscall.IP_MULTICAST_IF, src4)
		})
		if err != nil {
			return err
		}
		return serr
	}}
	pc, err := lc.ListenPacket(ctx, "udp4", net.JoinHostPort(src.String(), "0"))
	if err != nil {
		return err
	}
	defer pc.Close()
	_, err = pc.WriteTo(msg, group)
	return err
}
