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
	"strings"
	"testing"
	"time"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/applications"
	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/logs"
	"locafy.dev/desktop/internal/network"
	"locafy.dev/desktop/internal/projects"
	"locafy.dev/desktop/internal/scaffold"
	"locafy.dev/desktop/internal/services"
	"locafy.dev/desktop/internal/settings"
)

type fakeProjects struct {
	list         []projects.Project
	err          error
	created      string
	linked       string
	removed      string
	removedFiles string
	removeErr    error
}

func (f *fakeProjects) RemoveAs(_ activity.Actor, id string) error {
	f.removed = id
	return f.removeErr
}

func (f *fakeProjects) RemoveWithFiles(_ activity.Actor, id string) error {
	f.removedFiles = id
	return f.removeErr
}

func (f *fakeProjects) List() ([]projects.Project, error) { return f.list, f.err }
func (f *fakeProjects) CreateAs(_ activity.Actor, name string) (projects.Project, error) {
	f.created = name
	return projects.Project{ID: "p9", Name: name, Kind: projects.KindManaged, RootPath: "/tmp/p9"}, nil
}
func (f *fakeProjects) LinkAs(_ activity.Actor, rootPath string) (projects.Project, error) {
	f.linked = rootPath
	return projects.Project{ID: "p8", Name: "site", Kind: projects.KindLinked, RootPath: rootPath}, nil
}

type fakeApplications struct {
	report      *applications.ProjectReport
	err         error
	started     string
	entered     string
	projected   string
	removed     string
	createInput applications.CreateInput
}

func (f *fakeApplications) List(string) ([]applications.Application, error) { return nil, nil }
func (f *fakeApplications) CreateAs(_ activity.Actor, projectID string, input applications.CreateInput) (applications.Application, error) {
	f.projected = projectID
	f.createInput = input
	return applications.Application{ID: "a9", ProjectID: projectID, Name: input.Name, Directory: input.Directory}, nil
}
func (f *fakeApplications) StartAs(_ activity.Actor, id string) (applications.Application, error) {
	f.started = id
	return applications.Application{ID: id, Name: "web", Status: "running"}, nil
}
func (f *fakeApplications) StopAs(_ activity.Actor, id string) error { f.started = id; return nil }
func (f *fakeApplications) RestartAs(_ activity.Actor, id string) (applications.Application, error) {
	f.entered = id
	return applications.Application{ID: id, Name: "web", Status: "running"}, nil
}
func (f *fakeApplications) StartProjectAs(activity.Actor, string) (*applications.ProjectReport, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.report, nil
}
func (f *fakeApplications) StopProjectAs(activity.Actor, string) (*applications.ProjectReport, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.report, nil
}
func (f *fakeApplications) RestartProjectAs(activity.Actor, string) (*applications.ProjectReport, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.report, nil
}
func (f *fakeApplications) RemoveAs(_ activity.Actor, id string) error {
	f.removed = id
	return nil
}

type fakeServices struct {
	started string
	entered string
}

func (f *fakeServices) List(string) ([]services.Instance, error) { return nil, nil }
func (f *fakeServices) StartAs(_ activity.Actor, id string) (services.Instance, error) {
	f.started = id
	return services.Instance{ID: id, Name: "db", Status: "running"}, nil
}
func (f *fakeServices) StopAs(_ activity.Actor, id string) error { f.started = id; return nil }
func (f *fakeServices) RestartAs(_ activity.Actor, id string) (services.Instance, error) {
	f.entered = id
	return services.Instance{ID: id, Name: "db", Status: "running"}, nil
}

type fakeDomains struct {
	list        []network.Domain
	projected   string
	application string
	hostname    string
	removed     string
	err         error
}

func (f *fakeDomains) List(string) ([]network.Domain, error) { return f.list, nil }
func (f *fakeDomains) AssignAs(_ activity.Actor, projectID string, applicationID string, hostname string) (network.Domain, error) {
	f.projected = projectID
	f.application = applicationID
	f.hostname = hostname
	if f.err != nil {
		return network.Domain{}, f.err
	}
	return network.Domain{ID: "d1", ProjectID: projectID, ApplicationID: applicationID,
		ApplicationName: "web", Directory: "web", Hostname: hostname}, nil
}
func (f *fakeDomains) RemoveHostnameAs(_ activity.Actor, hostname string) error {
	f.removed = hostname
	return f.err
}

