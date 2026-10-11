package tlsfp

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"testing"
	"time"
)

func pemEncode(kind string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
}

func readFull(c net.Conn, buf []byte, timeout time.Duration) error {
	_ = c.SetReadDeadline(time.Now().Add(timeout))
	defer c.SetReadDeadline(time.Time{})
	_, err := io.ReadFull(c, buf)
	return err
}

// buildHello crafts a deterministic ClientHello record: TLS 1.2 legacy
// version, two ciphers around a GREASE value, three extensions around a
// GREASE one, curves + point formats, ALPN h2, SNI example.com.
func buildHello(t *testing.T) []byte {
	t.Helper()
	body := []byte{}
	body = append(body, 0x03, 0x03) // legacy version 771
	for i := 0; i < 32; i++ {
		body = append(body, byte(i))
	}
	body = append(body, 0x00) // empty session id
	// ciphers: 0x1301, GREASE 0x1a1a, 0x1302
	body = append(body, 0x00, 0x06, 0x13, 0x01, 0x1a, 0x1a, 0x13, 0x02)
	body = append(body, 0x01, 0x00) // compression
	exts := []byte{}
	// SNI "exampleco": type(2) + datalen(2) + listlen(2) + entry(12).
	sni := []byte{0x00, 0x00, 0x00, 0x0e, 0x00, 0x0c, 0x00, 0x00, 0x09}
	sni = append(sni, []byte("exampleco")...)
	exts = append(exts, sni...)
	// GREASE extension 0x2a2a, empty
	exts = append(exts, 0x2a, 0x2a, 0x00, 0x00)
	// supported_groups: x25519, secp256r1
	exts = append(exts, 0x00, 0x0a, 0x00, 0x06, 0x00, 0x04, 0x00, 0x1d, 0x00, 0x17)
	// ALPN h2
	exts = append(exts, 0x00, 0x10, 0x00, 0x05, 0x00, 0x03, 0x02, 'h', '2')
	body = append(body, byte(len(exts)>>8), byte(len(exts)))
	body = append(body, exts...)
	hs := []byte{0x01, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}
	hs = append(hs, body...)
	rec := []byte{0x16, 0x03, 0x01, byte(len(hs) >> 8), byte(len(hs))}
	rec = append(rec, hs...)
	return rec
}

func TestParseClientHello(t *testing.T) {
	h, err := ParseClientHello(buildHello(t))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if h.LegacyVersion != 771 {
		t.Fatalf("version = %d, want 771", h.LegacyVersion)
	}
	// GREASE cipher must be gone, order preserved for JA3.
	if len(h.Ciphers) != 2 || h.Ciphers[0] != 0x1301 || h.Ciphers[1] != 0x1302 {
		t.Fatalf("ciphers = %x, want [1301 1302]", h.Ciphers)
	}
	if len(h.Extensions) != 3 {
		t.Fatalf("extensions = %x, want 3 (GREASE dropped)", h.Extensions)
	}
	for _, e := range h.Extensions {
		if e == 0x2a2a {
			t.Fatal("GREASE extension survived")
		}
	}
	if len(h.Curves) != 2 || h.ALPN != "h2" || !h.SNIHost || h.SNIIP {
		t.Fatalf("curves/alpn/sni wrong: %+v", h)
	}
}

func TestJA3Shape(t *testing.T) {
	h, err := ParseClientHello(buildHello(t))
	if err != nil {
		t.Fatal(err)
	}
	// 771 | 4865-4866 | 0-10-16 | 29-23 | (no point formats sent)
	want := "771,4865-4866,0-10-16,29-23,"
	if got := h.JA3(); got != want {
		t.Fatalf("JA3 = %q, want %q", got, want)
	}
}

func TestJA4Shape(t *testing.T) {
	h, err := ParseClientHello(buildHello(t))
	if err != nil {
		t.Fatal(err)
	}
	got := h.JA4()
	// t + 03 legacy... no supported_versions ext, so legacy 771 -> "12".
	// d (hostname SNI), 02 ciphers, 03 extensions, h2.
	if len(got) != len("t12d0203h2_")+12+1+12 {
		t.Fatalf("JA4 wrong length: %q", got)
	}
	if got[:10] != "t12d0203h2" {
		t.Fatalf("JA4 header = %q, want t12d0203h2 prefix", got[:10])
	}
	// Deterministic across parses.
	h2, _ := ParseClientHello(buildHello(t))
	if h2.JA4() != got || h2.JA3() != h.JA3() {
		t.Fatal("fingerprints not deterministic")
	}
}

func TestPlaintextPassesThrough(t *testing.T) {
	if _, err := ParseClientHello([]byte("GET /healthz HTTP/1.1\r\n")); err == nil {
		t.Fatal("plaintext must not parse as a hello")
	}
	var nilHello *Hello
	if nilHello.JA3() != "" || nilHello.JA4() != "" {
		t.Fatal("nil hello must fingerprint empty")
	}
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := tls.X509KeyPair(
		pemEncode("CERTIFICATE", der),
		pemEncode("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key)),
	)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestLiveTLSHandshakeFingerprints(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan *Hello, 1)
	go func() {
		c, err := Listener(ln, 2*time.Second, &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}}).Accept()
		if err != nil {
			return
		}
		defer c.Close()
		got <- c.(*fpConn).hello
	}()
	c, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	select {
	case h := <-got:
		if h == nil || h.JA4() == "" || h.JA3() == "" {
			t.Fatalf("live handshake produced no fingerprint: %+v", h)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no hello captured")
	}
}

func TestLivePlaintextUnaffected(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		// Short peek budget: plaintext must flow, not wait out a TLS timeout.
		c, err := Listener(ln, 300*time.Millisecond, nil).Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 4)
		_, _ = c.Read(buf)
		_, _ = c.Write(buf)
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if err := readFull(c, buf, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "ping" {
		t.Fatalf("plaintext round-trip corrupted: %q", buf)
	}
}
