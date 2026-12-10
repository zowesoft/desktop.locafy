//go:build !windows

package credentials

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// service is the store entry's service name, which groups Locafy's secrets in
// the user's keychain or Secret Service collection.
const service = "locafy"

// systemStore keeps secrets in the platform's own store: the login keychain on
// macOS, the Secret Service on Linux. Both are reached through the command the
// platform ships, so the build takes no extra dependency.
type systemStore struct{}

// Default returns the store this platform uses.
func Default() (Store, error) {
	switch runtime.GOOS {
	case "darwin":
		if _, err := exec.LookPath("security"); err != nil {
			return nil, fmt.Errorf("%w: the security command was not found", ErrUnavailable)
		}
	case "linux":
		if _, err := exec.LookPath("secret-tool"); err != nil {
			return nil, fmt.Errorf("%w: secret-tool is not installed", ErrUnavailable)
		}
	default:
		return nil, fmt.Errorf("%w: %s has no keychain this build can reach", ErrUnavailable, runtime.GOOS)
	}
	return systemStore{}, nil
}

// Set replaces the secret stored under name.
func (s systemStore) Set(name string, secret string) error {
	if err := checkName(name); err != nil {
		return err
	}
	if secret == "" {
		return errors.New("the secret is empty")
	}

	switch runtime.GOOS {
	case "darwin":
		// -U replaces an existing entry instead of failing on it.
		cmd := exec.Command("security", "add-generic-password", "-U", "-s", service, "-a", name, "-w", secret)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("store the secret in the keychain: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	case "linux":
		cmd := exec.Command("secret-tool", "store", "--label=Locafy", "service", service, "account", name)
		cmd.Stdin = strings.NewReader(secret)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("store the secret in the Secret Service: %v: %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return ErrUnavailable
}

// Get reads the secret stored under name.
func (s systemStore) Get(name string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("security", "find-generic-password", "-s", service, "-a", name, "-w")
	case "linux":
		cmd = exec.Command("secret-tool", "lookup", "service", service, "account", name)
	default:
		return "", ErrUnavailable
	}

	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &bytes.Buffer{}
	if err := cmd.Run(); err != nil {
		return "", ErrNotFound
	}
	secret := strings.TrimRight(out.String(), "\r\n")
	if secret == "" {
		return "", ErrNotFound
	}
	return secret, nil
}

// Delete removes the secret stored under name. A missing secret is not an
// error, so removing a key twice is safe.
func (s systemStore) Delete(name string) error {
	if err := checkName(name); err != nil {
		return err
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("security", "delete-generic-password", "-s", service, "-a", name)
	case "linux":
		cmd = exec.Command("secret-tool", "clear", "service", service, "account", name)
	default:
		return ErrUnavailable
	}
	// A missing entry makes the command fail; deleting twice is still a success.
	_ = cmd.Run()
	return nil
}
