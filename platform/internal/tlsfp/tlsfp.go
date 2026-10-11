// Package tlsfp fingerprints TLS clients from the raw ClientHello:
// JA3 and JA4_a (anonymized, no SNI value), stdlib only.
//
// Why a manual parse: Go's crypto/tls exposes ClientHelloInfo without
// extension order, GREASE markers, or ALPN negotiation detail -- all of
// which the fingerprints need. The parse below reads one TLSPlaintext
// record (type 0x16) and the ClientHello inside it, which is all a
// peeking listener ever needs before handing the bytes to the real
// handshake untouched.
//
// JA4_a carries no hostname (SNI presence only: d=domain, i=IP-literal),
// so a fingerprint row cannot leak browsing destinations. JA3 carries
// only numeric code points. Neither is identifying alone -- both are
// corroborating signals for the quarantine worker, never verdicts.
package tlsfp

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Hello is a parsed ClientHello: everything both fingerprints need.
type Hello struct {
	LegacyVersion uint16
	Ciphers       []uint16
	Extensions    []uint16
	Curves        []uint16 // extension 10
	PointFormats  []byte   // extension 11
	Versions      []uint16 // extension 43
	ALPN          string   // extension 16, first protocol
	SNIHost       bool     // extension 0 with a hostname
	SNIIP         bool     // extension 0 with an IP literal
}

// isGREASE reports RFC 8701 reserved values (both bytes equal, low
// nibble 0xa): 0x0a0a, 0x1a1a, ... 0xfafa. Fingerprints must drop them or
// every client looks unique per handshake.
func isGREASE(v uint16) bool {
	return v&0x0f0f == 0x0a0a
}

func filterGREASE(in []uint16) []uint16 {
	out := in[:0]
	for _, v := range in {
		if !isGREASE(v) {
			out = append(out, v)
		}
	}
	return out
}

type reader struct {
	b   []byte
	err bool
}

func (r *reader) u8() uint8 {
	if len(r.b) < 1 {
		r.err = true
		return 0
	}
	v := r.b[0]
	r.b = r.b[1:]
	return v
}

func (r *reader) u16() uint16 {
	if len(r.b) < 2 {
		r.err = true
		return 0
	}
	v := uint16(r.b[0])<<8 | uint16(r.b[1])
	r.b = r.b[2:]
	return v
}

