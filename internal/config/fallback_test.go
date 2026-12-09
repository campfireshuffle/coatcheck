package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const linearURL = "https://mcp.linear.app/mcp"

func profileNames(cfg *Config, s *Server) []string {
	var names []string
	for _, m := range s.Profiles {
		names = append(names, cfg.Profile(m.ID).Name)
	}
	return names
}

// No profile means no other profile: joining one leaves it, with its sign-in.
func TestFallbackIsExclusive(t *testing.T) {
	cfg := &Config{}
	if err := cfg.SetServer("linear", "", linearURL); err != nil {
		t.Fatal(err)
	}
	server := cfg.Server("linear")
	server.Profiles[0].Credential = strings.Repeat("a", 32)
	if err := cfg.SetServer("linear", "work", linearURL); err != nil {
		t.Fatal(err)
	}
	if names := profileNames(cfg, server); len(names) != 1 || names[0] != "work" || server.Profiles[0].Credential != strings.Repeat("a", 32) {
		t.Fatalf("after joining work: %v %+v", names, server.Profiles)
	}
	for _, profiles := range [][]string{{Fallback, "work"}, {"work", Fallback}} {
		if _, err := cfg.ReplaceServer("linear", &Server{URL: linearURL}, profiles); err != nil {
			t.Fatal(err)
		}
		if names := profileNames(cfg, server); len(names) != 1 || names[0] != "work" || server.Profiles[0].Credential != strings.Repeat("a", 32) {
			t.Fatalf("replace with %v: %v %+v", profiles, names, server.Profiles)
		}
	}
	// A server in no profile that joins one by replace takes its sign-in along.
	if err := cfg.SetServer("github", "", "https://api.githubcopilot.com/mcp"); err != nil {
		t.Fatal(err)
	}
	github := cfg.Server("github")
	github.Profiles[0].Credential = strings.Repeat("b", 32)
	if _, err := cfg.ReplaceServer("github", &Server{URL: "https://api.githubcopilot.com/mcp"}, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	if names := profileNames(cfg, github); len(names) != 1 || names[0] != "work" || github.Profiles[0].Credential != strings.Repeat("b", 32) {
		t.Fatalf("github joining work: %v %+v", names, github.Profiles)
	}
}

// Deleting a profile keeps the sign-in of a server that joined it from no profile.
func TestRemoveProfileAfterJoining(t *testing.T) {
	cfg := &Config{}
	if err := cfg.SetServer("linear", "", linearURL); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetServer("linear", "work", linearURL); err != nil {
		t.Fatal(err)
	}
	server := cfg.Server("linear")
	server.Membership(cfg.Profile("work").ID).Credential = strings.Repeat("a", 32)
	if _, _, err := cfg.RemoveProfile("work"); err != nil {
		t.Fatal(err)
	}
	if len(server.Profiles) != 1 || server.Profiles[0] != (Membership{ID: cfg.Profile(Fallback).ID, Credential: strings.Repeat("a", 32)}) {
		t.Fatalf("after deleting work: %+v", server.Profiles)
	}
}

// A written config listing a server in no profile and another shows it once.
func TestFallbackExclusiveOnRead(t *testing.T) {
	cfg := &Config{}
	if err := cfg.SetServer("linear", "work", linearURL); err != nil {
		t.Fatal(err)
	}
	fallback := cfg.Profile(Fallback)
	server := cfg.Server("linear")
	server.Profiles = append(server.Profiles, Membership{ID: fallback.ID, Credential: strings.Repeat("a", 32)})
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}
	if text, _ := os.ReadFile(path); !strings.Contains(string(text), fallback.ID) {
		t.Fatalf("save already dropped the fallback:\n%s", text)
	}
	read, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	s := read.Server("linear")
	if names := profileNames(read, s); len(names) != 1 || names[0] != "work" || s.Profiles[0].Credential != strings.Repeat("a", 32) {
		t.Fatalf("read: %v %+v", names, s.Profiles)
	}
}
