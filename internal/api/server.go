// Package api serves the engine's local JSON API (ADR-0022): HTTP/JSON on
// loopback, versioned under /v1, authenticated with a bearer token, with the
// port and token published in a discovery file the CLI reads. Handlers call the
// same packages the Wails bindings call, so this package is a transport rather
// than a second business layer.
package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"locafy.dev/desktop/internal/activity"
	"locafy.dev/desktop/internal/applications"
	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/logs"
	"locafy.dev/desktop/internal/network"
	"locafy.dev/desktop/internal/projects"
	"locafy.dev/desktop/internal/scaffold"
	"locafy.dev/desktop/internal/services"
)

// Version is the contract this build speaks. A breaking change to a response
// shape or a route moves to v2; additions stay in v1.
const Version = "v1"

// DiscoveryFile holds the published endpoint inside the data home.
const DiscoveryFile = "api.json"

// Discovery is what a client reads to reach the engine: the loopback port and
// the token that authorises a call during this run of the engine.
type Discovery struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	API   string `json:"api"`
	PID   int    `json:"pid"`
}

// DiscoveryPath names the file for this machine.
func DiscoveryPath() (string, error) {
	home, err := db.DataHome()
	if err != nil {
		return "", fmt.Errorf("resolve data directory: %w", err)
	}
	return filepath.Join(home, db.AppDirName(), DiscoveryFile), nil
}

// discoveryPath names the file Start publishes. A test replaces it so the
// real data home is never touched.
var discoveryPath = DiscoveryPath

// ReadDiscovery reads the published endpoint. A missing or unreadable file
// means the engine is not running; a client must never start it implicitly.
func ReadDiscovery() (Discovery, error) {
	path, err := discoveryPath()
	if err != nil {
		return Discovery{}, err
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return Discovery{}, fmt.Errorf("the engine is not running: %w", err)
	}
	var published Discovery
	if err := json.Unmarshal(content, &published); err != nil {
		return Discovery{}, fmt.Errorf("the engine's discovery file is unreadable: %w", err)
	}
	if published.Port <= 0 || published.Token == "" {
		return Discovery{}, errors.New("the engine's discovery file names no usable endpoint")
	}
	return published, nil
}

// Projects lists and creates project records. The projects service implements
// it; the writes name the actor, so a mutation made through this API is
// recorded against its caller rather than the window.
type Projects interface {
	List() ([]projects.Project, error)
	CreateAs(actor activity.Actor, name string) (projects.Project, error)
	LinkAs(actor activity.Actor, rootPath string) (projects.Project, error)
	RemoveAs(actor activity.Actor, id string) error
	RemoveWithFiles(actor activity.Actor, id string) error
}

// Applications lists applications and drives their lifecycle. The applications
// service implements it.
type Applications interface {
	List(projectID string) ([]applications.Application, error)
	CreateAs(actor activity.Actor, projectID string, input applications.CreateInput) (applications.Application, error)
	StartAs(actor activity.Actor, id string) (applications.Application, error)
	StopAs(actor activity.Actor, id string) error
	RestartAs(actor activity.Actor, id string) (applications.Application, error)
	StartProjectAs(actor activity.Actor, projectID string) (*applications.ProjectReport, error)
	StopProjectAs(actor activity.Actor, projectID string) (*applications.ProjectReport, error)
	RestartProjectAs(actor activity.Actor, projectID string) (*applications.ProjectReport, error)
	RemoveAs(actor activity.Actor, id string) error
}

// Services lists service instances and drives their lifecycle. The services
// service implements it.
type Services interface {
	List(projectID string) ([]services.Instance, error)
	StartAs(actor activity.Actor, id string) (services.Instance, error)
	StopAs(actor activity.Actor, id string) error
	RestartAs(actor activity.Actor, id string) (services.Instance, error)
}

// Domains lists and changes a project's local hostnames. The network service
// implements it.
type Domains interface {
	List(projectID string) ([]network.Domain, error)
	AssignAs(actor activity.Actor, projectID string, applicationID string, hostname string) (network.Domain, error)
	RemoveHostnameAs(actor activity.Actor, hostname string) error
}

