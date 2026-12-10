//go:build windows

package credentials

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// entropy ties a blob to Locafy, so another program running as the same user
// cannot decrypt it with a plain DPAPI call and no context.
const entropy = "locafy-credentials-v1"

// FileStore keeps secrets as DPAPI-protected blobs in one folder. DPAPI binds
// each blob to the current Windows user, so a copied file is useless on another
// account or machine.
type FileStore struct {
	dir string
}

// NewFileStore prepares dir and returns a store that writes into it.
func NewFileStore(dir string) (*FileStore, error) {
	if dir == "" {
		return nil, fmt.Errorf("a secret store needs a folder")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create the secrets folder: %w", err)
	}
	return &FileStore{dir: dir}, nil
}

// Default returns the store this platform uses, at the path the engine owns.
func Default() (Store, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return NewFileStore(filepath.Join(root, "Locafy", "secrets"))
}

func (s *FileStore) path(name string) string {
	return filepath.Join(s.dir, name+".bin")
}

// Set replaces the secret stored under name.
func (s *FileStore) Set(name string, secret string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if secret == "" {
		return errors.New("the secret is empty")
	}

	protected, err := protect([]byte(secret))
	if err != nil {
		return fmt.Errorf("protect the secret: %w", err)
	}

	path := s.path(name)
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, protected, 0o600); err != nil {
		return fmt.Errorf("write the secret: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		os.Remove(temporary)
		return fmt.Errorf("store the secret: %w", err)
	}
	return nil
}

// Get reads the secret stored under name.
func (s *FileStore) Get(name string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	protected, err := os.ReadFile(s.path(name))
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read the secret: %w", err)
	}

	secret, err := unprotect(protected)
	if err != nil {
		return "", fmt.Errorf("unprotect the secret: %w", err)
	}
	return string(secret), nil
}

// Delete removes the secret stored under name. A missing secret is not an
// error, so removing a key twice is safe.
func (s *FileStore) Delete(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if err := os.Remove(s.path(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete the secret: %w", err)
	}
	return nil
}

func protect(secret []byte) ([]byte, error) {
	input := windows.DataBlob{Size: uint32(len(secret)), Data: &secret[0]}
	salt := []byte(entropy)
	context := windows.DataBlob{Size: uint32(len(salt)), Data: &salt[0]}
	var output windows.DataBlob

	err := windows.CryptProtectData(&input, nil, &context, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))

	return clone(output.Data, output.Size), nil
}

func unprotect(protected []byte) ([]byte, error) {
	if len(protected) == 0 {
		return nil, errors.New("the stored secret is empty")
	}
	input := windows.DataBlob{Size: uint32(len(protected)), Data: &protected[0]}
	salt := []byte(entropy)
	context := windows.DataBlob{Size: uint32(len(salt)), Data: &salt[0]}
	var output windows.DataBlob

	err := windows.CryptUnprotectData(&input, nil, &context, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	if err != nil {
		if strings.Contains(err.Error(), "data error") || strings.Contains(err.Error(), "unknown") {
			return nil, errors.New("the stored secret cannot be read by this Windows account")
		}
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))

	return clone(output.Data, output.Size), nil
}

func clone(data *byte, size uint32) []byte {
	out := make([]byte, size)
	copy(out, unsafe.Slice(data, size))
	return out
}
