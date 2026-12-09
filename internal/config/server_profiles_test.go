package config

import (
	"testing"
)

func TestServerProfiles(t *testing.T) {
	cfg := &Config{}
	if err := cfg.SetServer("linear", "work", "https://mcp.linear.app/mcp"); err != nil {
		t.Fatal(err)
	}
	if s, p, err := cfg.Resolve("linear"); err != nil || s.Name != "linear" || p.Name != "work" {
		t.Fatalf("single profile: %v %v %v", s, p, err)
	}
	if err := cfg.SetServer("linear", "personal", "https://mcp.linear.app/mcp"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cfg.Resolve("linear"); err == nil {
		t.Fatal("ambiguous bare server accepted")
	}
	if err := cfg.SetServer("linear", "personal", "https://mcp.linear.app/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetServer("linear", "", "https://mcp.linear.app/mcp"); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Server("linear").Profiles) != 2 {
		t.Fatalf("profile added twice or default joined: %v", cfg.Server("linear").Profiles)
	}
	// Without -p a new server has no profile.
	if err := cfg.SetServer("solo", "", "https://mcp.linear.app/mcp"); err != nil || cfg.Server("solo").Profiles[0].ID != cfg.Profile(Fallback).ID {
		t.Fatalf("new server without a profile: %v %+v", err, cfg.Server("solo"))
	}
	for _, target := range []string{"linear/", "linear/missing", "linear/work/extra", "missing"} {
		if _, _, err := cfg.Resolve(target); err == nil {
			t.Errorf("accepted %q", target)
		}
	}
	if _, err := cfg.ReplaceServer("linear", &Server{URL: "https://mcp.linear.app/mcp"}, []string{"nobody"}); err == nil {
		t.Fatal("unknown profile accepted")
	}
}
