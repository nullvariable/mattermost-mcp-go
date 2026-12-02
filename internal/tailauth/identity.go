package tailauth

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"tailscale.com/client/tailscale/apitype"
	"time"
)

type Identity struct {
	ID, Device, Login string
	Tags              []string
}
type WhoIs func(context.Context, string) (Identity, error)

var errIdentity = errors.New("unknown or disallowed tailnet identity")

func DecodeWhoIs(r *apitype.WhoIsResponse) (Identity, error) {
	if r == nil || r.Node == nil || r.Node.StableID == "" || !r.Node.Hostinfo.Valid() || r.Node.Hostinfo.Hostname() == "" {
		return Identity{}, errIdentity
	}
	i := Identity{ID: string(r.Node.StableID), Device: hostname(r.Node.Hostinfo.Hostname()), Tags: r.Node.Tags}
	if r.UserProfile != nil {
		i.Login = r.UserProfile.LoginName
	}
	return i, nil
}
func Allowed(i Identity, rules []string) bool {
	if i.ID == "" || i.Device == "" {
		return false
	}
	for _, r := range rules {
		if r == "*" || (strings.HasPrefix(r, "user:") && len(i.Tags) == 0 && i.Login == r[5:]) || (strings.HasPrefix(r, "device:") && hostname(i.Device) == hostname(r[7:])) {
			return true
		}
		if strings.HasPrefix(r, "tag:") {
			for _, t := range i.Tags {
				if t == r {
					return true
				}
			}
		}
	}
	return false
}

// Always bound identity lookups, and never include raw backend errors in logs.
func identify(ctx context.Context, who WhoIs, addr string) (Identity, error) {
	if _, e := netip.ParseAddrPort(addr); e != nil {
		if _, e = netip.ParseAddr(addr); e != nil {
			return Identity{}, errIdentity
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	i, e := who(ctx, addr)
	if e != nil || ctx.Err() != nil || i.ID == "" || i.Device == "" {
		return Identity{}, errIdentity
	}
	return i, nil
}
func verify(ctx context.Context, who WhoIs, addr, expected, pinned string) (Identity, error) {
	i, e := identify(ctx, who, addr)
	if e != nil || hostname(i.Device) != hostname(expected) || (pinned != "" && i.ID != pinned) {
		return Identity{}, errIdentity
	}
	return i, nil
}
