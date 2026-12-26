package applet

import (
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
)

//go:embed web/*
var web embed.FS

type app struct {
	*relay
	path   string
	base   string
	subnet netip.Prefix
	saveMu sync.Mutex
	ip     netip.Addr
	pushes map[target]func()
	states sync.Map
}

type stats struct {
	Clients int    `json:"clients"`
	Bytes   uint64 `json:"bytes"`
	Dropped uint64 `json:"dropped"`
	Invalid uint64 `json:"invalid"`
}

type status struct {
	Pushes   map[string]string `json:"pushes"`
	Active   map[string]stats  `json:"active"`
	Clients  int               `json:"clients"`
	Channels int               `json:"channels"`
}

func (r *relay) snapshot() status {
	r.mu.Lock()
	defer r.mu.Unlock()
	st := status{Active: make(map[string]stats), Channels: len(r.cfg.Channels)}
	for path, s := range r.streams {
		st.Active[path] = stats{len(s.clients), s.received, s.dropped, s.invalid}
		st.Clients += len(s.clients)
	}
	return st
}

func (r *relay) config() config {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg
}

func send(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(value)
}

func (a *app) settings(w http.ResponseWriter, req *http.Request) {
	send(w, 200, map[string]any{"config": a.config(), "interfaces": interfaces(), "base": a.base, "maxStreams": maxStreams, "maxClients": maxClients})
}

func decode(w http.ResponseWriter, req *http.Request, dst any) bool {

	fail := func(msg string) { send(w, 400, map[string]string{"error": msg}) }
	if !strings.EqualFold(strings.TrimSpace(strings.SplitN(req.Header.Get("Content-Type"), ";", 2)[0]), "application/json") {
		fail("需要 JSON 格式")
		return false
	}
	body := http.MaxBytesReader(w, req.Body, 512<<10)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
		fail("请求格式有误或超过 512 KiB")
		return false
	}
	return true
}

func (a *app) save(w http.ResponseWriter, req *http.Request) {
	var input struct {
		Interface string  `json:"interface"`
		List      *string `json:"list"`
	}
	fail := func(msg string) { send(w, 400, map[string]string{"error": msg}) }
	if !decode(w, req, &input) {
		return
	}
	if input.List == nil {
		fail("缺少频道列表")
		return
	}
	channels, err := parseChannels(*input.List)
	if err != nil {
		fail(err.Error())
		return
	}
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	prev := a.config()
	if len(channels) > 0 && !slices.Contains(interfaces(), input.Interface) {
		fail("请选择已启用并支持组播的接收接口")
		return
	}
	if len(channels) == 0 {
		input.Interface = prev.Interface
	}
	a.apply(w, req, config{Interface: input.Interface, Channels: channels, Targets: prev.Targets})
}

func (a *app) apply(w http.ResponseWriter, req *http.Request, c config) {
	// If the LAN changed, allow removing stale targets one at a time.
	prev := a.config()
	removing := len(c.Targets) < len(prev.Targets) && slices.Equal(c.Channels, prev.Channels)
	for _, t := range c.Targets {
		removing = removing && slices.Contains(prev.Targets, t)
	}
	if err := a.checkTargets(c); err != nil && !removing {
		send(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if !slices.Equal(c.Targets, prev.Targets) || c.Interface != prev.Interface || !slices.Equal(c.Channels, prev.Channels) {
		if persist(a.path, c) != nil {
			send(w, 500, map[string]string{"error": "无法保存，请检查插件存储空间和权限"})
			return
		}
		a.replace(c)
		a.reconcile(c)
	}
	a.settings(w, req)
}

func (a *app) admin() http.Handler {
	mux := http.NewServeMux()
	files, _ := fs.Sub(web, "web")
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
	mux.HandleFunc("GET /settings", a.settings)
	mux.HandleFunc("POST /settings", a.save)
	mux.HandleFunc("POST /probe", a.probe)
	mux.HandleFunc("POST /targets", a.targets)
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		st := a.snapshot()
		st.Pushes = make(map[string]string)
		a.states.Range(func(k, v any) bool { st.Pushes[k.(string)] = v.(string); return true })
		send(w, 200, st)
	})
	mux.HandleFunc("GET /channels.m3u", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="channels.m3u"`)
		w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
		_, _ = io.WriteString(w, a.config().playlist(a.base))
	})
	return mux
}

// Playback never shares a listener, configuration endpoint or cookie with
// the console. Ignore forwarded client addresses from untrusted callers.
func (a *app) playback(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	client, err := netip.ParseAddrPort(req.RemoteAddr)
	if err != nil || !a.subnet.Contains(client.Addr().Unmap()) {
		http.Error(w, "仅限本地网段", 403)
		return
	}
	if req.Method != "GET" && req.Method != "HEAD" {
		w.WriteHeader(405)
		return
	}
	if req.URL.Path == "/playlist.m3u" {
		w.Header().Set("Content-Type", "audio/x-mpegurl; charset=utf-8")
		_, _ = io.WriteString(w, a.config().playlist(a.base))
		return
	}
	a.play(w, req)
}

func (a *app) probe(w http.ResponseWriter, req *http.Request) {
	q, release, err := a.subscribe(req.URL.Query().Get("channel"))
	if err != nil {
		send(w, 400, map[string]string{"error": err.Error()})
		return
	}
	defer release()
	select {
	case <-req.Context().Done():
	case _, ok := <-q:
		if !ok {
			send(w, 504, map[string]string{"error": "未收到有效的 MPEG-TS 数据，请检查接收接口、组播地址和 UDP / RTP 协议"})
			return
		}
		send(w, 200, map[string]bool{"ok": true})
	}
}
