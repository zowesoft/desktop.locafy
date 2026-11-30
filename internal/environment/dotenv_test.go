package environment

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseEnvFileReadsAssignmentsAndSkipsNoise(t *testing.T) {
	variables := parseEnvFile("# comment\r\n\r\nAPP_ENV=local\r\nexport DB_HOST=\"127.0.0.1\"\r\nQUOTED='a b c'\r\nURL=postgresql://locafy@localhost:5432/app?sslmode=disable\r\nNOT A KEY=value\r\nNO_EQUALS\r\n")

	got := envValues(variables)
	if got["APP_ENV"] != "local" {
		t.Fatalf("APP_ENV = %q, want local", got["APP_ENV"])
	}
	if got["DB_HOST"] != "127.0.0.1" {
		t.Fatalf("DB_HOST = %q, want the unquoted value", got["DB_HOST"])
	}
	if got["QUOTED"] != "a b c" {
		t.Fatalf("QUOTED = %q, want a b c", got["QUOTED"])
	}
	if got["URL"] != "postgresql://locafy@localhost:5432/app?sslmode=disable" {
		t.Fatalf("URL = %q, want the value untouched", got["URL"])
	}
	if _, present := got["NOT A KEY"]; present {
		t.Fatalf("an invalid name was read: %v", got)
	}
	if len(variables) != 4 {
		t.Fatalf("variables = %+v, want four valid assignments", variables)
	}
}

func TestParseEnvFileDoesNotExpandValues(t *testing.T) {
	variables := parseEnvFile("DB_HOST=127.0.0.1\nDATABASE_URL=postgres://$DB_HOST/app\n")

	if got := envValues(variables)["DATABASE_URL"]; got != "postgres://$DB_HOST/app" {
		t.Fatalf("DATABASE_URL = %q, want the dollar text kept", got)
	}
}

func TestFromFilesLetsTheApplicationAndLocalFileWin(t *testing.T) {
	root := t.TempDir()
	application := filepath.Join(root, "api")
	if err := os.MkdirAll(application, 0o755); err != nil {
		t.Fatalf("create application directory: %v", err)
	}
	writeFile(t, filepath.Join(root, ".env"), "APP_ENV=root\nROOT_ONLY=1\n")
	writeFile(t, filepath.Join(root, ".env.local"), "APP_ENV=root-local\n")
	writeFile(t, filepath.Join(application, ".env"), "APP_ENV=app\n")
	writeFile(t, filepath.Join(application, ".env.local"), "APP_ENV=app-local\n")

	variables, err := FromFiles(application, root)
	if err != nil {
		t.Fatalf("read files: %v", err)
	}

	got := envValues(variables)
	if got["APP_ENV"] != "app-local" {
		t.Fatalf("APP_ENV = %q, want the application's .env.local value", got["APP_ENV"])
	}
	if got["ROOT_ONLY"] != "1" {
		t.Fatalf("ROOT_ONLY = %q, want the project root's value kept", got["ROOT_ONLY"])
	}
}

func TestFromFilesReadsTheProjectRootForAnApplicationWithoutFiles(t *testing.T) {
	root := t.TempDir()
	application := filepath.Join(root, "web")
	if err := os.MkdirAll(application, 0o755); err != nil {
		t.Fatalf("create application directory: %v", err)
	}
	writeFile(t, filepath.Join(root, ".env"), "APP_ENV=root\n")

	variables, err := FromFiles(application, root)
	if err != nil {
		t.Fatalf("read files: %v", err)
	}
	if got := envValues(variables)["APP_ENV"]; got != "root" {
		t.Fatalf("APP_ENV = %q, want the project root's value", got)
	}
}

func TestFromFilesWithoutAnyFileReturnsNothing(t *testing.T) {
	variables, err := FromFiles(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("read files: %v", err)
	}
	if len(variables) != 0 {
		t.Fatalf("variables = %+v, want none", variables)
	}
}

func TestStoredVariablesOverrideTheFileLayer(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".env"), "APP_ENV=file\nDB_HOST=127.0.0.1\n")

	files, err := FromFiles(root, root)
	if err != nil {
		t.Fatalf("read files: %v", err)
	}

	env := ApplyFile([]string{"APP_ENV=machine"}, files)
	env = Apply(env, []Variable{{Key: "APP_ENV", Value: "stored", Scope: ScopeProject}}, "")

	if got := envValuesFrom(env)["APP_ENV"]; got != "stored" {
		t.Fatalf("APP_ENV = %q, want the stored value over the file's", got)
	}
	if got := envValuesFrom(env)["DB_HOST"]; got != "127.0.0.1" {
		t.Fatalf("DB_HOST = %q, want the file's value kept", got)
	}
}

func TestResolveMarksTheFileValueAStoredVariableOverrides(t *testing.T) {
	resolved := Resolve(
		[]Variable{{Key: "APP_ENV", Value: "stored", Scope: ScopeProject}},
		[]Variable{{Key: "APP_ENV", Value: "file", Scope: ScopeFile}},
		"",
	)

	if len(resolved) != 1 {
		t.Fatalf("resolved = %+v, want one row", resolved)
	}
	if resolved[0].Value != "stored" || resolved[0].Source != "stored" || resolved[0].Overridden != ScopeFile {
		t.Fatalf("resolved = %+v, want the stored value over the file's", resolved[0])
	}
}

func TestResolveKeepsFileRowsTheApplicationReceives(t *testing.T) {
	resolved := Resolve(nil, []Variable{{Key: "API_URL", Value: "http://localhost:3000", Scope: ScopeFile}}, "a1")

	if len(resolved) != 1 || resolved[0].Scope != ScopeFile || resolved[0].Source != "file" {
		t.Fatalf("resolved = %+v, want the file row", resolved)
	}
}

func writeFile(t *testing.T, path string, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatalf("write %s: %v", filepath.Base(path), err)
	}
}

func envValues(variables []Variable) map[string]string {
	values := make(map[string]string, len(variables))
	for _, variable := range variables {
		values[variable.Key] = variable.Value
	}
	return values
}

func envValuesFrom(env []string) map[string]string {
	values := make(map[string]string, len(env))
	for _, entry := range env {
		if name, value, found := strings.Cut(entry, "="); found {
			values[name] = value
		}
	}
	return values
}
