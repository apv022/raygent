package main

import (
	"context"
	"net"
	"os"
	"runtime"
	"strings"
	"time"
)

// Android has no /etc/resolv.conf, so Go's own resolver (there is no cgo in the APK build)
// would ask 127.0.0.1:53 and fail. The APK passes the phone's current DNS servers in
// RAYGENT_DNS ("ip,ip"); without them, on Android, public resolvers are used.
func init() {
	servers := splitList(os.Getenv("RAYGENT_DNS"))
	if len(servers) == 0 {
		if runtime.GOOS != "android" && os.Getenv("ANDROID_ROOT") == "" {
			return
		}
		servers = []string{"1.1.1.1", "8.8.8.8", "9.9.9.9"}
	}
	for i, s := range servers {
		if _, _, err := net.SplitHostPort(s); err != nil {
			servers[i] = net.JoinHostPort(strings.Trim(s, "[]"), "53")
		}
	}
	d := &net.Dialer{Timeout: 4 * time.Second}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var last error
		for _, s := range servers {
			c, err := d.DialContext(ctx, network, s)
			if err == nil {
				return c, nil
			}
			last = err
		}
		return nil, last
	}}
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