type fakeScaffolds struct {
	started          scaffold.Job
	startedProject   scaffold.Job
	startedAt        scaffold.Job
	startedRoot      string
	startedRecipe    string
	startedDirectory string
	startedName      string
	startedOptions   map[string]string
	cancelled        string
	discarded        string
	actor            activity.Actor
	job              scaffold.JobResult
	err              error
}

func (f *fakeScaffolds) Recipes() []scaffold.Recipe {
	return []scaffold.Recipe{{ID: "laravel", Label: "Laravel", Language: "PHP", Framework: "Laravel",
		Options: []scaffold.Option{{Key: "starterKit", Label: "Starter kit", Default: "none",
			Values: []scaffold.OptionValue{{Value: "none", Label: "None"}, {Value: "react", Label: "React"}}}}}}
}

func (f *fakeScaffolds) StartAs(actor activity.Actor, _ string, recipeID string, directory string, options map[string]string, _ map[string]string) (scaffold.Job, error) {
	f.actor = actor
	f.startedRecipe = recipeID
	f.startedDirectory = directory
	f.startedOptions = options
	return f.started, f.err
}

func (f *fakeScaffolds) StartProjectAs(actor activity.Actor, name string, recipeID string, options map[string]string, _ map[string]string) (scaffold.Job, error) {
	f.actor = actor
	f.startedName = name
	f.startedRecipe = recipeID
	f.startedOptions = options
	return f.startedProject, f.err
}

func (f *fakeScaffolds) StartProjectAtAs(actor activity.Actor, _ string, recipeID string, root string, options map[string]string, _ map[string]string) (scaffold.Job, error) {
	f.actor = actor
	f.startedRoot = root
	f.startedRecipe = recipeID
	f.startedOptions = options
	return f.startedAt, f.err
}

func (f *fakeScaffolds) Job(string) (scaffold.JobResult, error) {
	return f.job, f.err
}

func (f *fakeScaffolds) Cancel(jobID string) error {
	f.cancelled = jobID
	return f.err
}

func (f *fakeScaffolds) Discard(jobID string) error {
	f.discarded = jobID
	return f.err
}

type fakeProxy struct {
	status network.ProxyStatus
}

func (f *fakeProxy) ProxyStatus() network.ProxyStatus { return f.status }

type fakeLogs struct {
	filter  logs.Filter
	entries []logs.Entry
}

func (f *fakeLogs) Entries(filter logs.Filter) ([]logs.Entry, error) {
	f.filter = filter
	return f.entries, nil
}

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

// fakes are the packages the handlers call, so a test can see what a route did
// without a database record or a process.
type fakes struct {
	projects *fakeProjects
	apps     *fakeApplications
	services *fakeServices
	domains  *fakeDomains
	scaffold *fakeScaffolds
	proxy    *fakeProxy
	logs     *fakeLogs
}

func testDeps(t *testing.T) (Dependencies, fakes) {
	t.Helper()
	made := fakes{
		projects: &fakeProjects{list: []projects.Project{{ID: "p1", Name: "Demo", RootPath: "/tmp/demo", Kind: "managed", Status: "stopped"}}},
		domains:  &fakeDomains{},
		apps:     &fakeApplications{report: &applications.ProjectReport{ProjectID: "p1", Started: []string{"web"}}},
		services: &fakeServices{},
		scaffold: &fakeScaffolds{
			started:        scaffold.Job{ID: "j1", ProjectID: "p1", RecipeID: "laravel", Directory: "web", TargetPath: "/tmp/demo/web", Status: "running"},
			startedProject: scaffold.Job{ID: "j2", RecipeID: "laravel", TargetPath: "/tmp/work/Demo", Status: "running", CreatedTarget: true},
			startedAt:      scaffold.Job{ID: "j3", RecipeID: "django", TargetPath: "/tmp/work/app", Status: "queued", CreatedTarget: true},
			job:            scaffold.JobResult{Job: scaffold.Job{ID: "j1", RecipeID: "laravel", Status: "succeeded", TargetPath: "/tmp/demo/web"}, Lines: []string{"composer create-project"}},
		},
		proxy: &fakeProxy{status: network.ProxyStatus{Running: true, HTTPAddress: "127.0.0.1:80", HTTPSAddress: "127.0.0.1:443", Routes: 2}},
		logs: &fakeLogs{entries: []logs.Entry{
			{ID: 1, Layer: logs.LayerApplication, SourceID: "a1", Source: "web", Level: logs.LevelInfo, Line: "listening on 3000"},
		}},
	}
	deps := Dependencies{
		Database:     testDatabase(t),
		Projects:     made.projects,
		Applications: made.apps,
		Services:     made.services,
		Domains:      made.domains,
		Scaffolds:    made.scaffold,
		Proxy:        made.proxy,
		Logs:         made.logs,
		StartedAt:    time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
	}
	return deps, made
}

