package proxy

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"conduitvpn/internal/egress"
)

// TestSocks5RequestParsing exercises the request path with a fake
// upstream: greeting → CONNECT to 1.2.3.4:80 → relay.
func TestSocks5RequestParsing(t *testing.T) {
	s := New("127.0.0.1", 0, "", "", "8.8.8.8", 10, egress.New("container"))

	client, server := net.Pipe()
	defer client.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.handle(server)
	}()

	// greeting
	if _, err := client.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		t.Fatal(err)
	}
	resp := make([]byte, 2)
	if _, err := readFull(client, resp); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(resp, []byte{0x05, 0x00}) {
		t.Fatalf("want greeting reply 05 00, got %v", resp)
	}

	// CONNECT to 1.2.3.4:80 (will fail to dial — the point is the parse path)
	req := []byte{0x05, 0x01, 0x00, 0x01, 1, 2, 3, 4, 0, 80}
	if _, err := client.Write(req); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 10)
	if _, err := readFull(client, reply); err != nil {
		t.Fatal(err)
	}
	// The dial may either succeed (0x00) or be refused (0x05) depending
	// on the local network — both are valid code paths. Assert structure.
	if reply[0] != 0x05 || reply[1] != 0x00 && reply[1] != 0x05 {
		t.Fatalf("unexpected socks reply: %v", reply)
	}
}

func TestReadSocksAddr(t *testing.T) {
	// domain form
	br := bufio.NewReader(bytes.NewReader([]byte{0x07, 'e', 'x', 'a', 'm', 'p', 'l', 'e'}))
	host, err := readSocksAddr(br, 0x03)
	if err != nil || host != "example" {
		t.Fatalf("domain parse: host=%q err=%v", host, err)
	}
	// IPv4 form
	br = bufio.NewReader(bytes.NewReader([]byte{1, 2, 3, 4}))
	host, err = readSocksAddr(br, 0x01)
	if err != nil || host != "1.2.3.4" {
		t.Fatalf("ipv4 parse: host=%q err=%v", host, err)
	}
}

func TestNormalizeTarget(t *testing.T) {
	cases := map[string]string{
		"example.com:443":       "example.com:443",
		"example.com":           "example.com:80",
		"https://example.com":   "example.com:80",
		"http://example.com:90": "example.com:90",
		"[::1]:8080":            "[::1]:8080",
	}
	for in, want := range cases {
		if got := normalizeTarget(in); got != want {
			t.Errorf("normalizeTarget(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHTTPProxyAuth(t *testing.T) {
	s := New("127.0.0.1", 0, "proxy", "correct-password", "8.8.8.8", 10, egress.New("container"))
	req := &http.Request{Header: make(http.Header)}
	req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("proxy:correct-password")))
	if !s.checkHTTPAuth(req) {
		t.Fatal("valid Proxy-Authorization should pass")
	}
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("proxy:correct-password")))
	req.Header.Del("Proxy-Authorization")
	if s.checkHTTPAuth(req) {
		t.Fatal("origin Authorization must not authenticate the proxy")
	}
}

func readFull(conn net.Conn, b []byte) (int, error) {
	total := 0
	for total < len(b) {
		n, err := conn.Read(b[total:])
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

func TestServerCloseTerminatesActiveConnectRelay(t *testing.T) {
	// Local echo target that keeps connections open until closed.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	srv := New("127.0.0.1", 0, "", "", "8.8.8.8", 16, egress.New("container"))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}

	client, err := net.DialTimeout("tcp", srv.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	req := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", echoLn.Addr().String(), echoLn.Addr().String())
	if _, err := client.Write([]byte(req)); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(client)
	statusLine, err := br.ReadString('\n')
	if err != nil || !bytes.Contains([]byte(statusLine), []byte("200")) {
		t.Fatalf("unexpected CONNECT response: %q err=%v", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	// Verify relay is live before Close.
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo before close failed: %q err=%v", string(buf), err)
	}

	// Close must forcefully terminate the active relay and return promptly.
	closeDone := make(chan error, 1)
	go func() { closeDone <- srv.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			t.Fatalf("Close returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Close hung waiting on active CONNECT session")
	}

	// Subsequent reads/writes on the old client connection must fail.
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	_, readErr := br.ReadByte()
	if readErr == nil {
		t.Fatal("expected old CONNECT session to be closed after Server.Close()")
	}
}
