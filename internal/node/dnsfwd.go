// dnsfwd.go — the node's tunnel DNS resolver.
//
// The control plane pushes the node's tunnel gateway (e.g. 10.7.0.1) as the
// client's DNS. If nothing answers on that address, a full-tunnel client
// loses name resolution the moment the tunnel activates and "the internet
// stops working" — the exact symptom this forwarder removes.
//
// It is a deliberately simple UDP relay with no DNS parsing: each client
// query gets its own upstream socket, so replies can never be delivered to
// the wrong client, and a dead upstream is retried against the next one.
package node

import (
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

const dnsTimeout = 5 * time.Second

// dnsForwarder relays DNS queries from tunnel clients to upstream resolvers.
type dnsForwarder struct {
	conn      net.PacketConn
	upstreams []string
	wg        sync.WaitGroup
	closed    chan struct{}
	once      sync.Once
}

// parseResolvConf extracts nameserver addresses for the relay targets.
func parseResolvConf(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return []string{"1.1.1.1:53"}
	}
	var out []string
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "nameserver" && net.ParseIP(f[1]) != nil {
			out = append(out, net.JoinHostPort(f[1], "53"))
		}
	}
	if len(out) == 0 {
		return []string{"1.1.1.1:53"}
	}
	return out
}

// startDNSForwarder listens on listenAddr and relays to the node's resolvers.
func startDNSForwarder(listenAddr string) (*dnsForwarder, error) {
	pc, err := net.ListenPacket("udp", listenAddr)
	if err != nil {
		return nil, fmt.Errorf("listen %s: %w", listenAddr, err)
	}
	f := &dnsForwarder{
		conn:      pc,
		upstreams: parseResolvConf("/etc/resolv.conf"),
		closed:    make(chan struct{}),
	}
	f.wg.Add(1)
	go f.serve()
	return f, nil
}

func (f *dnsForwarder) serve() {
	defer f.wg.Done()
	buf := make([]byte, 1500)
	for {
		n, addr, err := f.conn.ReadFrom(buf)
		if err != nil {
			select {
			case <-f.closed:
				return
			default:
				continue
			}
		}
		payload := append([]byte(nil), buf[:n]...)
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			f.relay(payload, addr)
		}()
	}
}

// relay forwards one query upstream and writes the reply back to the client.
// A per-query upstream socket means the reply always belongs to this client.
func (f *dnsForwarder) relay(payload []byte, addr net.Addr) {
	var lastErr error
	for _, up := range f.upstreams {
		c, err := net.Dial("udp", up)
		if err != nil {
			lastErr = err
			continue
		}
		_ = c.SetDeadline(time.Now().Add(dnsTimeout))
		if _, err := c.Write(payload); err != nil {
			lastErr = err
			c.Close()
			continue
		}
		reply := make([]byte, 1500)
		n, err := c.Read(reply)
		c.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if _, err := f.conn.WriteTo(reply[:n], addr); err != nil {
			return
		}
		return
	}
	_ = lastErr // every upstream failed; the client will time out and retry
}

// Close stops the forwarder.
func (f *dnsForwarder) Close() error {
	f.once.Do(func() {
		close(f.closed)
		_ = f.conn.Close()
	})
	return nil
}
