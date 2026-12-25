package authcheck

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
)

// No test reaches the network: every name but localhost fails to resolve, at
// once, for every transport.
func TestMain(m *testing.M) {
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("tests are offline")
	}}
	os.Exit(m.Run())
}

func TestOffline(t *testing.T) {
	if addrs, err := net.LookupHost("example.com"); err == nil || !strings.Contains(err.Error(), "tests are offline") {
		t.Fatalf("example.com = %v, %v", addrs, err)
	}
	if _, err := net.LookupHost("localhost"); err != nil {
		t.Fatal(err)
	}
}
