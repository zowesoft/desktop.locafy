package environment

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ScopeFile marks a value that came from a project's own .env files rather
// than from a stored row. A file value is shown, never edited, in the tab.
const ScopeFile = "file"

// EnvFiles are the files read from a directory, later ones winning.
var EnvFiles = []string{".env", ".env.local"}

// FromFiles reads the project root's .env files and then the application
// directory's, so an application's values win over the project's and
// .env.local wins over .env. A missing file is normal and returns nothing.
func FromFiles(applicationDir string, projectRoot string) ([]Variable, error) {
	directories := []string{projectRoot}
	if !samePath(applicationDir, projectRoot) && strings.TrimSpace(applicationDir) != "" {
		directories = append(directories, applicationDir)
	}

	var merged []Variable
	for _, directory := range directories {
		for _, name := range EnvFiles {
			variables, err := readEnvFile(filepath.Join(directory, name))
			if err != nil {
				return nil, err
			}
			merged = mergeNames(merged, variables)
		}
	}
	return merged, nil
}

// ApplyFile adds the file layer to env. It runs before the stored variables, so
// a value set in Locafy still beats one someone left in a file.
func ApplyFile(env []string, variables []Variable) []string {
	for _, variable := range variables {
		env = assign(env, variable.Key, variable.Value)
	}
	return env
}

func readEnvFile(path string) ([]Variable, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return parseEnvFile(string(data)), nil
}

// parseEnvFile reads the KEY=VALUE subset of a .env file: one assignment per
// line, an optional `export` prefix, '#' comments, and single or double quotes
// around a value. Nothing is expanded or interpreted, matching the rule that a
// stored value keeps exactly the characters an operator typed. A line that is
// not a valid assignment is skipped rather than failing the start.
func parseEnvFile(contents string) []Variable {
	var variables []Variable
	for _, line := range strings.Split(contents, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		if !keyPattern.MatchString(key) || len(key) > 128 {
			continue
		}
		value = unquote(strings.TrimSpace(value))
		if strings.ContainsRune(value, 0) || len(value) > 8192 {
			continue
		}
		variables = mergeNames(variables, []Variable{{Key: key, Value: value, Scope: ScopeFile}})
	}
	return variables
}

// unquote removes one matching pair of surrounding quotes without touching
// anything inside them.
func unquote(value string) string {
	if len(value) < 2 {
		return value
	}
	first, last := value[0], value[len(value)-1]
	if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
		return value[1 : len(value)-1]
	}
	return value
}

// mergeNames folds variables into a list, a later value of the same name
// keeping its earlier position.
func mergeNames(into []Variable, variables []Variable) []Variable {
	for _, variable := range variables {
		replaced := false
		for index := range into {
			if sameName(into[index].Key, variable.Key) {
				into[index] = variable
				replaced = true
				break
			}
		}
		if !replaced {
			into = append(into, variable)
		}
	}
	return into
}

func samePath(a string, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	left, errLeft := filepath.Abs(a)
	right, errRight := filepath.Abs(b)
	if errLeft != nil || errRight != nil {
		return a == b
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}
