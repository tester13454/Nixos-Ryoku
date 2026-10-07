package config

import (
	"os"
	"path/filepath"
	"testing"
)

// The pepper normally arrives as a file so it is not in the process environment.
// If the file is not read the store opens with an empty key, and every subject
// becomes a guessable value -- so this path needs a test of its own.
func TestSecretFromPrefersTheFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pepper")
	if err := os.WriteFile(path, []byte("  file-pepper\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRET_FILE", path)
	t.Setenv("SECRET_LITERAL", "env-pepper")

	if got := secretFrom("SECRET_FILE", "SECRET_LITERAL"); got != "file-pepper" {
		t.Fatalf("got %q, want %q (the file must win)", got, "file-pepper")
	}
}

func TestSecretFromFallsBackToTheVariable(t *testing.T) {
	t.Setenv("SECRET_FILE", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("SECRET_LITERAL", "env-pepper")
	if got := secretFrom("SECRET_FILE", "SECRET_LITERAL"); got != "env-pepper" {
		t.Fatalf("got %q, want the literal", got)
	}
}

// An unreadable file must not fall back to something weaker, and must not panic.
func TestSecretFromUnreadableFile(t *testing.T) {
	t.Setenv("SECRET_FILE", filepath.Join(t.TempDir(), "no-such-file"))
	if got := secretFrom("SECRET_FILE", "SECRET_LITERAL"); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}

// Trailing newlines are what `od`/`tr` leave behind and would silently become
// part of the key.
func TestSecretFromTrimsWhitespace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pepper")
	if err := os.WriteFile(path, []byte("\n\tsecret \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRET_FILE", path)
	if got := secretFrom("SECRET_FILE", "SECRET_LITERAL"); got != "secret" {
		t.Fatalf("got %q, want %q", got, "secret")
	}
}
