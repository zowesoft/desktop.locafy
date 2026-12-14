package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/applications"
	"locafy.dev/desktop/internal/logs"
	"locafy.dev/desktop/internal/network"
	"locafy.dev/desktop/internal/projects"
	"locafy.dev/desktop/internal/scaffold"
	"locafy.dev/desktop/internal/services"
)

// handlers answers /v1. Each handler asks the package that owns the rule, so
// the API never re-implements a lifecycle decision.
type handlers struct {
	deps Dependencies
}

// projectView is the API's shape for a project, independent of the record's Go
// field names: the contract is the JSON, not the struct.
type projectView struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	RootPath       string `json:"rootPath"`
	Kind           string `json:"kind"`
	Status         string `json:"status"`
	LifecycleState string `json:"lifecycleState"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

type applicationView struct {
	ID           string `json:"id"`
	ProjectID    string `json:"projectId"`
	Name         string `json:"name"`
	Directory    string `json:"directory"`
	Language     string `json:"language"`
	Framework    string `json:"framework"`
	StartCommand string `json:"startCommand"`
	Status       string `json:"status"`
	Error        string `json:"error"`
	Port         *int   `json:"port"`
	Health       string `json:"health"`
	HealthDetail string `json:"healthDetail"`
}

type domainView struct {
	ID              string `json:"id"`
	ProjectID       string `json:"projectId"`
	ApplicationID   string `json:"applicationId"`
	ApplicationName string `json:"applicationName"`
	Directory       string `json:"directory"`
	Hostname        string `json:"hostname"`
	Port            *int   `json:"port"`
	CreatedAt       string `json:"createdAt"`
}

func viewDomain(domain network.Domain) domainView {
	return domainView{
		ID:              domain.ID,
		ProjectID:       domain.ProjectID,
		ApplicationID:   domain.ApplicationID,
		ApplicationName: domain.ApplicationName,
		Directory:       domain.Directory,
		Hostname:        domain.Hostname,
		Port:            domain.Port,
		CreatedAt:       domain.CreatedAt,
	}
}

type serviceView struct {
	ID            string `json:"id"`
	ProjectID     string `json:"projectId"`
	Name          string `json:"name"`
	Engine        string `json:"engine"`
	Version       string `json:"version"`
	Port          int    `json:"port"`
	HTTPPort      int    `json:"httpPort"`
	Status        string `json:"status"`
	Error         string `json:"error"`
	Health        string `json:"health"`
	HealthDetail  string `json:"healthDetail"`
	DataDirectory string `json:"dataDirectory"`
}

func viewProject(project projects.Project) projectView {
	return projectView{
		ID:             project.ID,
		Name:           project.Name,
		RootPath:       project.RootPath,
		Kind:           project.Kind,
		Status:         project.Status,
		LifecycleState: project.LifecycleState,
		CreatedAt:      project.CreatedAt,
		UpdatedAt:      project.UpdatedAt,
	}
}

func viewApplication(application applications.Application) applicationView {
	return applicationView{
		ID:           application.ID,
		ProjectID:    application.ProjectID,
		Name:         application.Name,
		Directory:    application.Directory,
		Language:     application.Language,
		Framework:    application.Framework,
		StartCommand: application.StartCommand,
		Status:       application.Status,
		Error:        application.Error,
		Port:         application.Port,
		Health:       application.Health,
		HealthDetail: application.HealthDetail,
	}
}

func viewService(instance services.Instance) serviceView {
	return serviceView{
		ID:            instance.ID,
		ProjectID:     instance.ProjectID,
		Name:          instance.Name,
		Engine:        instance.Engine,
		Version:       instance.Version,
		Port:          instance.Port,
		HTTPPort:      instance.HTTPPort,
		Status:        instance.Status,
		Error:         instance.Error,
		Health:        instance.Health,
		HealthDetail:  instance.HealthDetail,
		DataDirectory: instance.DataDirectory,
	}
}

// projectInput is the body of a project create or import. Kind says who owns
// the directory: managed creates one inside the workspace, linked registers an
// existing folder. A body without a kind is linked when it names a path.
type projectInput struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"`
}

// recipeView is one framework recipe a script can run: what it makes, and the
// options it offers.
type recipeView struct {
	ID          string       `json:"id"`
	Label       string       `json:"label"`
	Language    string       `json:"language"`
	Framework   string       `json:"framework"`
	Description string       `json:"description"`
	Options     []optionView `json:"options"`
}

type optionView struct {
	Key     string   `json:"key"`
	Label   string   `json:"label"`
	Default string   `json:"default"`
	Values  []string `json:"values"`
}

