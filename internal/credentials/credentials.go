// Package credentials keeps secrets in the operating system's own protected
// store instead of the local database. ADR-0027 records the rule: Windows uses
// DPAPI in the current user's scope, macOS the login keychain, and Linux the
// Secret Service. A platform with no usable store reports that instead of
// falling back to a plaintext file.
package credentials

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrNotFound means this machine holds no secret under that name.
	ErrNotFound = errors.New("no secret is stored under that name")
	// ErrUnavailable means this platform has no protected store this build can
	// reach, so the caller must disable the feature that needs a secret.
	ErrUnavailable = errors.New("this machine has no protected store for secrets")
)

// Store is one protected store. Names are stable keys such as "assistant.key.anthropic";
// the store decides how they are protected.
type Store interface {
	Set(name string, secret string) error
	Get(name string) (string, error)
	Delete(name string) error
}

// Unavailable is a store for a machine with no protected store. Every call
// reports that, so the feature that needs a secret can disable itself instead
// of falling back to a plaintext file.
type Unavailable struct{}

func (Unavailable) Set(string, string) error   { return ErrUnavailable }
func (Unavailable) Get(string) (string, error) { return "", ErrUnavailable }
func (Unavailable) Delete(string) error        { return ErrUnavailable }

// AssistantKey names the stored key of one assistant provider.
func AssistantKey(provider string) string {
	return "assistant.key." + provider
}

// checkName refuses a name that cannot be a file or a store entry, so a crafted
// provider id cannot reach outside the secrets folder.
func checkName(name string) error {
	if name == "" {
		return fmt.Errorf("a secret needs a name")
	}
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
		return fmt.Errorf("the secret name %q may not start or end with a dot", name)
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '-', r == '_':
		default:
			return fmt.Errorf("the secret name %q contains an unsupported character", name)
		}
	}
	if len(name) > 120 {
		return fmt.Errorf("the secret name is too long")
	}
	return nil
}
