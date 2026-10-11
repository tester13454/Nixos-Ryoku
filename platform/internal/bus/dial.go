package bus

import (
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// redisAddr normalizes the configured value into a host:port for
// go-redis. Accepts full URLs (redis://host:port/db) and bare
// host:port; the database half is read by redisDB.
func redisAddr(raw string) string {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err == nil && u.Host != "" {
			return u.Host
		}
	}
	return raw
}

// redisDB extracts the database number from a redis:// URL, defaulting
// to 0 for bare addresses and garbage paths.
func redisDB(raw string) int {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Path == "" || u.Path == "/" {
		return 0
	}
	n, err := strconv.Atoi(strings.Trim(u.Path, "/"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// customDialer bounds AMQP dials: the default dialer has no timeout and
// a dead broker would hang startup past the readiness probe.
func customDialer(timeout time.Duration) func(network, addr string) (net.Conn, error) {
	return (&net.Dialer{Timeout: timeout}).Dial
}
