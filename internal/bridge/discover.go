package bridge

import (
	"context"
	"net"
	"sort"
	"strings"

	"github.com/libp2p/zeroconf/v2"
)

type Device struct{ Name, IP string }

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