func TestDeleteProjectRemovesTheRecordOrTheFolderWhenAsked(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "secret-token")

	recorder := request(t, handler, http.MethodDelete, "/v1/projects/p1", "secret-token")
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", recorder.Code, recorder.Body.String())
	}
	if made.projects.removed != "p1" {
		t.Fatalf("removed = %q, want the project", made.projects.removed)
	}

	recorder = request(t, handler, http.MethodDelete, "/v1/projects/p1?deleteFiles=true", "secret-token")
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status with files = %d, want 204: %s", recorder.Code, recorder.Body.String())
	}
	if made.projects.removedFiles != "p1" {
		t.Fatalf("removed with files = %q, want the project", made.projects.removedFiles)
	}
}

// The rule reaches the caller: a linked project keeps its folder.
func TestDeleteLinkedProjectIsRefusedWithItsRule(t *testing.T) {
	deps, made := testDeps(t)
	made.projects.removeErr = projects.ErrLinkedKeepsFiles
	handler := Handler(deps, "secret-token")

	recorder := request(t, handler, http.MethodDelete, "/v1/projects/p1?deleteFiles=true", "secret-token")
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409: %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "keeps its folder") {
		t.Fatalf("body = %s, want the rule said in words", recorder.Body.String())
	}
}

func TestDeleteApplicationRemovesTheRecord(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "secret-token")

	recorder := request(t, handler, http.MethodDelete, "/v1/applications/a1", "secret-token")
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204: %s", recorder.Code, recorder.Body.String())
	}
	if made.apps.removed != "a1" {
		t.Fatalf("removed = %q, want the application", made.apps.removed)
	}
}

func TestActivityListsWhatChangedAndWhoChangedIt(t *testing.T) {
	deps, _ := testDeps(t)
	if err := activity.LogAs(deps.Database, activity.ActorAssistant, activity.ScopeProject, "p1", "Project started", "web"); err != nil {
		t.Fatalf("log activity: %v", err)
	}
	handler := Handler(deps, "secret-token")

	recorder := request(t, handler, http.MethodGet, "/v1/activity?limit=5", "secret-token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}
	var entries []map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &entries); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %v, want the one action", entries)
	}
	if entries[0]["action"] != "Project started" || entries[0]["actor"] != "assistant" {
		t.Fatalf("entry = %v, want the action and its actor", entries[0])
	}
	if entries[0]["scopeId"] != "p1" || entries[0]["detail"] != "web" {
		t.Fatalf("entry = %v, want the scope and the detail", entries[0])
	}
}

func request(t *testing.T, handler http.Handler, method string, path string, token string) *httptest.ResponseRecorder {
	t.Helper()
	return requestBody(t, handler, method, path, token, "")
}

// requestBody sends one JSON body, so a write verb is exercised the way a
// client sends it.
func requestBody(t *testing.T, handler http.Handler, method string, path string, token string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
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
	deps, _ := testDeps(t)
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
	deps, _ := testDeps(t)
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
	deps, made := testDeps(t)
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
	if made.apps.started != "a1" {
		t.Fatalf("applications service saw %q, want a1", made.apps.started)
	}

	if recorder := request(t, handler, http.MethodPost, "/v1/services/s1/start", "token"); recorder.Code != http.StatusOK {
		t.Fatalf("start service: status = %d, want 200", recorder.Code)
	}
	if made.services.started != "s1" {
		t.Fatalf("services service saw %q, want s1", made.services.started)
	}
}

func TestAnUnknownProjectIsNotFoundAndARefusalIsAConflict(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "token")

	if recorder := request(t, handler, http.MethodGet, "/v1/projects/nope", "token"); recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for an unknown project", recorder.Code)
	}

	made.apps.err = applications.ErrProjectBusy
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

