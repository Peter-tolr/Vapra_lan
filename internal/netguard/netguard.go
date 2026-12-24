// Package netguard classifies IPv4 addresses and discovers LAN advertisement candidates.
package netguard

import (
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
)

// Candidate is a configured RFC1918 IPv4 address that may be advertised.
type Candidate struct {
	Interface string
	IP        string
	Virtual   bool
}

// Unsupported is a local non-loopback IPv4 address that Vapra LAN will not advertise or accept.
type Unsupported struct {
	Interface string
	IP        string
	Reason    string
}

// Snapshot is the startup network classification. Primary is meaningful only when HasPrimary is true.
type Snapshot struct {
	Candidates     []Candidate
	Unsupported    []Unsupported
	Primary        Candidate
	HasPrimary     bool
	DefaultRouteIP string
}

// DiscoverOptions lets Windows adapter metadata mark VPN/virtual interfaces.
type DiscoverOptions struct {
	VirtualAdapters map[string]bool
}

// Classify returns a stable class name for an IPv4 address.
func Classify(addr netip.Addr) string {
	if !addr.IsValid() {
		return "invalid"
	}
	addr = addr.Unmap()
	if !addr.Is4() {
		return "ipv6"
	}
	if addr.IsLoopback() {
		return "loopback"
	}
	if addr.IsLinkLocalUnicast() {
		return "linklocal"
	}
	if addr.IsPrivate() {
		return "rfc1918"
	}
	if isCGNAT(addr) {
		return "cgnat"
	}
	return "public"
}

func isCGNAT(addr netip.Addr) bool {
	// 100.64.0.0/10, explicitly unsupported.
	a := addr.As4()
	return addr.Is4() && a[0] == 100 && a[1] >= 64 && a[1] <= 127
}

// AllowedSource permits directly connected RFC1918 and loopback IPv4 sources only.
func AllowedSource(addr netip.Addr) bool {
	if !addr.IsValid() || !addr.Unmap().Is4() {
		return false
	}
	c := Classify(addr.Unmap())
	return c == "rfc1918" || c == "loopback"
}

// SourceIPv4 parses a net/http RemoteAddr (or a raw IP) and requires real IPv4.
func SourceIPv4(remote string) (netip.Addr, bool) {
	host := remote
	if h, _, err := net.SplitHostPort(remote); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Unmap().Is4() {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func unsupportedReason(addr netip.Addr) string {
	switch Classify(addr) {
	case "cgnat":
		return "100.64.0.0/10 不在支持范围"
	case "linklocal":
		return "链路本地地址不在支持范围"
	case "public":
		return "非私有公网地址不在支持范围"
	default:
		return "不在支持的 RFC1918 私有网段"
	}
}

func sortCandidates(c []Candidate) {
	sort.Slice(c, func(i, j int) bool {
		if c[i].Virtual != c[j].Virtual {
			return !c[i].Virtual
		}
		if c[i].Interface != c[j].Interface {
			return c[i].Interface < c[j].Interface
		}
		return c[i].IP < c[j].IP
	})
}

func choosePrimary(candidates []Candidate, preferred string) (Candidate, bool) {
	for _, c := range candidates {
		if c.Virtual {
			continue
		}
		if c.IP == preferred {
			return c, true
		}
	}
	for _, c := range candidates {
		if !c.Virtual {
			return c, true
		}
	}
	return Candidate{}, false
}

func nameLooksVirtual(name string) bool {
	l := strings.ToLower(name)
	for _, needle := range []string{
		"vethernet", "virtual", "vmware", "virtualbox", "vbox", "hyper-v", "hyperv",
		"docker", "wsl", "tailscale", "zerotier", "wireguard", "wintun", "openvpn",
		"tap-", "tun", "vpn", "npcap", "hamachi", "radmin", "easyconnect", "anyconnect",
		"clash", "mihomo", "sangfor", "bluetooth",
	} {
		if strings.Contains(l, needle) {
			return true
		}
	}
	return false
}

func routePreferred() string {
	// Connecting a UDP socket performs a route lookup only; no packet is sent.
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1).To4(), Port: 9})
	if err != nil {
		return ""
	}
	defer conn.Close()
	if a, ok := conn.LocalAddr().(*net.UDPAddr); ok && a.IP != nil {
		return a.IP.String()
	}
	return ""
}

// Discover enumerates configured interfaces using name-based virtual-adapter hints.
func Discover(override string) (Snapshot, error) {
	return DiscoverWithOptions(override, DiscoverOptions{})
}

// DiscoverWithOptions enumerates configured interfaces. If override is set it must match an RFC1918 candidate.
func DiscoverWithOptions(override string, opts DiscoverOptions) (Snapshot, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return Snapshot{}, err
	}
	var snap Snapshot
	preferredRoute := routePreferred()
	snap.DefaultRouteIP = preferredRoute
	for _, iface := range ifaces {
		isUp := iface.Flags&net.FlagUp != 0
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			default:
				continue
			}
			addr, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if !addr.Is4() || addr.IsLoopback() {
				continue
			}
			if !isUp {
				reason := "接口未启用"
				if Classify(addr) != "rfc1918" {
					reason += "；" + unsupportedReason(addr)
				}
				snap.Unsupported = append(snap.Unsupported, Unsupported{Interface: iface.Name, IP: addr.String(), Reason: reason})
				continue
			}
			if Classify(addr) == "rfc1918" {
				virtual, known := opts.VirtualAdapters[iface.Name]
				if !known {
					virtual = nameLooksVirtual(iface.Name)
				}
				snap.Candidates = append(snap.Candidates, Candidate{Interface: iface.Name, IP: addr.String(), Virtual: virtual})
			} else {
				snap.Unsupported = append(snap.Unsupported, Unsupported{Interface: iface.Name, IP: addr.String(), Reason: unsupportedReason(addr)})
			}
		}
	}
	sortCandidates(snap.Candidates)
	sort.Slice(snap.Unsupported, func(i, j int) bool {
		if snap.Unsupported[i].Interface != snap.Unsupported[j].Interface {
			return snap.Unsupported[i].Interface < snap.Unsupported[j].Interface
		}
		return snap.Unsupported[i].IP < snap.Unsupported[j].IP
	})
	if override != "" {
		addr, err := netip.ParseAddr(override)
		if err != nil || !addr.Unmap().Is4() || Classify(addr.Unmap()) != "rfc1918" {
			return Snapshot{}, fmt.Errorf("-lan-ip %q 不是已配置的 RFC1918 IPv4 地址", override)
		}
		target := addr.Unmap().String()
		found := false
		virtualTarget := false
		for _, c := range snap.Candidates {
			if c.IP == target {
				if c.Virtual {
					virtualTarget = true
					continue
				}
				snap.Primary, found = c, true
				break
			}
		}
		if !found {
			if virtualTarget {
				return Snapshot{}, fmt.Errorf("-lan-ip %q 是 VPN/虚拟网卡地址，不用于上传", override)
			}
			return Snapshot{}, fmt.Errorf("-lan-ip %q 不是本机已配置的 RFC1918 地址", override)
		}
		snap.HasPrimary = true
		return snap, nil
	}
	if primary, ok := choosePrimary(snap.Candidates, preferredRoute); ok {
		snap.Primary, snap.HasPrimary = primary, true
	}
	return snap, nil
}
