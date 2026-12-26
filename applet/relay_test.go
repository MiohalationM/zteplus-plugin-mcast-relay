package applet

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestImport(t *testing.T) {
	list := "\ufeff#EXTM3U\r\n#EXTINF:-1 tvg-id=\"one\",新闻,高清\r\n#EXTVLCOPT:ignored\nudp://@239.1.1.1:5000\n测试二,rtp://239.1.1.2:5000\n239.1.1.3:6000"
	ch, err := parseChannels(list)
	if err != nil || len(ch) != 3 || ch[0].Name != "新闻,高清" || ch[1].path() != "/rtp/239.1.1.2:5000" {
		t.Fatal(ch, err)
	}
	cfg := config{Interface: "lan", Channels: ch}
	path := filepath.Join(t.TempDir(), "channels.json")
	if err = persist(path, cfg); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	loaded, err := load(path, "other")
	if err != nil || !slices.Equal(ch, loaded.Channels) || loaded.Interface != "lan" {
		t.Fatal(loaded, err)
	}
	if got := cfg.playlist("http://192.0.2.1:4022"); !strings.Contains(got, "http://192.0.2.1:4022/udp/239.1.1.1:5000") || strings.Contains(got, "EXTVLCOPT") {
		t.Fatal(got)
	}
	for _, raw := range []string{"224.0.0.251:5353", "127.0.0.1:53", "http://239.1.1.1:123", "[ff02::1]:5000", "239.1.1.1:0", "239.0.0.1:65536", "udp://example.invalid:8", "239.1.1.1:123\nrtp://239.1.1.1:123", "bad\rname,239.1.1.1:44", "#EXTM3U"} {
		if _, err := parseChannels(raw); err == nil {
			t.Fatal("accepted", raw)
		}
	}
}

func packet(v byte) []byte {
	data := bytes.Repeat([]byte{v}, 188)
	data[0] = 0x47
	return data
}

func TestRTP(t *testing.T) {
	want := append(packet(3), packet(5)...)
	header := []byte{0xb1, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 2, 3, 4, 0, 1, 0, 1, 0, 1, 2, 3}
	data := append(append(header, want...), 0, 2)
	if !bytes.Equal(payload(data, true), want) {
		t.Fatal("CSRC, extension and padding")
	}
	for i := range data {
		_ = payload(data[:i], true)
	}
	for _, bad := range [][]byte{nil, {}, packet(1), {0x80, 33}, append([]byte{0xb0}, make([]byte, 24)...), append(bytes.Repeat([]byte{255}, 12), want...)} {
		if payload(bad, true) != nil {
			t.Fatal("invalid RTP accepted")
		}
	}
	want[188] = 1
	if payload(want, false) != nil {
		t.Fatal("bad TS sync byte")
	}
}

type fakeSource struct {
	data   chan []byte
	closed chan struct{}
	once   sync.Once
}

func fake() *fakeSource {
	return &fakeSource{data: make(chan []byte, 128), closed: make(chan struct{})}
}
func (f *fakeSource) Read(buf []byte) (int, error) {
	select {
	case p, ok := <-f.data:
		if !ok {
			return 0, io.EOF
		}
		return copy(buf, p), nil
	case <-f.closed:
		return 0, io.EOF
	}
}
func (f *fakeSource) Close() error                  { f.once.Do(func() { close(f.closed) }); return nil }
func (*fakeSource) SetReadDeadline(time.Time) error { return nil }

func fixture(t *testing.T) *app {
	t.Helper()
	channels, err := parseChannels("新闻,239.0.1.1:8888\n体育,rtp://239.0.1.2:8888\n239.0.1.3:8888\n239.0.1.4:8888\n239.0.1.5:8888")
	if err != nil {
		t.Fatal(err)
	}
	r := newRelay(config{Interface: "test", Channels: channels})
	r.open = func(string, netip.AddrPort) (source, error) { return fake(), nil }
	t.Cleanup(func() { r.replace(config{}) })
	return &app{relay: r, path: filepath.Join(t.TempDir(), "channels.json"), ip: netip.MustParseAddr("192.0.2.1"), subnet: netip.MustParsePrefix("192.0.2.0/24"), base: "http://192.0.2.1:4022"}
}

func read(t *testing.T, q <-chan []byte) []byte {
	t.Helper()
	select {
	case b := <-q:
		return b
	case <-time.After(time.Second):
		t.Fatal("timed out")
		return nil
	}
}

func TestConcurrentViewersAndRelease(t *testing.T) {
	a := fixture(t)
	f := fake()
	opens := 0
	a.open = func(string, netip.AddrPort) (source, error) { opens++; return f, nil }
	path := a.cfg.Channels[0].path()
	_, stopSlow, err := a.subscribe(path)
	if err != nil {
		t.Fatal(err)
	}
	q, release, err := a.subscribe(path)
	if err != nil || opens != 1 {
		t.Fatal(err, opens)
	}
	f.data <- []byte("invalid")
	for i := 0; i < 100; i++ {
		p := packet(byte(i))
		f.data <- p
		if !bytes.Equal(read(t, q), p) {
			t.Fatal("packet corrupted")
		}
	}
	s := a.snapshot().Active[path]
	if s.Invalid != 1 || s.Dropped != 36 || s.Clients != 2 || s.Bytes != 18800 {
		t.Fatal(s)
	}
	stopSlow()
	if a.snapshot().Clients != 1 {
		t.Fatal("premature close")
	}
	release()
	select {
	case <-f.closed:
	default:
		t.Fatal("not closed")
	}
	if len(a.snapshot().Active) != 0 {
		t.Fatal("leaked subscription")
	}
}