// A project create and an app add carry their input in the body and answer with
// the record the package made, so a script can read the new id.
func TestCreateProjectAndApplicationCarryTheirBodies(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "token")

	recorder := requestBody(t, handler, http.MethodPost, "/v1/projects", "token", `{"name":"Demo"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("create managed: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if made.projects.created != "Demo" || made.projects.linked != "" {
		t.Fatalf("projects service saw created=%q linked=%q, want a managed create", made.projects.created, made.projects.linked)
	}
	var created map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created project: %v", err)
	}
	if created["id"] != "p9" || created["kind"] != projects.KindManaged {
		t.Fatalf("created = %v, want the record's own id and kind", created)
	}

	recorder = requestBody(t, handler, http.MethodPost, "/v1/projects", "token", `{"path":"/tmp/site"}`)
	if recorder.Code != http.StatusCreated || made.projects.linked != "/tmp/site" {
		t.Fatalf("import: status = %d, linked = %q, want a linked record", recorder.Code, made.projects.linked)
	}

	recorder = requestBody(t, handler, http.MethodPost, "/v1/projects/p1/applications", "token",
		`{"name":"web","directory":"web","startCommand":"npm run dev"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("app add: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if made.apps.projected != "p1" || made.apps.createInput.Directory != "web" || made.apps.createInput.StartCommand != "npm run dev" {
		t.Fatalf("applications service saw %+v for %q, want the body's directory and command", made.apps.createInput, made.apps.projected)
	}
}

// A body the engine cannot accept is the client's mistake, not a refusal it
// decided on, so it reads as a 400 rather than a 409.
func TestABadBodyIsARequestError(t *testing.T) {
	deps, _ := testDeps(t)
	handler := Handler(deps, "token")

	recorder := requestBody(t, handler, http.MethodPost, "/v1/projects", "token", `{"nickname":"Demo"}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an unknown field", recorder.Code)
	}
	var body errorBody
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if body.Error.Code != "invalid_request" || body.Error.Message == "" {
		t.Fatalf("error = %+v, want invalid_request with a message", body.Error)
	}

	if recorder := requestBody(t, handler, http.MethodPost, "/v1/projects", "token", `{"name":"Demo","kind":"shared"}`); recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for an unknown kind", recorder.Code)
	}
}

// Restart is its own route for the three nouns, and logs answer with the log
// store's own entry shape.
func TestRestartAndLogsReachTheirPackages(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "token")

	recorder := request(t, handler, http.MethodPost, "/v1/projects/p1/restart", "token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("restart project: status = %d, want 200", recorder.Code)
	}
	var report applications.ProjectReport
	if err := json.Unmarshal(recorder.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if len(report.Started) != 1 {
		t.Fatalf("report = %+v, want the restart's report", report)
	}

	if recorder := request(t, handler, http.MethodPost, "/v1/applications/a1/restart", "token"); recorder.Code != http.StatusOK || made.apps.entered != "a1" {
		t.Fatalf("restart application: status = %d, entered = %q", recorder.Code, made.apps.entered)
	}
	if recorder := request(t, handler, http.MethodPost, "/v1/services/s1/restart", "token"); recorder.Code != http.StatusOK || made.services.entered != "s1" {
		t.Fatalf("restart service: status = %d, entered = %q", recorder.Code, made.services.entered)
	}

	recorder = request(t, handler, http.MethodGet, "/v1/projects/p1/logs?application=a1&lines=5", "token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("logs: status = %d, want 200", recorder.Code)
	}
	if made.logs.filter.ProjectID != "p1" || made.logs.filter.SourceID != "a1" || made.logs.filter.Limit != 5 {
		t.Fatalf("filter = %+v, want the project, the application and five lines", made.logs.filter)
	}
	var view logsView
	if err := json.Unmarshal(recorder.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode logs: %v", err)
	}
	if view.ProjectID != "p1" || len(view.Entries) != 1 || view.Entries[0].Line != "listening on 3000" || view.Entries[0].Source != "web" {
		t.Fatalf("logs = %+v, want the project and the store's entries", view)
	}
}

// A missing folder is the engine's deliberate refusal, so a script sees 409 and
// the CLI turns it into its own exit code.
func TestARefusedCreateIsAConflict(t *testing.T) {
	deps, _ := testDeps(t)
	deps.Projects = &failingProjects{err: projects.ErrPathMissing}
	handler := Handler(deps, "token")

	recorder := requestBody(t, handler, http.MethodPost, "/v1/projects", "token", `{"path":"/nowhere"}`)
	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 for a missing folder", recorder.Code)
	}
}

// The domain routes carry the application and the hostname, answer 201 with the
// record, and release by hostname rather than by id.
func TestDomainRoutesReachTheNetworkService(t *testing.T) {
	deps, made := testDeps(t)
	made.domains.list = []network.Domain{{ID: "d1", ProjectID: "p1", ApplicationID: "a1",
		ApplicationName: "web", Hostname: "api.demo.test"}}
	handler := Handler(deps, "token")

	recorder := request(t, handler, http.MethodGet, "/v1/projects/p1/domains", "token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("list: status = %d, want 200", recorder.Code)
	}
	var list []domainView
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode domains: %v", err)
	}
	if len(list) != 1 || list[0].Hostname != "api.demo.test" || list[0].ApplicationName != "web" {
		t.Fatalf("domains = %+v, want the record's own shape", list)
	}

	recorder = requestBody(t, handler, http.MethodPost, "/v1/projects/p1/domains", "token",
		`{"applicationId":"a1","hostname":"api.demo.test"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("add: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if made.domains.projected != "p1" || made.domains.application != "a1" || made.domains.hostname != "api.demo.test" {
		t.Fatalf("network service saw %q/%q/%q", made.domains.projected, made.domains.application, made.domains.hostname)
	}
	var created domainView
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode domain: %v", err)
	}
	if created.ID != "d1" || created.ProjectID != "p1" {
		t.Fatalf("created = %+v, want the record's own id and project", created)
	}

	if recorder := request(t, handler, http.MethodDelete, "/v1/domains/api.demo.test", "token"); recorder.Code != http.StatusNoContent {
		t.Fatalf("remove: status = %d, want 204", recorder.Code)
	}
	if made.domains.removed != "api.demo.test" {
		t.Fatalf("removed = %q, want the hostname from the path", made.domains.removed)
	}
}

// A hostname the engine refuses is a conflict, and releasing one that is gone
// is a 404, the same mapping the other records use.
func TestADomainRefusalAndAMissingDomain(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "token")

	made.domains.err = network.ErrHostnameClaimed
	if recorder := requestBody(t, handler, http.MethodPost, "/v1/projects/p1/domains", "token",
		`{"applicationId":"a1","hostname":"api.demo.test"}`); recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 for a claimed hostname", recorder.Code)
	}

	made.domains.err = network.ErrDomainNotFound
	recorder := request(t, handler, http.MethodDelete, "/v1/domains/gone.demo.test", "token")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a domain that is gone", recorder.Code)
	}
}