// scaffoldView is a scaffold run: what it will do and how it ended. Commands
// are the exact argv it runs, so a script can show the operator before it runs.
type scaffoldView struct {
	ID            string   `json:"id"`
	ProjectID     string   `json:"projectId"`
	RecipeID      string   `json:"recipeId"`
	Directory     string   `json:"directory"`
	TargetPath    string   `json:"targetPath"`
	Status        string   `json:"status"`
	Error         string   `json:"error"`
	Commands      []string `json:"commands"`
	CreatedTarget bool     `json:"createdTarget"`
	CreatedAt     string   `json:"createdAt"`
	UpdatedAt     string   `json:"updatedAt"`
	// Lines is the output captured so far, newest last.
	Lines []string `json:"lines"`
}

// scaffoldInput is the body of a scaffold run. A project id on the route means
// an application inside that project; the same body on /v1/scaffolds means a
// new managed project named by Name.
type scaffoldInput struct {
	Recipe    string `json:"recipe"`
	Directory string `json:"directory"`
	Name      string `json:"name"`
	// Path is the folder a new project is scaffolded into. It is the
	// `scaffold <recipe> --dir <path>` form; without it the project goes into
	// the workspace under Name.
	Path    string            `json:"path"`
	Options map[string]string `json:"options"`
	Tools   map[string]string `json:"tools"`
}

func viewRecipe(recipe scaffold.Recipe) recipeView {
	view := recipeView{
		ID:          recipe.ID,
		Label:       recipe.Label,
		Language:    recipe.Language,
		Framework:   recipe.Framework,
		Description: recipe.Description,
	}
	for _, option := range recipe.Options {
		values := make([]string, 0, len(option.Values))
		for _, value := range option.Values {
			values = append(values, value.Value)
		}
		view.Options = append(view.Options, optionView{Key: option.Key, Label: option.Label, Default: option.Default, Values: values})
	}
	return view
}

func viewScaffold(result scaffold.JobResult) scaffoldView {
	job := result.Job
	return scaffoldView{
		ID:            job.ID,
		ProjectID:     job.ProjectID,
		RecipeID:      job.RecipeID,
		Directory:     job.Directory,
		TargetPath:    job.TargetPath,
		Status:        job.Status,
		Error:         job.Error,
		Commands:      job.Commands,
		CreatedTarget: job.CreatedTarget,
		CreatedAt:     job.CreatedAt,
		UpdatedAt:     job.UpdatedAt,
		Lines:         result.Lines,
	}
}

// domainInput is the body of a domain add: the application to route to and the
// hostname to answer on.
type domainInput struct {
	ApplicationID string `json:"applicationId"`
	Hostname      string `json:"hostname"`
}

// applicationInput is the body of an application add: the same fields the
// window's hand-added record carries, and nothing executable.
type applicationInput struct {
	Name         string `json:"name"`
	Directory    string `json:"directory"`
	Language     string `json:"language"`
	Framework    string `json:"framework"`
	StartCommand string `json:"startCommand"`
	StopCommand  string `json:"stopCommand"`
}

// logsView is one project's recent output, oldest line first. Entries keep the
// log store's own shape, so the CLI, the Logs screen and a script read the same
// fields.
type logsView struct {
	ProjectID string       `json:"projectId"`
	Entries   []logs.Entry `json:"entries"`
}

// actor names who asked for this request: the header when it named a known
// client, and the listener's default otherwise.
func (h *handlers) actor(r *http.Request) activity.Actor {
	if named, ok := r.Context().Value(actorContextKey{}).(activity.Actor); ok {
		return named
	}
	return h.deps.Actor
}

