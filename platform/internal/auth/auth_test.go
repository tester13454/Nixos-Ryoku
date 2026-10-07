package auth

import "testing"

func TestPasswordHashRoundTrip(t *testing.T) {
	hash, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if !VerifyPassword("correct horse battery staple", hash) {
		t.Fatal("correct password rejected")
	}
	if VerifyPassword("wrong password", hash) {
		t.Fatal("wrong password accepted")
	}
}

func TestPasswordHashIsSalted(t *testing.T) {
	a, _ := HashPassword("same-password")
	b, _ := HashPassword("same-password")
	if a == b {
		t.Fatal("identical passwords produced identical hashes (no salt)")
	}
}

func TestVerifyPasswordRejectsMalformed(t *testing.T) {
	for _, bad := range []string{"", "nonsense", "pbkdf2$abc$x$y", "pbkdf2$1000$!!!$!!!"} {
		if VerifyPassword("anything", bad) {
			t.Fatalf("malformed hash %q accepted", bad)
		}
	}
}

func TestTokenIsRandomAndHashed(t *testing.T) {
	m := NewManager([]byte("secret"), 3600e9)
	t1, err := m.Issue()
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	t2, _ := m.Issue()
	if t1.Value == t2.Value {
		t.Fatal("tokens repeated")
	}
	// The stored hash must not equal the bearer value.
	if t1.Hash == t1.Value {
		t.Fatal("token stored unhashed")
	}
	if m.Hash(t1.Value) != t1.Hash {
		t.Fatal("Hash() does not match issued token hash")
	}
}

func TestHMACVerify(t *testing.T) {
	m := NewManager([]byte("secret"), 3600e9)
	sig := m.Sign("payload")
	if !m.VerifyHMAC("payload", sig) {
		t.Fatal("valid signature rejected")
	}
	if m.VerifyHMAC("payload", sig+"x") {
		t.Fatal("tampered signature accepted")
	}
	if m.VerifyHMAC("other", sig) {
		t.Fatal("signature accepted for wrong payload")
	}
}