// A mutation made through this listener is the CLI's, and the activity entry
// must say so: that is what the actor column exists for.
func TestAMutationThroughTheAPIIsRecordedAsTheCLI(t *testing.T) {
	database := testDatabase(t)
	if err := settings.SetString(database, projects.WorkspaceRootKey, t.TempDir()); err != nil {
		t.Fatalf("set workspace: %v", err)
	}
	deps := Dependencies{
		Database:     database,
		Projects:     projects.NewService(database),
		Applications: &fakeApplications{},
		Services:     &fakeServices{},
		Domains:      &fakeDomains{},
		Scaffolds:    &fakeScaffolds{},
		Proxy:        &fakeProxy{},
		Logs:         &fakeLogs{},
		StartedAt:    time.Now(),
	}
	handler := Handler(deps, "token")

	recorder := requestBody(t, handler, http.MethodPost, "/v1/projects", "token", `{"name":"CLI Demo"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("create: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}

	var actor, action string
	if err := database.QueryRow(`SELECT actor, action FROM activity_logs ORDER BY rowid DESC LIMIT 1`).Scan(&actor, &action); err != nil {
		t.Fatalf("read the activity entry: %v", err)
	}
	if actor != string(activity.ActorCLI) || action != "Project created" {
		t.Fatalf("entry = %q by %q, want Project created by cli", action, actor)
	}
}

// Cancel answers with the job in its new state; discard answers 204, and both
// use the same 404 and 409 mapping as the other verbs.
func TestScaffoldCancelAndDiscard(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "token")

	recorder := request(t, handler, http.MethodPost, "/v1/scaffolds/j1/cancel", "token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("cancel: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if made.scaffold.cancelled != "j1" {
		t.Fatalf("cancelled = %q, want j1", made.scaffold.cancelled)
	}
	var job scaffoldView
	if err := json.Unmarshal(recorder.Body.Bytes(), &job); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	if job.Status != "succeeded" {
		t.Fatalf("job = %+v, want the job's own state", job)
	}

	recorder = request(t, handler, http.MethodPost, "/v1/scaffolds/j1/discard", "token")
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("discard: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if made.scaffold.discarded != "j1" {
		t.Fatalf("discarded = %q, want j1", made.scaffold.discarded)
	}

	made.scaffold.err = scaffold.ErrJobNotFound
	if recorder := request(t, handler, http.MethodPost, "/v1/scaffolds/gone/cancel", "token"); recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for a job this run does not hold", recorder.Code)
	}
	if recorder := request(t, handler, http.MethodPost, "/v1/scaffolds/gone/discard", "token"); recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}

	made.scaffold.err = scaffold.ErrNothingToDiscard
	if recorder := request(t, handler, http.MethodPost, "/v1/scaffolds/j1/discard", "token"); recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 for a folder Locafy did not create", recorder.Code)
	}
}

// The health route also answers whether local domains are being served, so one
// status call tells a script all it needs.
func TestHealthReportsTheProxy(t *testing.T) {
	deps, _ := testDeps(t)
	handler := Handler(deps, "token")

	recorder := request(t, handler, http.MethodGet, "/v1/health", "token")
	var health struct {
		Proxy struct {
			Running      bool   `json:"running"`
			HTTPAddress  string `json:"httpAddress"`
			HTTPSAddress string `json:"httpsAddress"`
			Routes       int    `json:"routes"`
		} `json:"proxy"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health: %v", err)
	}
	if !health.Proxy.Running || health.Proxy.HTTPAddress != "127.0.0.1:80" || health.Proxy.Routes != 2 {
		t.Fatalf("proxy = %+v, want the running proxy's own state", health.Proxy)
	}
}

