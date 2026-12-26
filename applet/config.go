package applet

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxChannels = 512

type channel struct {
	Name     string         `json:"name"`
	Protocol string         `json:"protocol"`
	Group    netip.AddrPort `json:"group"`
}

func (ch channel) path() string { return "/" + ch.Protocol + "/" + ch.Group.String() }

type config struct {
	Interface string    `json:"interface"`
	Channels  []channel `json:"channels"`
	Targets   []target  `json:"targets,omitempty"`
}

// Accept simple name,URL lists and extended M3U. Never fetch URLs or preserve
// player directives from a playlist supplied by the administrator.
func parseChannels(raw string) ([]channel, error) {
	control := netip.MustParsePrefix("224.0.0.0/24")
	out := []channel{}
	seen := make(map[netip.AddrPort]int)
	var title string
	for i, line := range strings.Split(strings.TrimPrefix(raw, "\ufeff"), "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if strings.HasPrefix(s, "#EXTINF:") {
			_, title, _ = strings.Cut(s, ",")
			continue
		}
		if strings.HasPrefix(s, "#") {
			continue
		}
		if name, addr, ok := strings.Cut(s, ","); ok {
			if strings.TrimSpace(addr) == "#genre#" {
				continue
			}
			title, s = name, strings.TrimSpace(addr)
		}
		proto, addr, ok := strings.Cut(s, "://")
		if !ok {
			proto, addr = "udp", s
		}
		proto = strings.ToLower(proto)
		ap, err := netip.ParseAddrPort(strings.TrimPrefix(addr, "@"))
		if err != nil || !ap.Addr().Is4() || !ap.Addr().IsMulticast() || control.Contains(ap.Addr()) || ap.Port() == 0 || (proto != "udp" && proto != "rtp") {
			return nil, fmt.Errorf("第 %d 行需要 IPv4 组播地址和端口，如 udp://@239.1.1.1:5000（不含 224.0.0.0/24）", i+1)
		}
		title = strings.TrimSpace(title)
		if title == "" {
			title = ap.String()
		}
		if utf8.RuneCountInString(title) > 80 || strings.IndexFunc(title, unicode.IsControl) >= 0 {
			return nil, fmt.Errorf("第 %d 行频道名含控制字符或超过 80 字", i+1)
		}
		if prev := seen[ap]; prev > 0 {
			return nil, fmt.Errorf("第 %d 行与第 %d 行的组播地址和端口重复", i+1, prev)
		}
		seen[ap] = i + 1
		if len(out) >= maxChannels {
			return nil, fmt.Errorf("最多保存 %d 个频道", maxChannels)
		}
		out = append(out, channel{title, proto, ap})
		title = ""
	}
	if len(out) == 0 && strings.TrimSpace(raw) != "" {
		return nil, errors.New("没有找到频道地址")
	}
	return out, nil
}

func (c config) playlist(base string) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, ch := range c.Channels {
		url := base + ch.path()
		if base == "" {
			url = ch.Protocol + "://@" + ch.Group.String()
		}
		fmt.Fprintf(&b, "#EXTINF:-1,%s\n%s\n", ch.Name, url)
	}
	return b.String()
}

func load(path, bridge string) (config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return config{Interface: bridge, Channels: []channel{}}, nil
	}
	if err != nil {
		return config{}, err
	}
	var c config
	if err = json.Unmarshal(data, &c); err != nil {
		return config{}, err
	}
	if len(c.Channels) > 0 {
		c.Channels, err = parseChannels(c.playlist(""))
	}
	return c, err
}

func persist(path string, c config) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if err = checkSpace(filepath.Dir(path), len(data)); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".channels-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func interfaces() []string {
	names := []string{}
	list, _ := net.Interfaces()
	for _, iface := range list {
		if iface.Flags&net.FlagLoopback == 0 && iface.Flags&net.FlagMulticast != 0 && iface.Flags&net.FlagUp != 0 {
			names = append(names, iface.Name)
		}
	}
	return names
}