// Scaffolds lists the framework recipes and runs them, recording the caller as
// the reason. The scaffold service implements it.
type Scaffolds interface {
	Recipes() []scaffold.Recipe
	StartAs(actor activity.Actor, projectID string, recipeID string, directory string, options map[string]string, tools map[string]string) (scaffold.Job, error)
	StartProjectAs(actor activity.Actor, name string, recipeID string, options map[string]string, tools map[string]string) (scaffold.Job, error)
	StartProjectAtAs(actor activity.Actor, name string, recipeID string, root string, options map[string]string, tools map[string]string) (scaffold.Job, error)
	Job(jobID string) (scaffold.JobResult, error)
	Cancel(jobID string) error
	Discard(jobID string) error
}

// Proxy reports the local proxy's listeners and route count. The network
// service implements it.
type Proxy interface {
	ProxyStatus() network.ProxyStatus
}

// Logs reads the captured output of the processes Locafy starts. The logs
// service implements it.
type Logs interface {
	Entries(filter logs.Filter) ([]logs.Entry, error)
}

// Dependencies are the packages the handlers call.
type Dependencies struct {
	Database     *sql.DB
	Projects     Projects
	Applications Applications
	Services     Services
	Domains      Domains
	Scaffolds    Scaffolds
	Proxy        Proxy
	Logs         Logs
	// Actor is who asked for every mutation this listener serves. The API is
	// the CLI's surface, so it defaults to ActorCLI.
	Actor     activity.Actor
	StartedAt time.Time
}

// Server is a running API listener with its discovery file.
type Server struct {
	http          *http.Server
	listener      net.Listener
	endpoint      Discovery
	discoveryFile string
}

// Start binds a loopback listener on an ephemeral port, writes the discovery
// file and serves until Close.
func Start(deps Dependencies) (*Server, error) {
	if deps.Database == nil || deps.Projects == nil || deps.Applications == nil || deps.Services == nil || deps.Domains == nil || deps.Scaffolds == nil || deps.Proxy == nil || deps.Logs == nil {
		return nil, errors.New("the api needs its database and the services it calls")
	}
	if !deps.Actor.Known() {
		deps.Actor = activity.ActorCLI
	}

	token, err := newToken()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind the api listener: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port

	server := &Server{
		listener: listener,
		http: &http.Server{
			Handler:           Handler(deps, token),
			ReadHeaderTimeout: 10 * time.Second,
		},
		endpoint: Discovery{Port: port, Token: token, API: Version, PID: os.Getpid()},
	}

	path, err := discoveryPath()
	if err != nil {
		listener.Close()
		return nil, err
	}
	if err := writeDiscovery(path, server.endpoint); err != nil {
		listener.Close()
		return nil, err
	}
	server.discoveryFile = path

	go func() {
		_ = server.http.Serve(listener)
	}()
	return server, nil
}

// Discovery reports what clients were told, so the engine can log its port.
func (s *Server) Discovery() Discovery {
	return s.endpoint
}

// Close stops the listener and removes the discovery file, so a client that
// runs afterwards reports "the engine is not running" instead of dialling a
// port somebody else now owns.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := s.http.Shutdown(ctx)
	// The file is removed whether or not the shutdown was clean: it describes
	// this process only.
	if s.discoveryFile != "" {
		if removeErr := os.Remove(s.discoveryFile); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}

