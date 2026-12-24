package config

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestParseDefaultsAndOverrides(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	var out bytes.Buffer
	cfg, err := Parse(nil, home, &out)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Dir != filepath.Join(home, "VapraLan") || cfg.Port != DefaultPort || cfg.MaxFileBytes != DefaultMaxFileBytes || cfg.NoOpen || cfg.AllowFirewall {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	dir := filepath.Join(t.TempDir(), "incoming")
	cfg, err = Parse([]string{"-dir", dir, "-port", "4567", "-lan-ip", "192.168.1.9", "-max-file-bytes", "1234", "-no-open", "-allow-firewall"}, home, &out)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Dir != dir || cfg.Port != 4567 || cfg.LANIP != "192.168.1.9" || cfg.MaxFileBytes != 1234 || !cfg.NoOpen || !cfg.AllowFirewall {
		t.Fatalf("unexpected flags: %+v", cfg)
	}
}

func TestParseTransportModeFlags(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	var out bytes.Buffer
	cfg, err := Parse(nil, home, &out)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != "lan" || cfg.RemoteRelay != "" || cfg.RemoteCAFile != "" {
		t.Fatalf("transport defaults=%+v", cfg)
	}
	cfg, err = Parse([]string{"-mode", "REMOTE", "-remote-relay", "https://relay.example.com/"}, home, &out)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != "remote" || cfg.RemoteRelay != "https://relay.example.com" {
		t.Fatalf("remote flags=%+v", cfg)
	}
	ca := filepath.Join(t.TempDir(), "ca.pem")
	cfg, err = Parse([]string{"-mode", "lan", "-remote-relay", "https://relay.example.com:8443", "-remote-ca", ca}, home, &out)
	if err != nil || cfg.Mode != "lan" || cfg.RemoteCAFile != ca {
		t.Fatalf("preconfigured relay=%+v err=%v", cfg, err)
	}
	for _, args := range [][]string{
		{"-mode", "p2p"},
		{"-mode", "remote"},
		{"-mode", "remote", "-remote-relay", "http://relay.example.com"},
		{"-remote-relay", "https://relay.example.com/some/path"},
	} {
		if _, err := Parse(args, home, &out); err == nil {
			t.Errorf("Parse(%v) unexpectedly succeeded", args)
		}
	}
}

func TestParseRejectsInvalidValues(t *testing.T) {
	for _, args := range [][]string{
		{"-port", "-1"}, {"-port", "65536"}, {"-max-file-bytes", "0"}, {"unexpected"},
		{"-dir", ""},
	} {
		var out bytes.Buffer
		if _, err := Parse(args, t.TempDir(), &out); err == nil {
			t.Errorf("Parse(%v) unexpectedly succeeded", args)
		}
	}
}
