//go:build windows

package credentials

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileStoreKeepsTheSecretOutOfTheFile(t *testing.T) {
	store, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	name := AssistantKey("anthropic")
	const secret = "sk-ant-test-0123456789"
	if err := store.Set(name, secret); err != nil {
		t.Fatalf("set: %v", err)
	}

	read, err := store.Get(name)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if read != secret {
		t.Fatalf("get = %q, want the stored secret", read)
	}

	raw, err := os.ReadFile(filepath.Join(store.dir, name+".bin"))
	if err != nil {
		t.Fatalf("read the stored blob: %v", err)
	}
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "sk-ant") {
		t.Fatal("the secret is readable in the stored file")
	}

	if err := store.Delete(name); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := store.Get(name); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete = %v, want ErrNotFound", err)
	}
	if err := store.Delete(name); err != nil {
		t.Fatalf("delete twice = %v, want it to stay safe", err)
	}
}

func TestFileStoreRefusesATamperedBlob(t *testing.T) {
	store, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	name := AssistantKey("openai")
	if err := store.Set(name, "sk-test"); err != nil {
		t.Fatalf("set: %v", err)
	}

	path := filepath.Join(store.dir, name+".bin")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	raw[len(raw)-1] ^= 0xff
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if _, err := store.Get(name); err == nil {
		t.Fatal("get on a tampered blob = nil, want a refusal")
	}
}

func TestFileStoreRefusesAnEmptySecret(t *testing.T) {
	store, err := NewFileStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if err := store.Set(AssistantKey("google"), ""); err == nil {
		t.Fatal("set with an empty secret = nil, want a refusal")
	}
}