func (r *reader) bytes(n int) []byte {
	if len(r.b) < n {
		r.err = true
		return nil
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}

// ParseClientHello parses one TLSPlaintext handshake record containing a
// ClientHello. Anything else (plain HTTP, garbage, short reads) is an
// error, and the caller must pass the bytes through untouched.
func ParseClientHello(record []byte) (*Hello, error) {
	r := &reader{b: record}
	if r.u8() != 0x16 {
		return nil, fmt.Errorf("tlsfp: not a handshake record")
	}
	r.u8()
	r.u8() // record version, ignored
	reclen := int(r.u16())
	if reclen <= 0 || len(r.b) < reclen || r.err {
		return nil, fmt.Errorf("tlsfp: truncated record")
	}
	r.b = r.b[:reclen]
	if r.u8() != 0x01 {
		return nil, fmt.Errorf("tlsfp: not a ClientHello")
	}
	// handshake length (3 bytes)
	if len(r.b) < 3 {
		return nil, fmt.Errorf("tlsfp: truncated handshake header")
	}
	r.b = r.b[3:]
	h := &Hello{}
	h.LegacyVersion = r.u16()
	r.bytes(32)          // random
	r.bytes(int(r.u8())) // session id
	cslen := int(r.u16())
	if cslen%2 != 0 {
		return nil, fmt.Errorf("tlsfp: odd cipher length")
	}
	for i := 0; i < cslen/2; i++ {
		h.Ciphers = append(h.Ciphers, r.u16())
	}
	r.bytes(int(r.u8())) // compression methods
	if len(r.b) == 0 {
		// No extensions: legal but fingerprint-poor.
		h.Ciphers = filterGREASE(h.Ciphers)
		return h, nil
	}
	extlen := int(r.u16())
	ext := &reader{b: r.bytes(extlen)}
	for len(ext.b) > 0 && !ext.err {
		typ := ext.u16()
		dlen := int(ext.u16())
		data := ext.bytes(dlen)
		if ext.err {
			break
		}
		h.Extensions = append(h.Extensions, typ)
		switch typ {
		case 0x0000: // server_name
			dr := &reader{b: data}
			listlen := int(dr.u16())
			_ = listlen
			for len(dr.b) > 0 && !dr.err {
				nametype := dr.u8()
				namelen := int(dr.u16())
				name := dr.bytes(namelen)
				if dr.err {
					break
				}
				if nametype == 0 {
					if net.ParseIP(string(name)) != nil {
						h.SNIIP = true
					} else {
						h.SNIHost = true
					}
				}
			}
		case 0x000a: // supported_groups
			dr := &reader{b: data}
			glen := int(dr.u16())
			for i := 0; i < glen/2 && !dr.err; i++ {
				h.Curves = append(h.Curves, dr.u16())
			}
		case 0x000b: // ec_point_formats
			dr := &reader{b: data}
			flen := int(dr.u8())
			h.PointFormats = dr.bytes(flen)
		case 0x0010: // ALPN
			dr := &reader{b: data}
			listlen := int(dr.u16())
			_ = listlen
			for len(dr.b) > 0 && !dr.err {
				plen := int(dr.u8())
				proto := dr.bytes(plen)
				if dr.err {
					break
				}
				if h.ALPN == "" {
					h.ALPN = string(proto)
				}
			}
		case 0x002b: // supported_versions
			dr := &reader{b: data}
			vlen := int(dr.u8())
			for i := 0; i < vlen/2 && !dr.err; i++ {
				h.Versions = append(h.Versions, dr.u16())
			}
		}
	}
	if r.err || ext.err {
		return nil, fmt.Errorf("tlsfp: truncated extensions")
	}
	h.Ciphers = filterGREASE(h.Ciphers)
	h.Extensions = filterGREASE(h.Extensions)
	h.Curves = filterGREASE(h.Curves)
	return h, nil
}

func joinU16(vs []uint16) string {
	parts := make([]string, 0, len(vs))
	for _, v := range vs {
		parts = append(parts, strconv.Itoa(int(v)))
	}
	return strings.Join(parts, "-")
}

// JA3 renders version,ciphers,extensions,curves,point-formats: the
// classic fingerprint. Empty when the hello carried nothing to hash.
func (h *Hello) JA3() string {
	if h == nil || len(h.Ciphers) == 0 {
		return ""
	}
	pf := make([]string, 0, len(h.PointFormats))
	for _, b := range h.PointFormats {
		pf = append(pf, strconv.Itoa(int(b)))
	}
	return fmt.Sprintf("%d,%s,%s,%s,%s",
		h.LegacyVersion, joinU16(h.Ciphers), joinU16(h.Extensions),
		joinU16(h.Curves), strings.Join(pf, "-"))
}

func sortedHex(vs []uint16) []string {
	cp := append([]uint16(nil), vs...)
	for i := 1; i < len(cp); i++ {
		for j := i; j > 0 && cp[j] < cp[j-1]; j-- {
			cp[j], cp[j-1] = cp[j-1], cp[j]
		}
	}
	out := make([]string, 0, len(cp))
	for _, v := range cp {
		out = append(out, fmt.Sprintf("%04x", v))
	}
	return out
}

func hash12(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// tlsVersion maps a hello to the JA4 single-hex version: supported_versions
// wins (that is why it exists), else the legacy field.
func (h *Hello) tlsVersion() string {
	best := h.LegacyVersion
	for _, v := range h.Versions {
		if v > best {
			best = v
		}
	}
	switch best {
	case 0x0304:
		return "13"
	case 0x0303:
		return "12"
	case 0x0302:
		return "11"
	case 0x0301:
		return "10"
	default:
		return "00"
	}
}

// JA4 renders the anonymized fingerprint:
//
//	t13d1516h2_<12-hex ciphers>_<12-hex extensions>
//
// Ciphers and extensions are sorted hex (order-free, so session
// resumption shuffles do not re-fingerprint); SNI and ALPN extension
// types are excluded from the extension hash (the ALPN value rides in
// the header, the hostname nowhere); counts cover the full non-GREASE
// extension list so the header still describes the wire shape.
func (h *Hello) JA4() string {
	if h == nil || len(h.Ciphers) == 0 {
		return ""
	}
	sni := "d"
	if h.SNIIP {
		sni = "i"
	}
	alpn := h.ALPN
	if alpn == "" {
		alpn = "00"
	}
	ciphers := sortedHex(h.Ciphers)
	var exts []uint16
	for _, e := range h.Extensions {
		if e == 0x0000 || e == 0x0010 {
			continue
		}
		exts = append(exts, e)
	}
	return fmt.Sprintf("t%s%s%02x%02x%s_%s_%s",
		h.tlsVersion(), sni, len(h.Ciphers), len(h.Extensions), alpn,
		hash12(strings.Join(ciphers, ",")),
		hash12(strings.Join(sortedHex(exts), ",")))
}

// Peek reads one TLS record head from conn without consuming it, parses a
// ClientHello when present, and returns a conn that replays the peeked
// bytes first. Non-TLS traffic passes through with a nil hello and no
// error, so one listener serves plaintext loopback and TLS alike.
func Peek(conn net.Conn, timeout time.Duration) (net.Conn, *Hello, error) {
	pc := &peekConn{Conn: conn}
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return pc, nil, nil
	}
	head := make([]byte, 5)
	n := 0
	for n < 5 {
		m, err := conn.Read(head[n:])
		if err != nil {
			_ = conn.SetReadDeadline(time.Time{})
			pc.buf = head[:n]
			return pc, nil, nil
		}
		n += m
	}
	_ = conn.SetReadDeadline(time.Time{})
	if head[0] != 0x16 {
		pc.buf = head[:n]
		return pc, nil, nil
	}
	reclen := int(head[3])<<8 | int(head[4])
	if reclen <= 0 || reclen > 1<<14 {
		pc.buf = head[:n]
		return pc, nil, nil
	}
	rest := make([]byte, reclen)
	m := 0
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	for m < reclen {
		k, err := conn.Read(rest[m:])
		if err != nil {
			break
		}
		m += k
	}
	_ = conn.SetReadDeadline(time.Time{})
	full := append(head[:n:n], rest[:m]...)
	pc.buf = full
	h, err := ParseClientHello(full)
	if err != nil {
		return pc, nil, nil
	}
	return pc, h, nil
}

// peekConn replays peeked bytes before reading the wire.
type peekConn struct {
	net.Conn
	buf []byte
}

func (c *peekConn) Read(b []byte) (int, error) {
	if len(c.buf) > 0 {
		n := copy(b, c.buf)
		c.buf = c.buf[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

// fpConn carries a parsed hello alongside the connection.
type fpConn struct {
	net.Conn
	hello *Hello
}

// Hello returns the parsed ClientHello, or nil for plaintext.
func (c *fpConn) Hello() *Hello { return c.hello }

type ctxKey struct{}

// Listener wraps a TCP listener: TLS ClientHellos are parsed (fingerprint
// kept on the conn) and, when tlsCfg is set, the handshake completes here
// so the fpConn handed to http.Serve still carries the hello. Plaintext
// passes through byte-identical either way; a TLS hello against a nil
// config is returned raw and fails the client's handshake fast, which is
// the honest answer for a plaintext-only deploy.
func Listener(inner net.Listener, timeout time.Duration, tlsCfg *tls.Config) net.Listener {
	return &listener{Listener: inner, timeout: timeout, tls: tlsCfg}
}

type listener struct {
	net.Listener
	timeout time.Duration
	tls     *tls.Config
}

func (l *listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	pc, h, _ := Peek(c, l.timeout)
	if h == nil || l.tls == nil {
		return &fpConn{Conn: pc, hello: h}, nil
	}
	tc := tls.Server(pc, l.tls)
	if err := tc.Handshake(); err != nil {
		_ = c.Close()
		return nil, err
	}
	return &fpConn{Conn: tc, hello: h}, nil
}

// WithHello stores a hello in the request context (via ConnContext).
func WithHello(ctx context.Context, h *Hello) context.Context {
	return context.WithValue(ctx, ctxKey{}, h)
}

// HelloFromContext returns the hello stashed by ConnContext, or nil.
func HelloFromContext(ctx context.Context) *Hello {
	h, _ := ctx.Value(ctxKey{}).(*Hello)
	return h
}

// ConnContextFunc adapts an *fpConn for http.Server.ConnContext.
func ConnContextFunc(ctx context.Context, c net.Conn) context.Context {
	if f, ok := c.(*fpConn); ok && f.hello != nil {
		return WithHello(ctx, f.hello)
	}
	return ctx
}