func (h *handlers) health(w http.ResponseWriter, _ *http.Request) {
	body := map[string]any{
		"status":    "ok",
		"api":       Version,
		"startedAt": h.deps.StartedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
	// The proxy is reported here rather than behind another route: a script
	// that asks whether the engine is up also wants to know whether local
	// domains are being served.
	if h.deps.Proxy != nil {
		body["proxy"] = h.deps.Proxy.ProxyStatus()
	}
	writeJSON(w, http.StatusOK, body)
}

// listActivity returns recent engine actions, newest first. It is the same feed
// the window shows, so a client can read what changed and who changed it.
func (h *handlers) listActivity(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if value := r.URL.Query().Get("limit"); value != "" {
		if parsed, err := strconv.Atoi(value); err == nil && parsed > 0 {
			limit = min(parsed, 200)
		}
	}

	entries, err := activity.Recent(h.deps.Database, limit)
	if err != nil {
		h.failed(w, err)
		return
	}
	views := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		views = append(views, map[string]any{
			"id":        entry.ID,
			"scope":     string(entry.Scope),
			"scopeId":   entry.ScopeID,
			"action":    entry.Action,
			"detail":    entry.Detail,
			"actor":     string(entry.Actor),
			"createdAt": entry.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, views)
}

func (h *handlers) listProjects(w http.ResponseWriter, _ *http.Request) {
	list, err := h.deps.Projects.List()
	if err != nil {
		h.failed(w, err)
		return
	}
	views := make([]projectView, 0, len(list))
	for _, project := range list {
		views = append(views, viewProject(project))
	}
	writeJSON(w, http.StatusOK, views)
}

// createProject makes a managed project or imports an existing folder, the
// same two calls the New project dialog makes.
func (h *handlers) createProject(w http.ResponseWriter, r *http.Request) {
	var input projectInput
	if err := decodeBody(r, &input); err != nil {
		h.invalid(w, err)
		return
	}

	kind := strings.TrimSpace(input.Kind)
	if kind == "" {
		kind = projects.KindManaged
		if strings.TrimSpace(input.Path) != "" {
			kind = projects.KindLinked
		}
	}

	var project projects.Project
	var err error
	switch kind {
	case projects.KindManaged:
		project, err = h.deps.Projects.CreateAs(h.actor(r), input.Name)
	case projects.KindLinked:
		project, err = h.deps.Projects.LinkAs(h.actor(r), input.Path)
	default:
		h.invalid(w, errors.New("kind must be managed or linked"))
		return
	}
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, viewProject(project))
}

// deleteProject removes a project’s Locafy record. The files are kept unless
// the caller asks for them with deleteFiles=true, and a linked project keeps its
// folder even then: only a managed folder inside the workspace can go.
func (h *handlers) deleteProject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	value := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("deleteFiles")))
	removeFiles := value == "true" || value == "1"

	var err error
	if removeFiles {
		err = h.deps.Projects.RemoveWithFiles(h.actor(r), id)
	} else {
		err = h.deps.Projects.RemoveAs(h.actor(r), id)
	}
	if err != nil {
		h.failed(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteApplication stops an application and removes its record. Its files stay
// on disk.
func (h *handlers) deleteApplication(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Applications.RemoveAs(h.actor(r), r.PathValue("id")); err != nil {
		h.failed(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) getProject(w http.ResponseWriter, r *http.Request) {
	project, err := projects.Get(h.deps.Database, r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewProject(project))
}

// startProject brings a project's services up and then its applications, the
// same call the window's Start button makes.
func (h *handlers) startProject(w http.ResponseWriter, r *http.Request) {
	report, err := h.deps.Applications.StartProjectAs(h.actor(r), r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (h *handlers) stopProject(w http.ResponseWriter, r *http.Request) {
	report, err := h.deps.Applications.StopProjectAs(h.actor(r), r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (h *handlers) restartProject(w http.ResponseWriter, r *http.Request) {
	report, err := h.deps.Applications.RestartProjectAs(h.actor(r), r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// listLogs returns the recent output of a project, newest line last. An
// application query narrows it to one application of that project.
func (h *handlers) listLogs(w http.ResponseWriter, r *http.Request) {
	filter := logs.Filter{
		ProjectID: r.PathValue("id"),
		SourceID:  r.URL.Query().Get("application"),
		Limit:     logLimit(r.URL.Query().Get("lines")),
	}
	entries, err := h.deps.Logs.Entries(filter)
	if err != nil {
		h.failed(w, err)
		return
	}
	if entries == nil {
		entries = []logs.Entry{}
	}
	writeJSON(w, http.StatusOK, logsView{ProjectID: filter.ProjectID, Entries: entries})
}

// logLimit reads the requested line count, keeping the store's own cap in
// reach. An unreadable value is the default rather than an error: a log line
// is more useful than a refused request.
func logLimit(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func (h *handlers) listApplications(w http.ResponseWriter, r *http.Request) {
	list, err := h.deps.Applications.List(r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	views := make([]applicationView, 0, len(list))
	for _, application := range list {
		views = append(views, viewApplication(application))
	}
	writeJSON(w, http.StatusOK, views)
}

// createApplication records an application in a project. The directory must
// exist inside the project, and the command is stored, never run.
func (h *handlers) createApplication(w http.ResponseWriter, r *http.Request) {
	var input applicationInput
	if err := decodeBody(r, &input); err != nil {
		h.invalid(w, err)
		return
	}
	application, err := h.deps.Applications.CreateAs(h.actor(r), r.PathValue("id"), applications.CreateInput{
		Name:         input.Name,
		Directory:    input.Directory,
		Language:     input.Language,
		Framework:    input.Framework,
		StartCommand: input.StartCommand,
		StopCommand:  input.StopCommand,
	})
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, viewApplication(application))
}

func (h *handlers) listDomains(w http.ResponseWriter, r *http.Request) {
	list, err := h.deps.Domains.List(r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	views := make([]domainView, 0, len(list))
	for _, domain := range list {
		views = append(views, viewDomain(domain))
	}
	writeJSON(w, http.StatusOK, views)
}

// createDomain routes a project's hostname to one of its applications, the
// same call the Domains tab makes.
func (h *handlers) createDomain(w http.ResponseWriter, r *http.Request) {
	var input domainInput
	if err := decodeBody(r, &input); err != nil {
		h.invalid(w, err)
		return
	}
	domain, err := h.deps.Domains.AssignAs(h.actor(r), r.PathValue("id"), input.ApplicationID, input.Hostname)
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, viewDomain(domain))
}

// deleteDomain releases a hostname. The name is the key: a client that created
// one does not have to find its id first.
func (h *handlers) deleteDomain(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Domains.RemoveHostnameAs(h.actor(r), r.PathValue("hostname")); err != nil {
		h.failed(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) listRecipes(w http.ResponseWriter, _ *http.Request) {
	list := h.deps.Scaffolds.Recipes()
	views := make([]recipeView, 0, len(list))
	for _, recipe := range list {
		views = append(views, viewRecipe(recipe))
	}
	writeJSON(w, http.StatusOK, views)
}

// startScaffold runs a recipe inside an existing project. The job is returned
// at once; its output is read from the job's own route.
func (h *handlers) startScaffold(w http.ResponseWriter, r *http.Request) {
	var input scaffoldInput
	if err := decodeBody(r, &input); err != nil {
		h.invalid(w, err)
		return
	}
	job, err := h.deps.Scaffolds.StartAs(h.actor(r), r.PathValue("id"), input.Recipe, input.Directory, input.Options, input.Tools)
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, viewScaffold(scaffold.JobResult{Job: job}))
}

// startScaffoldProject runs a recipe into a new managed project, either in the
// workspace (Name) or in a folder the caller named (Path).
func (h *handlers) startScaffoldProject(w http.ResponseWriter, r *http.Request) {
	var input scaffoldInput
	if err := decodeBody(r, &input); err != nil {
		h.invalid(w, err)
		return
	}
	var job scaffold.Job
	var err error
	if input.Path != "" {
		name := input.Name
		if name == "" {
			name = filepath.Base(filepath.Clean(input.Path))
		}
		job, err = h.deps.Scaffolds.StartProjectAtAs(h.actor(r), name, input.Recipe, input.Path, input.Options, input.Tools)
	} else {
		job, err = h.deps.Scaffolds.StartProjectAs(h.actor(r), input.Name, input.Recipe, input.Options, input.Tools)
	}
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, viewScaffold(scaffold.JobResult{Job: job}))
}

// cancelScaffold stops a running install and its child processes. The job is
// answered in its new state, so a caller sees the same shape as the status
// route rather than a bare acknowledgement.
func (h *handlers) cancelScaffold(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := h.deps.Scaffolds.Cancel(id); err != nil {
		h.failed(w, err)
		return
	}
	result, err := h.deps.Scaffolds.Job(id)
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewScaffold(result))
}

// discardScaffold removes the folder Locafy created for a failed run. A
// successful run and a folder Locafy did not create are refused.
func (h *handlers) discardScaffold(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Scaffolds.Discard(r.PathValue("id")); err != nil {
		h.failed(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) getScaffold(w http.ResponseWriter, r *http.Request) {
	result, err := h.deps.Scaffolds.Job(r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewScaffold(result))
}

func (h *handlers) listServices(w http.ResponseWriter, r *http.Request) {
	list, err := h.deps.Services.List(r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	views := make([]serviceView, 0, len(list))
	for _, instance := range list {
		views = append(views, viewService(instance))
	}
	writeJSON(w, http.StatusOK, views)
}

func (h *handlers) startApplication(w http.ResponseWriter, r *http.Request) {
	application, err := h.deps.Applications.StartAs(h.actor(r), r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewApplication(application))
}

func (h *handlers) stopApplication(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Applications.StopAs(h.actor(r), r.PathValue("id")); err != nil {
		h.failed(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) restartApplication(w http.ResponseWriter, r *http.Request) {
	application, err := h.deps.Applications.RestartAs(h.actor(r), r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewApplication(application))
}

func (h *handlers) startService(w http.ResponseWriter, r *http.Request) {
	instance, err := h.deps.Services.StartAs(h.actor(r), r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewService(instance))
}

func (h *handlers) stopService(w http.ResponseWriter, r *http.Request) {
	if err := h.deps.Services.StopAs(h.actor(r), r.PathValue("id")); err != nil {
		h.failed(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handlers) restartService(w http.ResponseWriter, r *http.Request) {
	instance, err := h.deps.Services.RestartAs(h.actor(r), r.PathValue("id"))
	if err != nil {
		h.failed(w, err)
		return
	}
	writeJSON(w, http.StatusOK, viewService(instance))
}

// decodeBody reads one JSON object and refuses an empty or malformed one. It
// also refuses an unknown field, so a misspelt option is reported instead of
// silently ignored.
func decodeBody(r *http.Request, target any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.More() {
		return errors.New("the body must carry one JSON object")
	}
	return nil
}

// invalid reports a request the client has to correct, which is neither a
// refusal the engine decided on nor its own failure.
func (h *handlers) invalid(w http.ResponseWriter, err error) {
	writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
}

// failed maps a package error onto a status a client can act on: an unknown
// record is a 404, a refusal the engine made on purpose is a 409, and anything
// else is the engine's own failure.
func (h *handlers) failed(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, projects.ErrNotFound), errors.Is(err, applications.ErrNotFound), errors.Is(err, services.ErrNotFound), errors.Is(err, network.ErrDomainNotFound), errors.Is(err, scaffold.ErrRecipeNotFound), errors.Is(err, scaffold.ErrJobNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case isRefusal(err):
		writeError(w, http.StatusConflict, "refused", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "engine_error", err.Error())
	}
}

// isRefusal recognises the engine's deliberate "I will not do that" answers:
// they carry a sentinel the packages define, so the API does not have to read
// the message.
func isRefusal(err error) bool {
	return errors.Is(err, applications.ErrProjectBusy) ||
		errors.Is(err, applications.ErrNoStartCommand) ||
		errors.Is(err, applications.ErrInvalidStartCommand) ||
		errors.Is(err, applications.ErrExecutableNotFound) ||
		errors.Is(err, applications.ErrAlreadyRunning) ||
		errors.Is(err, applications.ErrNotRunning) ||
		errors.Is(err, applications.ErrPortInUse) ||
		errors.Is(err, services.ErrUnknownEngine) ||
		errors.Is(err, services.ErrEngineUnavailable) ||
		errors.Is(err, services.ErrServiceBusy) ||
		errors.Is(err, services.ErrAlreadyRunning) ||
		errors.Is(err, services.ErrNotRunning) ||
		errors.Is(err, services.ErrPortInUse) ||
		errors.Is(err, projects.ErrManagedRootFixed) ||
		errors.Is(err, projects.ErrNameRequired) ||
		errors.Is(err, projects.ErrPathRequired) ||
		errors.Is(err, projects.ErrPathMissing) ||
		errors.Is(err, projects.ErrPathNotDir) ||
		errors.Is(err, projects.ErrPathInUse) ||
		errors.Is(err, projects.ErrWorkspaceInvalid) ||
		errors.Is(err, projects.ErrLinkedKeepsFiles) ||
		errors.Is(err, projects.ErrFolderOutsideWorkspace) ||
		errors.Is(err, projects.ErrProjectBusy) ||
		errors.Is(err, applications.ErrNameRequired) ||
		errors.Is(err, applications.ErrDirectoryRequired) ||
		errors.Is(err, applications.ErrDirectoryOutsideProject) ||
		errors.Is(err, applications.ErrDirectoryMissing) ||
		errors.Is(err, applications.ErrDirectoryNotDir) ||
		errors.Is(err, applications.ErrDirectoryInUse) ||
		errors.Is(err, applications.ErrApplicationBusy) ||
		errors.Is(err, network.ErrInvalidHostname) ||
		errors.Is(err, network.ErrReservedHostname) ||
		errors.Is(err, network.ErrHostnameClaimed) ||
		errors.Is(err, network.ErrUnknownApplication) ||
		errors.Is(err, scaffold.ErrOptionInvalid) ||
		errors.Is(err, scaffold.ErrDestinationInvalid) ||
		errors.Is(err, scaffold.ErrToolMissing) ||
		errors.Is(err, scaffold.ErrTargetNotEmpty) ||
		errors.Is(err, scaffold.ErrNothingToDiscard)
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code string, message string) {
	var body errorBody
	body.Error.Code = code
	body.Error.Message = message
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
