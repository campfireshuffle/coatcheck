package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestListenValidation(t *testing.T) {
	for _, tt := range []struct {
		listen string
		ok     bool
	}{
		{"", true}, {"127.0.0.1:7777", true}, {"127.2.3.4:1", true}, {"127.255.255.255:65535", true}, {"[::1]:7777", true}, {"localhost:7777", true},
		{"0.0.0.0:7777", true}, {"[::]:7777", true}, {"10.0.0.5:7777", true}, {"100.64.1.2:7777", true}, {"[fd00::1]:7777", true},
		{":7777", false}, {"localhost.evil.com:7777", false}, {"example.com:7777", false}, {"0.0.0.0", false}, {"[::]", false}, {"10.0.0.5:", false},
		{"127.0.0.1:0", false}, {"127.0.0.1:65536", false}, {"127.0.0.1:07777", false}, {"127.0.0.1:", false}, {"127.0.0.1", false}, {"127.0.0.1:-1", false}, {"127.0.0.1:abc", false},
	} {
		t.Run(tt.listen, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(fmt.Sprintf("listen = %q\n", tt.listen)), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if (err == nil) != tt.ok {
				t.Fatalf("Load listen %q: %v, want ok=%v", tt.listen, err, tt.ok)
			}
			if !tt.ok && (!strings.Contains(err.Error(), "listen") || !strings.Contains(err.Error(), path)) {
				t.Fatalf("missing context: %v", err)
			}
			if tt.listen == "" && cfg.Listen != DefaultListen {
				t.Fatalf("Listen = %q", cfg.Listen)
			}
		})
	}
}

func TestUpstreamURLValidation(t *testing.T) {
	for _, tt := range []struct {
		url string
		ok  bool
	}{
		{"https://example.com/mcp", true}, {"HTTPS://EXAMPLE.COM/mcp", true}, {"https://example.com:1", true}, {"https://example.com:65535", true}, {"https://example.com:00443", true},
		{"https://example.com./mcp", true}, {"https://[::1]/mcp", true}, {"https://user:pass@example.com/mcp", false}, {"https://user@example.com/mcp", false}, {"https://@example.com/mcp", false},
		{"https://example.com/mcp#frag", false}, {"https://example.com/mcp#", false},
		{"http://127.0.0.1/mcp", true}, {"HTTP://127.2.3.4:7778/mcp", true}, {"http://[::1]:7778/mcp", true}, {"http://[::ffff:127.0.0.1]/mcp", true}, {"http://localhost:7778/mcp", true},
		{"http://10.0.0.5/mcp", false}, {"http://example.com/mcp", false}, {"HTTP://example.com/mcp", false}, {"http://localhost.evil.com/mcp", false}, {"http://127.0.0.1@evil.com/mcp", false}, {"http://0.0.0.0/mcp", false}, {"http://[::]/mcp", false},
		{"https://example.com:0", false}, {"https://example.com:65536", false}, {"https://example.com:", false}, {"https://example.com:abc", false},
		{"https://example.0x/mcp", false}, {"https://a.0X./mcp", false}, {"https://example.0xF/mcp", false}, {"https://example.123/mcp", false}, {"https://example.123./mcp", false},
		{"https://xn--.com/mcp", false}, {"https://XN--.com/mcp", false}, {"https://example.xn--/mcp", false},
		{"https://[127.0.0.1]/mcp", false}, {"https://[fe80::1%25en0]/mcp", false}, {"https://::1/mcp", false},
		{"https://example.com|evil/mcp", false}, {"https://example.com>/mcp", false}, {"https:///mcp", false}, {"ftp://example.com/mcp", false}, {"/mcp", false},
	} {
		t.Run(tt.url, func(t *testing.T) {
			c := &Config{}
			err := setServer(c, "work", "echo", tt.url)
			if (err == nil) != tt.ok {
				t.Fatalf("setServer(%q): %v, want ok=%v", tt.url, err, tt.ok)
			}
			if !tt.ok && !strings.Contains(err.Error(), "work: ") {
				t.Fatalf("missing entry: %v", err)
			}
		})
	}
}

// TestUpstreamURLIsCanonical pins N1: the URL a server keeps, the one sign-in
// expects as protected-resource metadata's resource (RFC 9728 §3.3) and sends
// as resource (RFC 8707), has its scheme and host in lowercase (MCP
// 2025-11-25, "Canonical Server URI"; RFC 3986 §6.2.2.1), and its path as
// typed. A file loaded and a server set agree, and the id stays.
func TestUpstreamURLIsCanonical(t *testing.T) {
	for typed, want := range map[string]string{
		"https://EXAMPLE.COM/MCP/Path":         "https://example.com/MCP/Path",
		"HTTPS://Example.Com:8443/mcp?":        "https://example.com:8443/mcp?",
		"https://[::ABCD]/Mcp":                 "https://[::abcd]/Mcp",
		"https://EXAMPLE.COM.":                 "https://example.com.",
		"HTTP://127.0.0.1:7778/Mcp%2Fx":        "http://127.0.0.1:7778/Mcp%2Fx",
		"https://example.com/mcp":              "https://example.com/mcp",
		"https://example.com/A%2fB/../EXAMPLE": "https://example.com/A%2fB/../EXAMPLE",
	} {
		t.Run(typed, func(t *testing.T) {
			c := &Config{}
			if err := setServer(c, "work", "", typed); err != nil {
				t.Fatal(err)
			}
			if got := c.Server("work").URL; got != want {
				t.Fatalf("set %q: URL = %q, want %q", typed, got, want)
			}
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(fixture(fmt.Sprintf("[[servers]]\nid = %q\nname = 'work'\nurl = %q\n", serverID, typed))), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if s := cfg.Server("work"); s.URL != want || s.ID != serverID {
				t.Fatalf("load %q: URL = %q, id = %q; want %q, %q", typed, s.URL, s.ID, want, serverID)
			}
		})
	}
}