// handler builds the routes. Exported as Handler so a test can serve them with
// httptest and a token of its own.
func Handler(deps Dependencies, token string) http.Handler {
	if !deps.Actor.Known() {
		deps.Actor = activity.ActorCLI
	}
	h := &handlers{deps: deps}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /v1/health", h.health)
	mux.HandleFunc("GET /v1/activity", h.listActivity)
	mux.HandleFunc("GET /v1/projects", h.listProjects)
	mux.HandleFunc("POST /v1/projects", h.createProject)
	mux.HandleFunc("GET /v1/projects/{id}", h.getProject)
	mux.HandleFunc("DELETE /v1/projects/{id}", h.deleteProject)
	mux.HandleFunc("DELETE /v1/applications/{id}", h.deleteApplication)
	mux.HandleFunc("POST /v1/projects/{id}/start", h.startProject)
	mux.HandleFunc("POST /v1/projects/{id}/stop", h.stopProject)
	mux.HandleFunc("POST /v1/projects/{id}/restart", h.restartProject)
	mux.HandleFunc("GET /v1/projects/{id}/logs", h.listLogs)
	mux.HandleFunc("GET /v1/projects/{id}/applications", h.listApplications)
	mux.HandleFunc("POST /v1/projects/{id}/applications", h.createApplication)
	mux.HandleFunc("GET /v1/projects/{id}/services", h.listServices)
	mux.HandleFunc("GET /v1/projects/{id}/domains", h.listDomains)
	mux.HandleFunc("POST /v1/projects/{id}/domains", h.createDomain)
	mux.HandleFunc("DELETE /v1/domains/{hostname}", h.deleteDomain)
	mux.HandleFunc("GET /v1/scaffolds/recipes", h.listRecipes)
	mux.HandleFunc("POST /v1/scaffolds", h.startScaffoldProject)
	mux.HandleFunc("POST /v1/projects/{id}/scaffolds", h.startScaffold)
	mux.HandleFunc("GET /v1/scaffolds/{id}", h.getScaffold)
	mux.HandleFunc("POST /v1/scaffolds/{id}/cancel", h.cancelScaffold)
	mux.HandleFunc("POST /v1/scaffolds/{id}/discard", h.discardScaffold)
	mux.HandleFunc("POST /v1/applications/{id}/start", h.startApplication)
	mux.HandleFunc("POST /v1/applications/{id}/stop", h.stopApplication)
	mux.HandleFunc("POST /v1/applications/{id}/restart", h.restartApplication)
	mux.HandleFunc("POST /v1/services/{id}/start", h.startService)
	mux.HandleFunc("POST /v1/services/{id}/stop", h.stopService)
	mux.HandleFunc("POST /v1/services/{id}/restart", h.restartService)

	return requireToken(token, withActor(mux))
}

// actorContextKey carries the actor a single request named.
type actorContextKey struct{}

// withActor lets one request say who asked, so an MCP server and the in-app
// assistant can share the engine without every mutation looking like the CLI's.
// Only those two clients may name themselves: the window and the CLI are claims
// a bearer token does not prove, so `user` and `cli` are ignored here and the
// listener's own actor stands. The token is the authorisation; the header only
// names a client that reaches the engine through this socket.
func withActor(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		named := activity.Actor(strings.TrimSpace(r.Header.Get("X-Locafy-Actor")))
		if named == activity.ActorMCP || named == activity.ActorAssistant {
			r = r.WithContext(context.WithValue(r.Context(), actorContextKey{}, named))
		}
		next.ServeHTTP(w, r)
	})
}

// requireToken refuses every request that does not carry the token this run of
// the engine published. Loopback is not enough on its own: any local process
// can open a socket.
func requireToken(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		presented := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if len(presented) != len(token) || subtle.ConstantTimeCompare([]byte(presented), []byte(token)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized", "the request carried no valid bearer token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// writeDiscovery publishes the endpoint atomically and privately: the token is
// a credential, so the file is readable by this user only.
func writeDiscovery(path string, published Discovery) error {
	content, err := json.MarshalIndent(published, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the discovery file: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("make the data directory: %w", err)
	}
	temp, err := os.CreateTemp(filepath.Dir(path), "api-*.json")
	if err != nil {
		return fmt.Errorf("write the discovery file: %w", err)
	}
	tempName := temp.Name()
	if _, err := temp.Write(content); err != nil {
		temp.Close()
		os.Remove(tempName)
		return fmt.Errorf("write the discovery file: %w", err)
	}
	if err := temp.Close(); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("write the discovery file: %w", err)
	}
	if err := os.Chmod(tempName, 0o600); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("protect the discovery file: %w", err)
	}
	if err := os.Rename(tempName, path); err != nil {
		os.Remove(tempName)
		return fmt.Errorf("publish the discovery file: %w", err)
	}
	return nil
}

// newToken returns the per-run bearer token: 32 random bytes, hex encoded.
func newToken() (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("make the api token: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}
