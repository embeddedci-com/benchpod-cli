package bridge

import (
	"context"
	"net"
	"sort"
	"strings"

	"github.com/libp2p/zeroconf/v2"
)

type Device struct{ Name, IP string }

// Group is one bridge: all addresses it advertises under one name.
type Group struct {
	Name string
	IPs  []string
}

// Groups merges per-address entries of the same name into one device with
// several addresses, in first-seen order.
func Groups(devices []Device) []Group {
	var out []Group
	index := map[string]int{}
	for _, d := range devices {
		i, ok := index[d.Name]
		if !ok {
			i = len(out)
			index[d.Name] = i
			out = append(out, Group{Name: d.Name})
		}
		dup := false
		for _, ip := range out[i].IPs {
			dup = dup || ip == d.IP
		}
		if !dup {
			out[i].IPs = append(out[i].IPs, d.IP)
		}
	}
	return out
}

func Discover(ctx context.Context, ifaces []net.Interface) ([]Device, error) {
	entries := make(chan *zeroconf.ServiceEntry, 16)
	opts := []zeroconf.ClientOption{zeroconf.SelectIPTraffic(zeroconf.IPv4)}
	if len(ifaces) > 0 {
		opts = append(opts, zeroconf.SelectIfaces(ifaces))
	}
	if err := zeroconf.Browse(ctx, "_benchpod-wifi._tcp", "local.", entries, opts...); err != nil {
		return nil, err
	}
	var out []Device
	seen := map[Device]bool{}
	for e := range entries {
		name := strings.TrimSuffix(strings.TrimSuffix(e.HostName, "."), ".local")
		if !Host.MatchString(name) || e.Port != 443 {
			continue
		}
		for _, ip := range e.AddrIPv4 {
			d := Device{name, ip.String()}
			if ip.IsPrivate() && !seen[d] {
				out = append(out, d)
				seen[d] = true
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
