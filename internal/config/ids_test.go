package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNamesCannotShadowIDs(t *testing.T) {
	c := &Config{}
	first, err := c.SetProfile("first", Profile{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.SetProfile("second", Profile{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetServer("one", "first", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	if err := c.SetServer("two", "first", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	one, two := c.Server("one"), c.Server("two")
	for _, name := range []string{second.ID, Suffix(second.ID), two.ID, Suffix(two.ID)} {
		if _, err := c.SetProfile(first.ID, Profile{Name: name}); err == nil {
			t.Errorf("profile renamed to ID-shaped %q", name)
		}
		if _, err := c.SetProfile(name, Profile{}); err == nil {
			t.Errorf("profile created with ID-shaped %q", name)
		}
		if _, err := c.ReplaceServer(one.ID, &Server{Name: name, URL: "https://example.com/mcp"}, []string{first.ID}); err == nil {
			t.Errorf("server renamed to ID-shaped %q", name)
		}
	}
	first.Name, one.Name = "first", "one" // undo the rejected renames
	if c.Profile(second.ID) != second || c.Server(two.ID) != two {
		t.Fatal("lookup by ID returned another entity")
	}
	s, err := c.ReplaceServer(two.ID, &Server{URL: "https://example.com/mcp"}, []string{second.ID})
	if err != nil || s != two || len(s.Profiles) != 1 || s.Profiles[0].ID != second.ID {
		t.Fatalf("membership assignment by ID went elsewhere: %v %v", s, err)
	}
	if p, _, err := c.RemoveProfile(second.ID); err != nil || p != second || c.Profile("first") != first {
		t.Fatalf("delete by ID removed %v, %v", p, err)
	}
}

func TestLoadRejectsIDShapedNames(t *testing.T) {
	c := &Config{}
	if err := c.SetServer("one", "", "https://example.com/mcp"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{c.Profiles[0].ID, "0123456789ab"} {
		for _, old := range []string{`name = "default"`, `name = "one"`} {
			edited := strings.Replace(string(raw), old, `name = "`+name+`"`, 1)
			if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(path); err == nil {
				t.Errorf("Load accepted %s renamed to %q", old, name)
			}
		}
	}
}