func TestLoadInvalidEntry(t *testing.T) {
	for _, raw := range []string{"http://10.0.0.5/mcp", "https://example.com:65536/mcp", "https://example.0x/mcp"} {
		t.Run(raw, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			original := []byte(fixture(fmt.Sprintf("[[servers]]\nid = %q\nname = 'work'\nurl = %q\n[[servers]]\nid = %q\nname = 'valid'\nurl = 'https://example.com/mcp'\n", serverID, raw, otherID)))
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err == nil || cfg != nil {
				t.Fatalf("Load = %+v, %v; want failure", cfg, err)
			}
			if !strings.Contains(err.Error(), "work: ") || !strings.Contains(err.Error(), path) {
				t.Fatalf("missing entry/path: %v", err)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(after, original) {
				t.Fatal("Load rewrote invalid config")
			}
		})
	}
}

func TestValidationNames(t *testing.T) {
	for _, tt := range []struct {
		profile, name string
		ok            bool
	}{
		{"api", "echo", true}, {"oauth", "echo", true}, {"assets", "echo", true}, {"skills", "echo", true}, {"", "echo", false}, {"Work", "echo", false}, {"-work", "echo", false}, {"work_x", "echo", false},
		{"work", "", true}, {"work", "Echo", false}, {"work", "-echo", false}, {"work", "echo_x", false}, {"0-work", "1-echo", true},
	} {
		t.Run(tt.profile+"/"+tt.name, func(t *testing.T) {
			err := setServer(&Config{}, tt.profile, tt.name, "https://example.com/mcp")
			if (err == nil) != tt.ok {
				t.Fatalf("setServer names: %v, want ok=%v", err, tt.ok)
			}
		})
	}
}

// A listener on every address is reached at 127.0.0.1; any other at its own address.
func TestEndpointHost(t *testing.T) {
	for listen, want := range map[string]string{"0.0.0.0:7777": "127.0.0.1:7777", "[::]:7777": "127.0.0.1:7777", "127.0.0.1:7777": "127.0.0.1:7777", "localhost:7777": "localhost:7777", "[::1]:7777": "[::1]:7777", "10.0.0.5:7777": "10.0.0.5:7777"} {
		cfg := &Config{Listen: listen}
		if err := setServer(cfg, "work", "x", "https://example.com/mcp"); err != nil {
			t.Fatal(err)
		}
		if got := cfg.Endpoint(cfg.Server("work")); !strings.HasPrefix(got, "http://"+want+"/v1/mcp/work-") {
			t.Errorf("listen %s: endpoint %s, want host %s", listen, got, want)
		}
	}
}

// A server URL naming coatcheck's own listener would send its requests back into itself.
func TestSelfURLRefused(t *testing.T) {
	for _, tc := range []struct {
		listen, url string
		self        bool
	}{
		{"127.0.0.1:7777", "http://127.0.0.1:7777/v1/mcp/x/y", true},
		{"127.0.0.1:7777", "http://127.9.9.9:7777/mcp", true},
		{"127.0.0.1:7777", "http://LOCALHOST.:7777/mcp", true},
		{"127.0.0.1:7777", "http://[::1]:7777/mcp", true},
		{"127.0.0.1:7777", "https://0.0.0.0:7777/mcp", true},
		{"127.0.0.1:7777", "https://[::]:7777/mcp", true},
		{"localhost:80", "http://127.0.0.1/mcp", true},
		{"127.0.0.1:443", "https://localhost/mcp", true},
		{"127.0.0.1:7777", "http://127.0.0.1:7778/mcp", false},
		{"127.0.0.1:7777", "https://example.com:7777/mcp", false},
		{"127.0.0.1:7777", "http://localhost/mcp", false},
		{"0.0.0.0:7777", "http://127.0.0.1:7777/mcp", true},
		{"0.0.0.0:7777", "https://example.com:7777/mcp", false},
	} {
		t.Run(tc.listen+" "+tc.url, func(t *testing.T) {
			added := &Config{Listen: tc.listen}
			if err := setServer(added, "work", "x", tc.url); errors.Is(err, ErrSelf) != tc.self {
				t.Fatalf("add: %v, want refused=%v", err, tc.self)
			}
			edited := &Config{Listen: tc.listen}
			if err := setServer(edited, "work", "x", "https://example.com/mcp"); err != nil {
				t.Fatal(err)
			}
			if _, err := edited.ReplaceServer("work", &Server{URL: tc.url}, nil); errors.Is(err, ErrSelf) != tc.self {
				t.Fatalf("edit: %v, want refused=%v", err, tc.self)
			}
			if tc.self && edited.Server("work").URL != "https://example.com/mcp" {
				t.Fatalf("edit kept %q", edited.Server("work").URL)
			}
		})
	}
}

// On a listener on every address, this machine's own addresses reach it too.
func TestSelfOwnAddress(t *testing.T) {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ip := a.(*net.IPNet).IP
		if !Self("0.0.0.0:7777", net.JoinHostPort(ip.String(), "7777")) {
			t.Errorf("%s is not self", ip)
		}
		if ip.To4() != nil && !Self("0.0.0.0:7777", net.JoinHostPort("::ffff:"+ip.String(), "7777")) {
			t.Errorf("%s as an IPv6 address is not self", ip)
		}
		if Self("0.0.0.0:7777", net.JoinHostPort(ip.String(), "7778")) {
			t.Errorf("%s on another port is self", ip)
		}
	}
	if Self("0.0.0.0:7777", "203.0.113.9:7777") {
		t.Error("a foreign address is self")
	}
}
