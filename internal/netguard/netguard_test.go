package netguard

import (
	"net/netip"
	"testing"
)

func TestClassifyAndAllowedSource(t *testing.T) {
	cases := []struct {
		ip      string
		class   string
		allowed bool
	}{
		{"10.0.0.1", "rfc1918", true},
		{"172.16.0.1", "rfc1918", true},
		{"172.31.255.255", "rfc1918", true},
		{"172.32.0.1", "public", false},
		{"192.168.0.1", "rfc1918", true},
		{"192.169.0.1", "public", false},
		{"127.0.0.1", "loopback", true},
		{"100.64.0.0", "cgnat", false},
		{"100.64.0.1", "cgnat", false},
		{"100.127.255.255", "cgnat", false},
		{"100.128.0.0", "public", false},
		{"169.254.1.1", "linklocal", false},
		{"8.8.8.8", "public", false},
		{"0.0.0.0", "public", false},
		{"224.0.0.1", "public", false},
	}
	for _, tc := range cases {
		ip := netip.MustParseAddr(tc.ip)
		if got := Classify(ip); got != tc.class {
			t.Errorf("Classify(%s)=%s want %s", tc.ip, got, tc.class)
		}
		if got := AllowedSource(ip); got != tc.allowed {
			t.Errorf("AllowedSource(%s)=%v want %v", tc.ip, got, tc.allowed)
		}
	}
	if AllowedSource(netip.MustParseAddr("::1")) {
		t.Error("IPv6 loopback must not be allowed by the IPv4-only boundary")
	}
}

func TestSourceIPv4(t *testing.T) {
	for remote, want := range map[string]string{
		"192.168.1.2:45811":    "192.168.1.2",
		"10.1.2.3:1":           "10.1.2.3",
		"[::ffff:127.0.0.1]:2": "127.0.0.1",
	} {
		got, ok := SourceIPv4(remote)
		if !ok || got.String() != want {
			t.Errorf("SourceIPv4(%q)=%v,%v want %s", remote, got, ok, want)
		}
	}
	for _, remote := range []string{"[::1]:2", "garbage", "", "8.8.8.8"} {
		if got, ok := SourceIPv4(remote); ok {
			if AllowedSource(got) {
				t.Errorf("SourceIPv4(%q) allowed public source", remote)
			}
		}
	}
}

func TestChoosePrimary(t *testing.T) {
	c := []Candidate{{Interface: "b", IP: "10.0.0.2"}, {Interface: "a", IP: "192.168.1.2"}}
	sortCandidates(c)
	if c[0].IP != "192.168.1.2" {
		t.Fatalf("sort order: %+v", c)
	}
	if got, ok := choosePrimary(c, "192.168.1.2"); !ok || got.IP != "192.168.1.2" {
		t.Fatalf("preferred=%+v,%v", got, ok)
	}
	if got, ok := choosePrimary(c, ""); !ok || got.IP != "192.168.1.2" {
		t.Fatalf("fallback=%+v,%v", got, ok)
	}
	if _, ok := choosePrimary(nil, ""); ok {
		t.Fatal("empty candidates must not have primary")
	}
}

func TestChoosePrimarySkipsVirtualAdapters(t *testing.T) {
	c := []Candidate{
		{Interface: "corp-vpn", IP: "10.8.0.2", Virtual: true},
		{Interface: "WLAN", IP: "192.168.1.30"},
	}
	got, ok := choosePrimary(c, "10.8.0.2")
	if !ok || got.IP != "192.168.1.30" || got.Virtual {
		t.Fatalf("virtual default route was selected: %+v ok=%v", got, ok)
	}
	if _, ok := choosePrimary([]Candidate{{Interface: "corp-vpn", IP: "10.8.0.2", Virtual: true}}, "10.8.0.2"); ok {
		t.Fatal("a virtual adapter must not be eligible without a physical candidate")
	}
}
