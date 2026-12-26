package applet

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"time"
)

type target struct {
	Channel string         `json:"channel"`
	Address netip.AddrPort `json:"address"`
}

func (a *app) validTarget(dst netip.AddrPort) bool {
	ip := dst.Addr()
	return ip.Is4() && ip.IsGlobalUnicast() && ip != a.ip && dst.Port() >= 1024 &&
		a.subnet.Contains(ip) && ip != a.subnet.Masked().Addr() && a.subnet.Contains(ip.Next())
}

func (a *app) checkTargets(c config) error {
	if len(c.Targets) > 4 {
		return errors.New("最多同时推送到 4 个目标")
	}
	seen := make(map[netip.AddrPort]bool)
	for _, t := range c.Targets {
		if !c.has(t.Channel) {
			return errors.New("请先停止已删除频道的 UDP 推送")
		}
		if !a.validTarget(t.Address) {
			return errors.New("目标必须是同一局域网中的其他设备，端口范围 1024–65535")
		}
		if seen[t.Address] {
			return errors.New("同一目标端口不能重复推送")
		}
		seen[t.Address] = true
	}
	return nil
}

func (a *app) targets(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Targets *[]target `json:"targets"`
	}
	if !decode(w, req, &body) {
		return
	}
	if body.Targets == nil {
		send(w, 400, map[string]string{"error": "缺少推送列表"})
		return
	}
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	c := a.config()
	c.Targets = *body.Targets
	a.apply(w, req, c)
}

// Called only on startup, configuration changes and shutdown under saveMu.
// Do not interrupt unrelated viewers when editing a push destination.
func (a *app) reconcile(c config) {
	a.states.Range(func(key, _ any) bool {
		if !slices.ContainsFunc(c.Targets, func(t target) bool { return t.Address.String() == key }) {
			a.states.Delete(key)
		}
		return true
	})
	for t, stop := range a.pushes {
		if !slices.Contains(c.Targets, t) || !a.validTarget(t.Address) {
			stop()
			delete(a.pushes, t)
			a.states.Delete(t.Address.String())
		}
	}
	for _, t := range c.Targets {
		key := t.Address.String()
		if !a.validTarget(t.Address) || !c.has(t.Channel) {
			a.states.Store(key, "目标已失效")
			continue
		}
		if a.pushes[t] != nil {
			continue
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		a.pushes[t] = func() { cancel(); <-done }
		go func() {
			defer close(done)
			for ctx.Err() == nil {
				a.states.Store(key, "等待信号")
				err := a.forward(ctx, t)
				if err == errJoin || err == errBusy {
					a.states.Store(key, err.Error())
				} else {
					a.states.Store(key, "接收或发送中断，正在重试")
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
				}
			}
		}()
	}
}

func (a *app) forward(ctx context.Context, t target) error {
	q, release, err := a.subscribe(t.Channel)
	if err != nil {
		return err
	}
	defer release()
	conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: a.ip.AsSlice()}, net.UDPAddrFromAddrPort(t.Address))
	if err != nil {
		return err
	}
	defer conn.Close()
	return pump(ctx, q, conn, func() { a.states.Store(t.Address.String(), "发送中") })
}

type sink interface {
	io.Writer
	SetWriteDeadline(time.Time) error
}

func pump(ctx context.Context, q <-chan []byte, dst sink, started func()) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case packet, ok := <-q:
			if !ok {
				return io.EOF
			}
			if err := dst.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
				return err
			}
			if _, err := dst.Write(packet); err != nil {
				return err
			}
			if started != nil {
				started()
				started = nil
			}
		}
	}
}