func TestScaffoldRoutesListRunAndReport(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "token")

	recorder := request(t, handler, http.MethodGet, "/v1/scaffolds/recipes", "token")
	if recorder.Code != http.StatusOK {
		t.Fatalf("recipes: status = %d", recorder.Code)
	}
	var recipes []recipeView
	if err := json.Unmarshal(recorder.Body.Bytes(), &recipes); err != nil {
		t.Fatalf("decode recipes: %v", err)
	}
	if len(recipes) != 1 || recipes[0].ID != "laravel" || len(recipes[0].Options) != 1 || recipes[0].Options[0].Key != "starterKit" {
		t.Fatalf("recipes = %+v, want the catalogue with its options", recipes)
	}

	recorder = requestBody(t, handler, http.MethodPost, "/v1/projects/p1/scaffolds", "token",
		`{"recipe":"laravel","directory":"web","options":{"starterKit":"react"}}`)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("start: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if made.scaffold.startedRecipe != "laravel" || made.scaffold.startedDirectory != "web" || made.scaffold.startedOptions["starterKit"] != "react" {
		t.Fatalf("scaffold service saw %q in %q with %v", made.scaffold.startedRecipe, made.scaffold.startedDirectory, made.scaffold.startedOptions)
	}
	if made.scaffold.actor != activity.ActorCLI {
		t.Fatalf("actor = %q, want cli", made.scaffold.actor)
	}
	var job scaffoldView
	if err := json.Unmarshal(recorder.Body.Bytes(), &job); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	if job.ID != "j1" || job.Status != "running" || job.TargetPath != "/tmp/demo/web" {
		t.Fatalf("job = %+v, want the run's own id, status and target", job)
	}

	recorder = requestBody(t, handler, http.MethodPost, "/v1/scaffolds", "token", `{"recipe":"laravel","name":"Demo"}`)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("new project: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if made.scaffold.startedName != "Demo" {
		t.Fatalf("name = %q, want the body's own name", made.scaffold.startedName)
	}

	// A path scaffolds into that folder and takes the folder's name unless one
	// is given.
	recorder = requestBody(t, handler, http.MethodPost, "/v1/scaffolds", "token", `{"recipe":"django","path":"/tmp/work/app"}`)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("path: status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	if made.scaffold.startedRoot != "/tmp/work/app" {
		t.Fatalf("root = %q, want the body's path", made.scaffold.startedRoot)
	}
	if made.scaffold.actor != activity.ActorCLI {
		t.Fatalf("actor = %q, want cli", made.scaffold.actor)
	}

	recorder = request(t, handler, http.MethodGet, "/v1/scaffolds/j1", "token")
	var result scaffoldView
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	if result.Status != "succeeded" || len(result.Lines) != 1 {
		t.Fatalf("job = %+v, want the captured output", result)
	}

	made.scaffold.err = scaffold.ErrRecipeNotFound
	if recorder := requestBody(t, handler, http.MethodPost, "/v1/scaffolds", "token", `{"recipe":"nope","name":"Demo"}`); recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for an unknown recipe", recorder.Code)
	}
	made.scaffold.err = scaffold.ErrToolMissing
	if recorder := requestBody(t, handler, http.MethodPost, "/v1/projects/p1/scaffolds", "token", `{"recipe":"laravel","directory":"web"}`); recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 for a missing tool", recorder.Code)
	}
}

