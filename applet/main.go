package applet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

const port = "4022"

func lanPrefix(ip netip.Addr) (netip.Prefix, error) {
	if ip.Is4() && (ip.IsGlobalUnicast() || ip.IsLoopback()) {
		addrs, err := net.InterfaceAddrs()
		if err != nil {
			return netip.Prefix{}, err
		}
		for _, addr := range addrs {
			p, err := netip.ParsePrefix(addr.String())
			if err == nil && p.Addr() == ip && p.Bits() > 0 {
				return p.Masked(), nil
			}
		}
	}
	return netip.Prefix{}, errors.New("RPKG_LAN_IP 不是本机可用的 LAN IPv4 地址")
}

func (r *relay) report(ctx context.Context) {
	urlBase, token := os.Getenv("RPKG_HOST_API"), os.Getenv("RPKG_HOST_TOKEN")
	u, err := url.Parse(urlBase)
	if err != nil || u.Scheme != "http" || !net.ParseIP(u.Hostname()).IsLoopback() || token == "" {
		return
	}
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	var last string
	for {
		st := r.snapshot()
		text := fmt.Sprintf("已配置 %d 个频道 · %d 路组播 · %d 个连接", st.Channels, len(st.Active), st.Clients)
		if text != last {
			data, _ := json.Marshal(map[string]string{"text": text})
			req, err := http.NewRequestWithContext(ctx, "POST", urlBase+"/v1/summary", bytes.NewReader(data))
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+token)
			if resp, err := client.Do(req); err == nil {
				resp.Body.Close()
				if resp.StatusCode/100 == 2 {
					last = text
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func run(ctx context.Context) error {
	data, sock := os.Getenv("RPKG_DATA_DIR"), os.Getenv("RPKG_ADMIN_SOCKET")
	if data == "" || sock == "" {
		return errors.New("缺少 RPKG 运行环境")
	}
	ip, _ := netip.ParseAddr(os.Getenv("RPKG_LAN_IP"))
	subnet, err := lanPrefix(ip)
	if err != nil {
		return err
	}
	path := filepath.Join(data, "channels.json")
	c, err := load(path, os.Getenv("RPKG_LAN_BRIDGE"))
	if err != nil {
		return fmt.Errorf("读取频道配置失败: %w", err)
	}
	addr := net.JoinHostPort(ip.String(), port)
	a := &app{relay: newRelay(c), path: path, base: "http://" + addr, subnet: subnet, ip: ip, pushes: make(map[target]func())}
	lan, err := net.Listen("tcp4", addr)
	if err != nil {
		return fmt.Errorf("无法监听局域网播放端口 %s: %w", port, err)
	}
	defer lan.Close()
	ui, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	defer ui.Close()
	if err = os.Chmod(sock, 0600); err != nil {
		return err
	}
	player := &http.Server{Handler: http.HandlerFunc(a.playback), ReadTimeout: 5 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8 << 10}
	admin := &http.Server{Handler: a.admin(), ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 32 << 10}
	errs := make(chan error, 2)
	a.reconcile(c)
	go func() { errs <- player.Serve(lan) }()
	go func() { errs <- admin.Serve(ui) }()
	go a.report(ctx)
	log.Printf("组播转单播已就绪，共 %d 个频道", len(c.Channels))
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	_ = player.Close()
	_ = admin.Close()
	a.saveMu.Lock()
	a.reconcile(config{})
	a.replace(config{})
	a.saveMu.Unlock()
	return err
}

func Main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
