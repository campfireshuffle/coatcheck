package config

import (
	"bytes"
	"encoding/json"
	"math/rand"
	"os/exec"
	"testing"
)

func TestAcceptedURLsParseInWHATWG(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatal("node is required for the WHATWG differential probe")
	}
	hosts := []string{"example.com", "EXAMPLE.COM.", "example.0x", "a.0X.", "example.0xF", "example.123", "example.123.", "127.0.0.1", "127.1", "0x7f000001", "2130706433", "localhost", "localhost.evil.com", "10.0.0.5", "[::1]", "[::ffff:127.0.0.1]", "[::]", "[127.0.0.1]", "[fe80::1%25en0]", "::1", "bücher.de", "xn--bcher-kva.de", "xn--.com", "XN--.com", "example.xn--", "exa_mple.com", "example..com", "example.com|evil", "example.com>", "example%2ecom", "a.9q", "", "-example.com", "example.c-"}
	var corpus []string
	for _, scheme := range []string{"https", "HTTPS", "http", "HTTP", "ftp"} {
		for _, host := range hosts {
			for _, port := range []string{"", ":", ":0", ":1", ":443", ":00443", ":65535", ":65536", ":99999"} {
				for _, user := range []string{"", "user:pass@", "127.0.0.1@", "user%5c@"} {
					corpus = append(corpus, scheme+"://"+user+host+port+"/mcp?q=1#fragment")
				}
			}
		}
	}
	rand.New(rand.NewSource(42)).Shuffle(len(corpus), func(i, j int) { corpus[i], corpus[j] = corpus[j], corpus[i] })
	input, err := json.Marshal(corpus)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("node", "-e", `let s='';process.stdin.on('data',c=>s+=c);process.stdin.on('end',()=>console.log(JSON.stringify(JSON.parse(s).map(s=>{try{new URL(s);return true}catch{return false}}))));`)
	cmd.Stdin = bytes.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var valid []bool
	if err := json.Unmarshal(output, &valid); err != nil {
		t.Fatal(err)
	}
	if len(valid) != len(corpus) {
		t.Fatalf("oracle returned %d results for %d inputs", len(valid), len(corpus))
	}
	accepted := 0
	for i, raw := range corpus {
		if err := (&Config{}).SetServer("work", "echo", raw); err == nil {
			accepted++
			if !valid[i] {
				t.Errorf("accepted URL rejected by WHATWG: %s", raw)
			}
		}
	}
	if accepted == 0 {
		t.Fatal("no accepted URLs exercised")
	}
	t.Logf("%d URLs, %d accepted, seed 42", len(corpus), accepted)
}
