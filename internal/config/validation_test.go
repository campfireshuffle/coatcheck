package config

import (
	"bytes"
	"fmt"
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
		{"0.0.0.0:7777", false}, {":7777", false}, {"[::]:7777", false}, {"10.0.0.5:7777", false}, {"localhost.evil.com:7777", false},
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
		{"https://example.com./mcp", true}, {"https://[::1]/mcp", true}, {"https://user:pass@example.com/mcp", true},
		{"http://127.0.0.1/mcp", true}, {"HTTP://127.2.3.4:7777/mcp", true}, {"http://[::1]:7777/mcp", true}, {"http://[::ffff:127.0.0.1]/mcp", true}, {"http://localhost:7777/mcp", true},
		{"http://10.0.0.5/mcp", false}, {"http://example.com/mcp", false}, {"HTTP://example.com/mcp", false}, {"http://localhost.evil.com/mcp", false}, {"http://127.0.0.1@evil.com/mcp", false}, {"http://0.0.0.0/mcp", false}, {"http://[::]/mcp", false},
		{"https://example.com:0", false}, {"https://example.com:65536", false}, {"https://example.com:", false}, {"https://example.com:abc", false},
		{"https://example.0x/mcp", false}, {"https://a.0X./mcp", false}, {"https://example.0xF/mcp", false}, {"https://example.123/mcp", false}, {"https://example.123./mcp", false},
		{"https://xn--.com/mcp", false}, {"https://XN--.com/mcp", false}, {"https://example.xn--/mcp", false},
		{"https://[127.0.0.1]/mcp", false}, {"https://[fe80::1%25en0]/mcp", false}, {"https://::1/mcp", false},
		{"https://example.com|evil/mcp", false}, {"https://example.com>/mcp", false}, {"https:///mcp", false}, {"ftp://example.com/mcp", false}, {"/mcp", false},
	} {
		t.Run(tt.url, func(t *testing.T) {
			c := &Config{}
			err := c.SetServer("work", "echo", tt.url)
			if (err == nil) != tt.ok {
				t.Fatalf("SetServer(%q): %v, want ok=%v", tt.url, err, tt.ok)
			}
			if !tt.ok && !strings.Contains(err.Error(), "work/echo") {
				t.Fatalf("missing entry: %v", err)
			}
		})
	}
}

func TestLoadInvalidEntry(t *testing.T) {
	for _, raw := range []string{"http://10.0.0.5/mcp", "https://example.com:65536/mcp", "https://example.0x/mcp"} {
		t.Run(raw, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			original := []byte(fmt.Sprintf("[servers.work]\nurl = %q\naccounts = ['echo']\n[servers.valid]\nurl = 'https://example.com/mcp'\n", raw))
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err == nil || cfg != nil {
				t.Fatalf("Load = %+v, %v; want failure", cfg, err)
			}
			if !strings.Contains(err.Error(), "work/echo") || !strings.Contains(err.Error(), path) {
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
		{"api", "echo", false}, {"oauth", "echo", false}, {"assets", "echo", false}, {"skills", "echo", false}, {"", "echo", false}, {"Work", "echo", false}, {"-work", "echo", false}, {"work_x", "echo", false},
		{"work", "", false}, {"work", "Echo", false}, {"work", "-echo", false}, {"work", "echo_x", false}, {"0-work", "1-echo", true},
	} {
		t.Run(tt.profile+"/"+tt.name, func(t *testing.T) {
			err := (&Config{}).SetServer(tt.profile, tt.name, "https://example.com/mcp")
			if (err == nil) != tt.ok {
				t.Fatalf("SetServer names: %v, want ok=%v", err, tt.ok)
			}
		})
	}
}
