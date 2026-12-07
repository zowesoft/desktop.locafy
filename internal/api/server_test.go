package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"locafy.dev/desktop/internal/applications"
	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/projects"
	"locafy.dev/desktop/internal/services"
)

type fakeProjects struct {
	list []projects.Project
	err  error
}

func (f fakeProjects) List() ([]projects.Project, error) { return f.list, f.err }

type fakeApplications struct {
	report  *applications.ProjectReport
	err     error
	started string
}

func (f *fakeApplications) List(string) ([]applications.Application, error) { return nil, nil }
func (f *fakeApplications) Start(id string) (applications.Application, error) {
	f.started = id
	return applications.Application{ID: id, Name: "web", Status: "running"}, nil
}
func (f *fakeApplications) Stop(id string) error { f.started = id; return nil }
func (f *fakeApplications) StartProject(string) (*applications.ProjectReport, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.report, nil
}
func (f *fakeApplications) StopProject(string) (*applications.ProjectReport, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.report, nil
}

type fakeServices struct{ started string }

func (f *fakeServices) List(string) ([]services.Instance, error) { return nil, nil }
func (f *fakeServices) Start(id string) (services.Instance, error) {
	f.started = id
	return services.Instance{ID: id, Name: "db", Status: "running"}, nil
}
func (f *fakeServices) Stop(id string) error { f.started = id; return nil }

func testDatabase(t *testing.T) *sql.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "locafy.db"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := db.Migrate(database); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return database
}

func testDeps(t *testing.T) (Dependencies, *fakeApplications, *fakeServices) {
	t.Helper()
	apps := &fakeApplications{report: &applications.ProjectReport{ProjectID: "p1", Started: []string{"web"}}}
	svc := &fakeServices{}
	deps := Dependencies{
		Database:     testDatabase(t),
		Projects:     fakeProjects{list: []projects.Project{{ID: "p1", Name: "Demo", RootPath: "/tmp/demo", Kind: "managed", Status: "stopped"}}},
		Applications: apps,
		Services:     svc,
		StartedAt:    time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
	}
	return deps, apps, svc
}

func request(t *testing.T, handler http.Handler, method string, path string, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	return recorder
}

// Every request needs the token this run published: a local socket is not an
// authorisation (ADR-0022).
func TestEveryRequestNeedsTheToken(t *testing.T) {
	deps, _, _ := testDeps(t)
	handler := Handler(deps, "secret-token")

	for _, token := range []string{"", "wrong"} {
		recorder := request(t, handler, http.MethodGet, "/v1/health", token)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("token %q: status = %d, want 401", token, recorder.Code)
		}
		if recorder.Body.Len() == 0 {
			t.Fatalf("token %q: the refusal carried no explanation", token)
		}
	}

	if recorder := request(t, handler, http.MethodGet, "/v1/health", "secret-token"); recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", recorder.Code)
	}
}

func TestHealthAndProjectsSpeakTheirOwnJSON(t *testing.T) {
	deps, _, _ := testDeps(t)
	handler := Handler(deps, "token")

	recorder := request(t, handler, http.MethodGet, "/v1/health", "token")
	var health struct {
		Status string `json:"status"`
		API    string `json:"api"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if health.Status != "ok" || health.API != Version {
		t.Fatalf("health = %+v, want ok on %s", health, Version)
	}

	recorder = request(t, handler, http.MethodGet, "/v1/projects", "token")
	var list []map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode projects: %v", err)
	}
	if len(list) != 1 || list[0]["rootPath"] != "/tmp/demo" || list[0]["name"] != "Demo" {
		t.Fatalf("projects = %v, want the record's camelCase shape", list)
	}
}

func TestLifecycleRoutesCallThePackages(t *testing.T) {
	deps, apps, svc := testDeps(t)
	handler := Handler(deps, "token")

	recorder := request(t, handler, http.MethodPost, "/v1/projects/p1/start", "token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("start project: status = %d, want 200", recorder.Code)
	}
	var report applications.ProjectReport
	if err := json.Unmarshal(recorder.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(report.Started) != 1 || report.Started[0] != "web" {
		t.Fatalf("report = %+v, want the applications service's report", report)
	}

	if recorder := request(t, handler, http.MethodPost, "/v1/applications/a1/stop", "token"); recorder.Code != http.StatusNoContent {
		t.Fatalf("stop application: status = %d, want 204", recorder.Code)
	}
	if apps.started != "a1" {
		t.Fatalf("applications service saw %q, want a1", apps.started)
	}

	if recorder := request(t, handler, http.MethodPost, "/v1/services/s1/start", "token"); recorder.Code != http.StatusOK {
		t.Fatalf("start service: status = %d, want 200", recorder.Code)
	}
	if svc.started != "s1" {
		t.Fatalf("services service saw %q, want s1", svc.started)
	}
}

func TestAnUnknownProjectIsNotFoundAndARefusalIsAConflict(t *testing.T) {
	deps, apps, _ := testDeps(t)
	handler := Handler(deps, "token")

	if recorder := request(t, handler, http.MethodGet, "/v1/projects/nope", "token"); recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for an unknown project", recorder.Code)
	}

	apps.err = applications.ErrProjectBusy
	recorder := request(t, handler, http.MethodPost, "/v1/projects/p1/start", "token")
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 for a refusal", recorder.Code)
	}
	var body errorBody
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if body.Error.Code != "refused" || body.Error.Message == "" {
		t.Fatalf("refusal = %+v, want a code and a message", body.Error)
	}
}

// The discovery file is how a client finds the engine, so it must carry the
// listener's real port, a fresh token, and vanish with the engine.
func TestStartPublishesAndWithdrawsTheDiscoveryFile(t *testing.T) {
	deps, _, _ := testDeps(t)
	path := filepath.Join(t.TempDir(), "api.json")
	previous := discoveryPath
	discoveryPath = func() (string, error) { return path, nil }
	t.Cleanup(func() { discoveryPath = previous })

	first, err := Start(deps)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	published := first.Discovery()
	if published.Port <= 0 || len(published.Token) < 32 || published.API != Version {
		t.Fatalf("discovery = %+v, want a port, a long token and the version", published)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read discovery: %v", err)
	}
	var onDisk Discovery
	if err := json.Unmarshal(content, &onDisk); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}
	if onDisk.Port != published.Port || onDisk.Token != published.Token {
		t.Fatalf("on disk = %+v, want the published endpoint", onDisk)
	}
	// Windows carries permissions in an ACL, not in the mode bits Go reports,
	// so only the POSIX platforms can prove the 0600 rule from here.
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat discovery: %v", err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("mode = %v, want the token readable by this user only", info.Mode().Perm())
		}
	}

	// A second engine run gets its own token, so a stale process cannot reuse
	// the previous one.
	second, err := Start(deps)
	if err != nil {
		t.Fatalf("start again: %v", err)
	}
	if second.Discovery().Token == published.Token {
		t.Fatal("two runs published the same token")
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the discovery file outlived the engine: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if _, err := ReadDiscovery(); err == nil {
		t.Fatal("reading a withdrawn discovery file succeeded")
	}
}
