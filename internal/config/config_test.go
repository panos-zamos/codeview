package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultListen(t *testing.T) {
	c, err := Parse([]byte(`{"roots": ["/srv/code"]}`), "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "127.0.0.1:7810" {
		t.Fatalf("listen = %q, want 127.0.0.1:7810", c.Listen)
	}
}

func TestRejectsNonLoopbackListen(t *testing.T) {
	bad := []string{
		"0.0.0.0:7810",
		":7810",
		"192.168.1.5:7810",
		"[::]:7810",
		"localhost:7810",
		"example.com:7810",
		"127.0.0.1",
	}
	for _, addr := range bad {
		_, err := Parse([]byte(`{"roots": ["/srv/code"], "listen": "`+addr+`"}`), "/home/u")
		if err == nil {
			t.Errorf("listen %q: no error, want a refusal", addr)
		}
	}
	good := []string{"127.0.0.1:7810", "127.0.0.2:9000", "[::1]:7810"}
	for _, addr := range good {
		if _, err := Parse([]byte(`{"roots": ["/srv/code"], "listen": "`+addr+`"}`), "/home/u"); err != nil {
			t.Errorf("listen %q: %v", addr, err)
		}
	}
}

func TestRootsExpandTildeAndMustBeAbsolute(t *testing.T) {
	c, err := Parse([]byte(`{"roots": ["~/code/hobby", "/srv/code/"]}`), "/home/u")
	if err != nil {
		t.Fatal(err)
	}
	if c.Roots[0] != "/home/u/code/hobby" || c.Roots[1] != "/srv/code" {
		t.Fatalf("roots = %v", c.Roots)
	}
	if _, err := Parse([]byte(`{"roots": ["code"]}`), "/home/u"); err == nil {
		t.Fatal("relative root: no error")
	}
	if _, err := Parse([]byte(`{"roots": []}`), "/home/u"); err == nil {
		t.Fatal("no roots: no error")
	}
	if _, err := Parse([]byte(`{"roots": ["/a"], "root": "/b"}`), "/home/u"); err == nil {
		t.Fatal("unknown field: no error")
	}
}

func TestLoadReadsFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"roots": ["/srv/code"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil || len(c.Roots) != 1 {
		t.Fatalf("Load = %v, %v", c, err)
	}
}