// One engine serves both clients: the header names who asked, so an MCP call
// does not look like the CLI's work.
func TestTheActorHeaderNamesTheCallerOfOneRequest(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "token")

	send := func(actor string, name string) {
		req := httptest.NewRequest(http.MethodPost, "/v1/projects", strings.NewReader(`{"name":"`+name+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer token")
		if actor != "" {
			req.Header.Set("X-Locafy-Actor", actor)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusCreated {
			t.Fatalf("create as %q: status = %d, body = %s", actor, recorder.Code, recorder.Body.String())
		}
	}

	// The project fake does not take an actor; the scaffold fake does, so the
	// header is checked where a mutation names its caller.
	req := httptest.NewRequest(http.MethodPost, "/v1/scaffolds", strings.NewReader(`{"recipe":"laravel","name":"Demo"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer token")
	req.Header.Set("X-Locafy-Actor", "mcp")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)
	if made.scaffold.actor != activity.ActorMCP {
		t.Fatalf("actor = %q, want mcp from the header", made.scaffold.actor)
	}

	send("", "No Header")
	send("someone", "Unknown Header")
	send("mcp", "MCP Header")
}

// Only the two clients that reach the engine through this socket may name
// themselves. A claim of `user` or `cli` is ignored, so a script cannot hide
// its work behind the window or pass itself off as the CLI.
func TestOnlyMCPAndAssistantMayNameThemselves(t *testing.T) {
	deps, made := testDeps(t)
	handler := Handler(deps, "token")

	actorFor := func(header string) activity.Actor {
		req := httptest.NewRequest(http.MethodPost, "/v1/scaffolds", strings.NewReader(`{"recipe":"laravel","name":"Demo"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer token")
		if header != "" {
			req.Header.Set("X-Locafy-Actor", header)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusAccepted {
			t.Fatalf("header %q: status = %d, body = %s", header, recorder.Code, recorder.Body.String())
		}
		return made.scaffold.actor
	}

	for header, want := range map[string]activity.Actor{
		"mcp":       activity.ActorMCP,
		"assistant": activity.ActorAssistant,
	} {
		if got := actorFor(header); got != want {
			t.Fatalf("header %q gave actor %q, want %q", header, got, want)
		}
	}

	// The listener's own actor is cli, so a rejected header leaves the entry
	// with the listener rather than with the claim.
	for _, header := range []string{"user", "cli", "someone", ""} {
		if got := actorFor(header); got != activity.ActorCLI {
			t.Fatalf("header %q gave actor %q, want the listener's cli", header, got)
		}
	}
}

type failingProjects struct{ err error }

func (f *failingProjects) List() ([]projects.Project, error) { return nil, nil }
func (f *failingProjects) CreateAs(activity.Actor, string) (projects.Project, error) {
	return projects.Project{}, f.err
}
func (f *failingProjects) LinkAs(activity.Actor, string) (projects.Project, error) {
	return projects.Project{}, f.err
}
func (f *failingProjects) RemoveAs(activity.Actor, string) error { return f.err }
func (f *failingProjects) RemoveWithFiles(activity.Actor, string) error {
	return f.err
}

// The discovery file is how a client finds the engine, so it must carry the
// listener's real port, a fresh token, and vanish with the engine.
func TestStartPublishesAndWithdrawsTheDiscoveryFile(t *testing.T) {
	deps, _ := testDeps(t)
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
