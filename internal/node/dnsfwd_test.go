package node

import (
	"net"
	"os"
	"testing"
	"time"
)

func writeTestFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

// A query through the forwarder must be answered by the upstream and the
// reply must reach the client that asked (regression: an earlier draft
// could hand a reply to a different client).
func TestDNSForwarderRelaysToClient(t *testing.T) {
	up, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	// upstream: echo the payload back, tag enough bytes to be a "reply"
	go func() {
		buf := make([]byte, 1500)
		for {
			n, addr, err := up.ReadFrom(buf)
			if err != nil {
				return
			}
			up.WriteTo(append([]byte("R:"), buf[:n]...), addr)
		}
	}()

	fwdAddr := "127.0.0.1:0"
	pc, err := net.ListenPacket("udp", fwdAddr)
	if err != nil {
		t.Fatal(err)
	}
	f := &dnsForwarder{
		conn:      pc,
		upstreams: []string{up.LocalAddr().String()},
		closed:    make(chan struct{}),
	}
	// Redirect the listener onto the forwarder's port.
	pc.Close()
	pc2, err := net.ListenPacket("udp", pc.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	f.conn = pc2
	defer f.Close()
	f.wg.Add(1)
	go f.serve()

	client, err := net.Dial("udp", pc2.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.Write([]byte("query-abc")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 1500)
	n, err := client.Read(reply)
	if err != nil {
		t.Fatalf("no reply through the forwarder: %v", err)
	}
	if string(reply[:n]) != "R:query-abc" {
		t.Fatalf("reply mismatch: %q", reply[:n])
	}
}

// Two clients at once must each get their own answer.
func TestDNSForwarderIsolatesClients(t *testing.T) {
	up, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		buf := make([]byte, 1500)
		for {
			n, addr, err := up.ReadFrom(buf)
			if err != nil {
				return
			}
			// reply with what was asked, so each client can verify
			up.WriteTo(buf[:n], addr)
		}
	}()

	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	f := &dnsForwarder{
		conn:      pc,
		upstreams: []string{up.LocalAddr().String()},
		closed:    make(chan struct{}),
	}
	defer f.Close()
	f.wg.Add(1)
	go f.serve()

	ask := func(payload string) string {
		c, err := net.Dial("udp", pc.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		c.Write([]byte(payload))
		buf := make([]byte, 1500)
		n, err := c.Read(buf)
		if err != nil {
			t.Fatalf("client %s got no reply: %v", payload, err)
		}
		return string(buf[:n])
	}
	// Interleave: both clients ask different questions; answers must not swap.
	c1 := "who-is-alice"
	c2 := "who-is-bob"
	var got1, got2 string
	done := make(chan struct{}, 2)
	go func() { got1 = ask(c1); done <- struct{}{} }()
	go func() { got2 = ask(c2); done <- struct{}{} }()
	<-done
	<-done
	if got1 != c1 || got2 != c2 {
		t.Fatalf("replies crossed: got1=%q got2=%q", got1, got2)
	}
}

func TestParseResolvConf(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/resolv.conf"
	writeFileHelper(t, path, "nameserver 10.4.0.1\nnameserver 10.4.0.2\nsearch example\n")
	got := parseResolvConf(path)
	if len(got) != 2 || got[0] != "10.4.0.1:53" || got[1] != "10.4.0.2:53" {
		t.Fatalf("parse: %+v", got)
	}
	if got := parseResolvConf(dir + "/missing.conf"); len(got) != 1 || got[0] != "1.1.1.1:53" {
		t.Fatalf("missing file must fall back to a public resolver: %+v", got)
	}
}

func writeFileHelper(t *testing.T, path, content string) {
	t.Helper()
	if err := writeTestFile(path, content); err != nil {
		t.Fatal(err)
	}
}
