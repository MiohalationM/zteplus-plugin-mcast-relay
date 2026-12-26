package applet

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"sync"
	"time"
)

const (
	maxStreams    = 4
	maxClients    = 8
	maxPacket     = 4096
	signalTimeout = 8 * time.Second
)

type source interface {
	io.ReadCloser
	SetReadDeadline(time.Time) error
}

type stream struct {
	src      source
	clients  map[chan []byte]bool
	received uint64
	dropped  uint64
	invalid  uint64
}

type relay struct {
	mu      sync.Mutex
	cfg     config
	streams map[string]*stream
	open    func(string, netip.AddrPort) (source, error)
}

func newRelay(c config) *relay {
	return &relay{cfg: c, streams: make(map[string]*stream), open: join}
}

func (r *relay) stopLocked(path string) {
	s := r.streams[path]
	delete(r.streams, path)
	s.src.Close()
	for q := range s.clients {
		close(q)
	}
}

// A renamed channel keeps its existing viewers. Remove immediately on
// revocation, protocol change or an upstream interface change.
func (r *relay) replace(c config) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for path := range r.streams {
		if c.Interface != r.cfg.Interface || !c.has(path) {
			r.stopLocked(path)
		}
	}
	r.cfg = c
}

func (c config) has(path string) bool {
	return slices.ContainsFunc(c.Channels, func(ch channel) bool { return ch.path() == path })
}

var (
	errMissing = errors.New("频道未配置")
	errBusy    = errors.New("已达到并发上限")
	errJoin    = errors.New("无法加入组播，请检查接收接口是否可用")
)

func (r *relay) subscribe(path string) (<-chan []byte, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.cfg.Channels, func(ch channel) bool { return ch.path() == path })
	if i < 0 {
		return nil, nil, errMissing
	}
	ch := r.cfg.Channels[i]
	total := 0
	for _, s := range r.streams {
		total += len(s.clients)
	}
	s := r.streams[path]
	if total >= maxClients || s == nil && len(r.streams) >= maxStreams {
		return nil, nil, errBusy
	}
	if s == nil {
		src, err := r.open(r.cfg.Interface, ch.Group)
		if err != nil {
			return nil, nil, errJoin
		}
		s = &stream{src: src, clients: make(map[chan []byte]bool)}
		r.streams[path] = s
		go r.receive(path, s, ch.Protocol == "rtp")
	}
	q := make(chan []byte, 64)
	s.clients[q] = true
	release := func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.streams[path] != s {
			return
		}
		delete(s.clients, q)
		if len(s.clients) == 0 {
			r.stopLocked(path)
		}
	}
	return q, release, nil
}

// RTP v2 with optional CSRCs, header extension and padding. Accept dynamic
// payload types too, but only forward complete 188-byte MPEG-TS packets.
func payload(b []byte, rtp bool) []byte {
	if rtp {
		if len(b) < 12 || b[0]>>6 != 2 {
			return nil
		}
		n := 12 + 4*int(b[0]&15)
		if b[0]&0x10 != 0 {
			if len(b) < n+4 {
				return nil
			}
			n += 4 + 4*int(binary.BigEndian.Uint16(b[n+2:n+4]))
		}
		if n >= len(b) {
			return nil
		}
		if b[0]&0x20 != 0 {
			pad := int(b[len(b)-1])
			if pad == 0 || pad >= len(b)-n {
				return nil
			}
			b = b[:len(b)-pad]
		}
		b = b[n:]
	}
	if len(b) == 0 || len(b)%188 != 0 {
		return nil
	}
	for i := 0; i < len(b); i += 188 {
		if b[i] != 0x47 {
			return nil
		}
	}
	return b
}

func (r *relay) receive(path string, s *stream, rtp bool) {
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if r.streams[path] == s {
			r.stopLocked(path)
		}
	}()
	buf := make([]byte, maxPacket+1)
	deadline := time.Now().Add(signalTimeout)
	for {
		if s.src.SetReadDeadline(deadline) != nil {
			return
		}
		n, err := s.src.Read(buf)
		if err != nil || time.Now().After(deadline) {
			return
		}
		b := payload(buf[:n], rtp)
		r.mu.Lock()
		if r.streams[path] != s {
			r.mu.Unlock()
			return
		}
		if len(b) == 0 || n > maxPacket {
			s.invalid++
			r.mu.Unlock()
			continue
		}
		deadline = time.Now().Add(signalTimeout)
		s.received += uint64(len(b))
		// One immutable copy per datagram, shared by bounded queues. A slow
		// player cannot block the receiver or the other viewers.
		packet := bytes.Clone(b)
		for q := range s.clients {
			select {
			case q <- packet:
			default:
				s.dropped++
			}
		}
		r.mu.Unlock()
	}
}

func (r *relay) play(w http.ResponseWriter, req *http.Request) {
	path := req.URL.Path
	w.Header().Set("Content-Type", "video/mp2t")
	if req.Method == http.MethodHead {
		r.mu.Lock()
		exists := r.cfg.has(path)
		r.mu.Unlock()
		if !exists {
			w.WriteHeader(404)
		}
		return
	}
	q, release, err := r.subscribe(path)
	if err != nil {
		code := http.StatusServiceUnavailable
		if err == errMissing {
			code = http.StatusNotFound
		}
		http.Error(w, err.Error(), code)
		return
	}
	defer release()
	ctrl := http.NewResponseController(w)
	started := false
	lastFlush := time.Time{}
	for {
		select {
		case <-req.Context().Done():
			return
		case packet, ok := <-q:
			if !ok {
				if !started {
					http.Error(w, "未收到有效的 MPEG-TS 数据，请检查接口、组播源和协议", 504)
				}
				return
			}
			now := time.Now()
			flush := now.Sub(lastFlush) >= 100*time.Millisecond
			if flush {
				_ = ctrl.SetWriteDeadline(now.Add(5 * time.Second))
			}
			if _, err := w.Write(packet); err != nil {
				return
			}
			started = true
			if flush {
				if ctrl.Flush() != nil {
					return
				}
				lastFlush = now
			}
		}
	}
}
