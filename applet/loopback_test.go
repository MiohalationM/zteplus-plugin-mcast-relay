package applet

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

// Exercise both output transports on loopback only. No real multicast
// memberships, LAN devices, DNS, or proxy are used by this test.
func TestConcurrentUDPAndHTTPOnLoopback(t *testing.T) {
	a := fixture(t)
	a.ip = netip.MustParseAddr("127.0.0.1")
	a.subnet = netip.MustParsePrefix("127.0.0.0/8")
	f := fake()
	a.open = func(string, netip.AddrPort) (source, error) { return f, nil }
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: a.ip.AsSlice()})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ts := httptest.NewServer(http.HandlerFunc(a.playback))
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := a.cfg.Channels[0].path()
	done := make(chan error, 1)
	go func() { done <- a.forward(ctx, target{path, listener.LocalAddr().(*net.UDPAddr).AddrPort()}) }()
	gotHTTP := make(chan []byte, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+path, nil)
		client := http.Client{Transport: &http.Transport{Proxy: nil}}
		resp, err := client.Do(req)
		if err != nil {
			gotHTTP <- nil
			return
		}
		defer resp.Body.Close()
		data := make([]byte, 188)
		if _, err := io.ReadFull(resp.Body, data); err != nil {
			gotHTTP <- nil
			return
		}
		gotHTTP <- data
	}()
	for a.snapshot().Clients < 2 {
		select {
		case <-ctx.Done():
			t.Fatal("subscriptions timed out")
		case <-time.After(time.Millisecond):
		}
	}
	want := packet(8)
	f.data <- want
	_ = listener.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2048)
	n, err := listener.Read(buf)
	if err != nil || !bytes.Equal(want, buf[:n]) {
		t.Fatal("UDP mismatch", err)
	}
	if !bytes.Equal(<-gotHTTP, want) {
		t.Fatal("HTTP mismatch")
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
}