func TestLimitsAndReconfigure(t *testing.T) {
	a := fixture(t)
	c := a.config()
	first := c.Channels[0].path()
	for i := range maxStreams {
		if _, _, err := a.subscribe(c.Channels[i].path()); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := a.subscribe(c.Channels[maxStreams].path()); err != errBusy {
		t.Fatal(err)
	}
	for i := maxStreams; i < maxClients; i++ {
		if _, _, err := a.subscribe(first); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := a.subscribe(first); err != errBusy {
		t.Fatal(err)
	}
	c.Channels = c.Channels[:1]
	a.replace(c)
	if len(a.snapshot().Active) != 1 {
		t.Fatal("removed channels still live")
	}
	c.Interface = "different"
	a.replace(c)
	if a.snapshot().Clients != 0 {
		t.Fatal("old interface still live")
	}
}

func TestPlayback(t *testing.T) {
	a := fixture(t)
	ch := a.cfg.Channels[1]
	a.open = func(string, netip.AddrPort) (source, error) {
		f := fake()
		f.data <- append([]byte{0x80, 33, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, packet(7)...)
		close(f.data)
		return f, nil
	}
	for _, tc := range []struct {
		method, path, remote string
		code                 int
	}{
		{"GET", "/settings", "192.0.2.5:99", 404},
		{"GET", "/udp/239.9.9.9:9", "192.0.2.5:99", 404},
		{"GET", "/playlist.m3u", "198.51.100.2:99", 403},
		{"POST", "/targets", "192.0.2.5:99", 405},
		{"GET", "/playlist.m3u", "192.0.2.5:99", 200},
		{"HEAD", ch.path(), "192.0.2.5:99", 200},
		{"GET", ch.path(), "192.0.2.5:99", 200},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.RemoteAddr = tc.remote
		req.Header.Set("X-Forwarded-For", "192.0.2.7")
		w := httptest.NewRecorder()
		a.playback(w, req)
		if w.Code != tc.code {
			t.Fatal(tc, w.Code)
		}
		if tc.method == "GET" && tc.path == ch.path() && !bytes.Equal(w.Body.Bytes(), packet(7)) {
			t.Fatal("incorrect stream")
		}
	}
	a.open = func(string, netip.AddrPort) (source, error) { f := fake(); close(f.data); return f, nil }
	w := httptest.NewRecorder()
	a.playback(w, httptest.NewRequest("GET", ch.path(), nil))
	if w.Code != 504 {
		t.Fatal("no signal", w.Code)
	}
}

func TestAdmin(t *testing.T) {
	a := fixture(t)
	handler := a.admin()
	a.open = func(string, netip.AddrPort) (source, error) { f := fake(); f.data <- packet(1); return f, nil }
	for _, tc := range []struct {
		path, body string
		code       int
	}{
		{"/settings", "{}", 400},
		{"/settings", `{"list":"invalid"}`, 400},
		{"/settings", `{"list":""}{}`, 400},
		{"/targets", `{"targets":[{"channel":"/udp/239.0.1.1:8888","address":"198.51.100.1:5555"}]}`, 400},
		{"/probe?channel=/udp/239.0.1.1:8888", "{}", 200},
		{"/probe?channel=/udp/239.3.4.5:8888", "{}", 400},
	} {
		req := httptest.NewRequest("POST", tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatalf("%+v %v", tc, w)
		}
	}
	if a.snapshot().Clients != 0 || len(a.config().Channels) != 5 {
		t.Fatal("invalid requests changed relay")
	}
}

type memorySink struct{ bytes.Buffer }

func (*memorySink) SetWriteDeadline(time.Time) error { return nil }

func TestUDP(t *testing.T) {
	a := fixture(t)
	for _, ip := range []string{"192.0.2.0:1024", "192.0.2.1:5555", "192.0.2.255:5555", "192.0.2.9:53", "239.1.2.3:5555", "127.0.0.1:5555", "198.51.100.1:7777", "[::1]:1234"} {
		if a.validTarget(netip.MustParseAddrPort(ip)) {
			t.Fatal(ip)
		}
	}
	dst := target{a.cfg.Channels[0].path(), netip.MustParseAddrPort("192.0.2.8:5555")}
	c := a.config()
	c.Targets = []target{dst}
	if err := a.checkTargets(c); err != nil {
		t.Fatal(err)
	}
	c.Targets = append(c.Targets, dst)
	if a.checkTargets(c) == nil {
		t.Fatal("duplicate target")
	}
	q := make(chan []byte, 2)
	q <- packet(4)
	q <- packet(5)
	close(q)
	dstBuf := new(memorySink)
	starts := 0
	err := pump(context.Background(), q, dstBuf, func() { starts++ })
	if !errors.Is(err, io.EOF) || starts != 1 || !bytes.Equal(dstBuf.Bytes(), append(packet(4), packet(5)...)) {
		t.Fatal("UDP output", err)
	}
}

func TestHTTPAndUDPShareOneSource(t *testing.T) {
	a := fixture(t)
	f := fake()
	a.open = func(string, netip.AddrPort) (source, error) { return f, nil }
	ch := a.cfg.Channels[0].path()
	q1, stop1, _ := a.subscribe(ch)
	q2, stop2, _ := a.subscribe(ch)
	defer stop1()
	defer stop2()
	f.data <- packet(2)
	if !bytes.Equal(read(t, q1), read(t, q2)) {
		t.Fatal("different data")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := pump(ctx, q2, new(memorySink), nil); err != context.Canceled {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, ch, nil).WithContext(ctx)
	a.playback(httptest.NewRecorder(), req)
	if a.snapshot().Clients != 2 {
		t.Fatal("disconnected viewer leaked")
	}
}
