package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"locafy.dev/desktop/internal/db"
	"locafy.dev/desktop/internal/history"
	"locafy.dev/desktop/internal/logs"
	"locafy.dev/desktop/internal/process"
)

// Events the supervisor emits, keyed by service id.
const (
	EventState  = "service:state"
	EventHealth = "service:health"
	EventOutput = "service:output"
)

// Timings for a supervised instance.
const (
	outputLines   = 500
	initTimeout   = 2 * time.Minute
	healthTimeout = 1500 * time.Millisecond
	// A cluster that just bound its port may still be in startup recovery, so
	// creating the project's database is retried a few times before it is
	// reported as a failure.
	databasePrepareAttempts = 8
	databasePrepareBackoff  = 800 * time.Millisecond
)

// A ticker and two ceilings, as variables so a test does not wait seconds for a
// reading or for a stopped process.
var (
	healthInterval = time.Second
	stopTimeout    = 25 * time.Second
	killTimeout    = 10 * time.Second
)

// healthProbe is a seam: tests answer without opening a socket.
var healthProbe = probePort

// processAlive is a seam: tests answer without a live process. A stop is
// decided from the process itself, not only from the record, so a slow exit
// does not read as a failed stop.
var processAlive = process.Alive

// stopPoll is how often Stop re-checks the process while it waits.
const stopPoll = 50 * time.Millisecond

var staleRunMessage = "Locafy was closed while this service was running; start it again to bring it back."

// liveService is one supervised process and the output it has produced.
type liveService struct {
	done chan struct{}
	// healthStop asks the health ticker to leave before the terminal state is
	// written; healthStopped reports that it has. Without the handshake a tick
	// already in flight could record a reading after the clear.
	healthStop    chan struct{}
	healthStopped chan struct{}
	pid           int
	lines         []string
	// usage is the last measured CPU and memory of the engine's tree, filled
	// by the health ticker at the same rate the application sampler uses.
	usage   Usage
	exited  bool
	stopped bool
	// prepared records that the project's database has been offered to the
	// cluster once this process reached the port.
	prepared bool
	// finalised records that the end of this run has been written once, by the
	// supervisor or by Stop, whichever noticed first.
	finalised bool
}

// Supervisor starts and stops service instances and records what happened. It
// keeps the last lines of output in memory while a process lives; durable logs
// belong to DESK-DEVX-001.
type Supervisor struct {
	database *sql.DB
	emit     func(name string, data any)

	mu   sync.Mutex
	runs map[string]*liveService
	// cpuBaseline holds each engine tree's last CPU sample for the usage
	// delta, keyed by the tree's root pid.
	cpuBaseline map[int]cpuTimes
	// lastOutput keeps what a process said before it exited, so a failed start
	// can be read in the interface after the process is gone. Cleared when the
	// next run starts.
	lastOutput map[string][]string
	// logSink keeps the recent output for the Logs surfaces. It is nil in
	// tests and in a build that captures nothing.
	logSink *logs.Store
}

// NewSupervisor returns a supervisor for the services in database. emit may be
// nil in tests.
func NewSupervisor(database *sql.DB, emit func(string, any)) *Supervisor {
	supervisor := &Supervisor{
		database:    database,
		emit:        emit,
		runs:        map[string]*liveService{},
		lastOutput:  map[string][]string{},
		cpuBaseline: map[int]cpuTimes{},
	}
	supervisor.reconcile()
	return supervisor
}

// SetLogSink records this supervisor's output in the central log store.
func (s *Supervisor) SetLogSink(store *logs.Store) {
	s.logSink = store
}

// reconcile corrects records left running by a previous session: a process
// Locafy started is not adopted across restarts.
func (s *Supervisor) reconcile() {
	if s.database == nil {
		return
	}
	_, _ = s.database.Exec(`UPDATE services
		SET status = ?, error = ?, pid = NULL, health = '', health_detail = '', health_checked_at = ''
		WHERE status IN (?, ?, ?)`,
		StatusStopped, staleRunMessage, StatusStarting, StatusRunning, StatusStopping)
}

// Start initialises the data directory when it is empty, binds the recorded
// port and runs the engine in the foreground under supervision.
func (s *Supervisor) Start(id string) (Instance, error) {
	service, err := Get(s.database, id)
	if err != nil {
		return Instance{}, err
	}

	s.mu.Lock()
	_, running := s.runs[id]
	s.mu.Unlock()
	if running {
		return service, ErrAlreadyRunning
	}

	binaries, err := findEngine(service.Engine)
	if err != nil {
		return service, s.fail(id, fmt.Errorf("%w: %s", ErrEngineUnavailable, missingEngineDetail(service.Engine, err)))
	}

	if err := prepareInstanceDirectory(service.DataDirectory); err != nil {
		return service, s.fail(id, err)
	}
	if err := initialiseData(service, binaries); err != nil {
		return service, s.fail(id, err)
	}
	for _, port := range servicePorts(service) {
		if !portAvailable(port) {
			return service, s.fail(id, fmt.Errorf("%w: port %d is held by another process; Locafy will not stop it",
				ErrPortInUse, port))
		}
	}

	argv := serverArguments(service)
	command := process.CommandFor(context.Background(), binaries.server, argv)
	command.Dir = instanceDirectory(service.DataDirectory)
	command.Env = serviceEnvironment()
	command.Stdin = nil

	outputs, err := process.NewOutputs(command)
	if err != nil {
		return service, s.fail(id, fmt.Errorf("read output: %w", err))
	}

	live := &liveService{
		done:          make(chan struct{}),
		healthStop:    make(chan struct{}),
		healthStopped: make(chan struct{}),
	}

	s.mu.Lock()
	if _, already := s.runs[id]; already {
		s.mu.Unlock()
		return service, ErrAlreadyRunning
	}
	s.runs[id] = live
	if err := command.Start(); err != nil {
		outputs.Close()
		delete(s.runs, id)
		s.mu.Unlock()
		return service, s.fail(id, fmt.Errorf("start %s: %w", binaries.server, err))
	}
	outputs.Release()
	live.pid = command.Process.Pid
	pid := live.pid
	// A new run starts with an empty transcript, so the panel never shows the
	// previous process's last words as if they belonged to this one.
	delete(s.lastOutput, id)
	s.setStatus(id, StatusRunning, "", &pid)
	s.mu.Unlock()

	s.emitState(id)
	go s.supervise(id, live, command, outputs.Stdout, outputs.Stderr)
	go s.trackHealth(id, live, service)

	started, err := Get(s.database, id)
	if err != nil {
		return service, nil
	}
	return started, nil
}

// supervise drains the engine's output, waits for the exit and records it.
func (s *Supervisor) supervise(id string, live *liveService, command *exec.Cmd, stdout io.ReadCloser, stderr io.ReadCloser) {
	exited := make(chan struct{})
	var readers sync.WaitGroup
	readers.Add(2)
	stream := func(reader io.ReadCloser) {
		defer readers.Done()
		process.Stream(reader, exited, func(line string) {
			s.appendLine(id, live, line)
		})
	}
	go stream(stdout)
	go stream(stderr)

	waitErr := command.Wait()
	close(exited)
	readers.Wait()

	var exitCode *int
	if command.ProcessState != nil {
		if code := command.ProcessState.ExitCode(); code >= 0 {
			exitCode = &code
		}
	}

	s.mu.Lock()
	stopped := live.stopped
	output := append([]string(nil), live.lines...)
	s.mu.Unlock()

	status := StatusStopped
	message := ""
	if stopped {
		exitCode = nil
	} else if waitErr != nil {
		status = StatusError
		message = describeExit(waitErr, exitCode, output)
	}
	s.finish(id, live, status, message)
}

// appendLine records a line of output. After Stop has finalised a run, lines
// the readers were still draining are folded into the stored transcript, so the
// words a stopped process produced last are not lost from what the row shows.
func (s *Supervisor) appendLine(id string, live *liveService, line string) {
	s.mu.Lock()
	live.lines = append(live.lines, line)
	if len(live.lines) > outputLines {
		live.lines = live.lines[len(live.lines)-outputLines:]
	}
	if live.finalised {
		s.lastOutput[id] = append([]string(nil), live.lines...)
	}
	s.mu.Unlock()

	s.logSink.Record(logs.LayerService, id, line)
	if s.emit != nil {
		s.emit(EventOutput, map[string]any{"id": id, "line": line})
	}
}

// finish records the end of a run once. Both the supervising goroutine and Stop
// can get here, and the record may lag the process when a child holds the output
// pipes open, so the first caller writes it and the second is a no-op.
func (s *Supervisor) finish(id string, live *liveService, status, message string) bool {
	tracef("finish %s status=%s", id, status)
	s.mu.Lock()
	if live.finalised {
		tracef("finish %s already finalised", id)
		s.mu.Unlock()
		return false
	}
	live.finalised = true
	live.exited = true
	output := append([]string(nil), live.lines...)
	s.lastOutput[id] = output
	delete(s.runs, id)
	root := live.pid
	s.mu.Unlock()
	// A pid can be reused, so its baseline does not outlive the run.
	s.dropUsageBaseline(root)

	// The health ticker is stopped and waited for before the terminal state is
	// written, so a reading already in flight cannot land after the clear.
	if live.healthStop != nil {
		close(live.healthStop)
		select {
		case <-live.healthStopped:
		case <-time.After(stopTimeout):
		}
	}

	s.setStatus(id, status, message, nil)
	s.emitState(id)
	close(live.done)
	return true
}

// Stop asks the engine to shut down gracefully, then kills the tree if it does
// not comply.
func (s *Supervisor) Stop(id string) error {
	s.mu.Lock()
	live, ok := s.runs[id]
	if !ok || live.exited {
		s.mu.Unlock()
		return ErrNotRunning
	}
	live.stopped = true
	pid := live.pid
	s.mu.Unlock()

	s.setStatus(id, StatusStopping, "", nil)
	s.emitState(id)

	if service, err := Get(s.database, id); err == nil {
		if service.Engine == EngineMailpit && pid > 0 {
			// Mailpit has no shutdown command and holds no state that needs a
			// clean exit, so its supervised tree kill is the stop.
			process.KillTree(pid)
		} else {
			requestShutdown(service)
		}
	}

	tracef("stop %s waiting (pid %d)", id, pid)
	deadline := time.Now().Add(stopTimeout)
	killed := false
	for {
		select {
		case <-live.done:
			tracef("stop %s returned via done", id)
			return nil
		case <-time.After(stopPoll):
		}
		// The exit record is written only after the output readers see EOF, so a
		// child still holding the pipes can delay it past the timeout. Ask the
		// process itself rather than treating that lag as a failed stop.
		if pid > 0 && !processAlive(pid) {
			tracef("stop %s returned via process gone", id)
			s.finish(id, live, StatusStopped, "")
			return nil
		}
		if !killed && time.Now().After(deadline) {
			if pid > 0 {
				process.KillTree(pid)
			}
			killed = true
			deadline = time.Now().Add(killTimeout)
			continue
		}
		if killed && time.Now().After(deadline) {
			return fmt.Errorf("service process %d did not stop", pid)
		}
	}
}

// Restart stops a running instance and starts it again from the same record,
// so the data directory and port are unchanged.
func (s *Supervisor) Restart(id string) (Instance, error) {
	if err := s.Stop(id); err != nil && !errors.Is(err, ErrNotRunning) {
		return Instance{}, err
	}
	return s.Start(id)
}

// StopAll kills every supervised instance so quitting Locafy leaves no server
// behind.
func (s *Supervisor) StopAll() {
	s.mu.Lock()
	instances := make([]Instance, 0, len(s.runs))
	pids := make([]int, 0, len(s.runs))
	dones := make([]chan struct{}, 0, len(s.runs))
	for id, live := range s.runs {
		live.stopped = true
		if live.pid > 0 && !live.exited {
			pids = append(pids, live.pid)
		}
		dones = append(dones, live.done)
		if service, err := Get(s.database, id); err == nil {
			instances = append(instances, service)
		}
	}
	s.mu.Unlock()

	// Postgres and its siblings are given the chance to leave cleanly, because a
	// killed server needs crash recovery on the next start.
	for _, service := range instances {
		requestShutdown(service)
	}
	for _, pid := range pids {
		process.KillTree(pid)
	}
	// A kill is asynchronous and the exit record lands behind it: wait for the
	// runs to record it, so a caller that closes the database or quits the
	// application behind StopAll never races the last writes.
	for _, done := range dones {
		select {
		case <-done:
		case <-time.After(stopTimeout + killTimeout):
		}
	}
}

// Output returns the recent output of an instance, oldest first: the live
// process's lines while it runs, and what the last run said once it has exited.
func (s *Supervisor) Output(id string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if live, ok := s.runs[id]; ok {
		return append([]string(nil), live.lines...)
	}
	return append([]string(nil), s.lastOutput[id]...)
}

// trackHealth probes the port while the instance runs and records what it
// found. It never writes for a process that has already stopped.
func (s *Supervisor) trackHealth(id string, live *liveService, service Instance) {
	ticker := time.NewTicker(healthInterval)
	defer ticker.Stop()
	defer close(live.healthStopped)
	for {
		select {
		case <-live.done:
			return
		case <-live.healthStop:
			return
		case <-ticker.C:
			// The engine's tree is measured on the same tick as its health, so
			// the Processes tab shows a service's figures like an application's.
			s.recordUsage(id, live, live.pid)
			health := HealthHealthy
			detail := healthDetail(service)
			if err := healthProbe(service.Port); err != nil {
				health = HealthUnhealthy
				detail = fmt.Sprintf("No connection was accepted on port %d.", service.Port)
			} else if !live.prepared {
				live.prepared = true
				// Only an engine with a database has one to create.
				if service.Engine != EngineMailpit {
					s.prepareDatabase(id, service)
				}
			}
			if !s.setHealth(id, live.pid, health, detail) {
				return
			}
			if s.emit != nil {
				s.emit(EventHealth, map[string]any{"id": id, "health": health, "detail": detail})
			}
		}
	}
}

// healthDetail is the sentence recorded beside a healthy reading: Mailpit
// answers on two ports, so naming only the first would hide its inbox.
func healthDetail(service Instance) string {
	if service.Engine == EngineMailpit && service.HTTPPort > 0 {
		return fmt.Sprintf("Answering SMTP on port %d, inbox on port %d.", service.Port, service.HTTPPort)
	}
	return fmt.Sprintf("Answering on port %d.", service.Port)
}

// prepareDatabase makes sure the instance holds the database its connection
// details point at. The engine's own tool creates it, and an existing database
// is not an error. A cluster that has just bound its port may still be in
// startup recovery, so a refusal of that kind is retried rather than reported.
// ownsPort reports whether the server answering on the instance's port is the
// one Locafy started for it. Two MySQL servers can share a port when one binds
// loopback and another binds every address, so a statement sent before this
// instance's server is up would otherwise land in the other server's data.
func (s *Supervisor) ownsPort(binaries binaries, service Instance) bool {
	ctx, cancel := context.WithTimeout(context.Background(), engineVersionTimeout)
	defer cancel()

	argv := []string{
		"--protocol=TCP",
		"-h", "127.0.0.1",
		"-P", strconv.Itoa(service.Port),
		"-u", service.UserName,
		"--raw", "-N", "-B",
		"-e", "SELECT @@datadir",
	}
	command := process.CommandFor(ctx, binaries.client, argv)
	command.Env = serviceEnvironment()
	output, err := command.CombinedOutput()
	if err != nil {
		return false
	}
	return sameDirectory(strings.TrimSpace(string(output)), service.DataDirectory)
}

// sameDirectory compares two paths the way the engine reports them: MySQL
// answers with doubled separators and a trailing one.
func sameDirectory(reported string, want string) bool {
	normalise := func(path string) string {
		path = strings.ReplaceAll(path, "\\\\", "\\")
		path = strings.ReplaceAll(path, "/", "\\")
		path = strings.TrimRight(path, "\\")
		return strings.ToLower(path)
	}
	return normalise(reported) == normalise(want)
}

func (s *Supervisor) prepareDatabase(id string, service Instance) {
	binaries, err := findEngine(service.Engine)
	if err != nil || binaries.client == "" {
		// Silently skipping would leave the operator with a running server and no
		// database, so the reason is recorded on the record instead.
		reason := "its client program could not be found"
		if err != nil {
			reason = err.Error()
		}
		s.recordPrepareError(id, fmt.Sprintf("The database %s could not be created: %s", service.DatabaseName, reason))
		return
	}

	var output string
	var lastErr error
	for attempt := 0; attempt < databasePrepareAttempts; attempt++ {
		// MySQL's statements are only safe once the server that answers is this
		// instance's own; until then the loop waits like any other startup delay.
		if service.Engine == EngineMySQL && !s.ownsPort(binaries, service) {
			time.Sleep(databasePrepareBackoff)
			continue
		}

		ctx, cancel := context.WithTimeout(context.Background(), engineVersionTimeout)
		command := process.CommandFor(ctx, binaries.client, prepareDatabaseArguments(service))
		command.Env = serviceEnvironment()
		result, err := command.CombinedOutput()
		cancel()
		output = string(result)
		lastErr = err
		if err == nil || strings.Contains(output, "already exists") {
			s.clearPrepareError(id)
			return
		}
		// A refusal with no output is as transient as "starting up": the tool
		// may have been busy or the connection dropped mid-handshake.
		if !stillStarting(output) && lastLines(output, 1) != "" {
			break
		}
		time.Sleep(databasePrepareBackoff)
	}

	detail := lastLines(output, 2)
	if detail == "" && lastErr != nil {
		detail = lastErr.Error()
	}
	s.recordPrepareError(id, fmt.Sprintf("The database %s could not be created: %s", service.DatabaseName, detail))
}

// recordPrepareError writes a preparation failure on a running instance and
// announces it, so the tab shows why the project's database is missing.
func (s *Supervisor) recordPrepareError(id string, message string) {
	if s.database != nil {
		_, _ = db.ExecRetry(s.database, `UPDATE services SET error = ? WHERE id = ? AND status = ?`,
			message, id, StatusRunning)
	}
	s.emitState(id)
}

// stillStarting reports whether the engine refused work because the cluster has
// not finished coming up yet, which is worth retrying.
func stillStarting(output string) bool {
	for _, phrase := range []string{
		"starting up",
		"not yet accepting connections",
		"the database system is",
		"can't connect to local mysql server",
		"can't connect to mysql server",
		"connection refused",
	} {
		if strings.Contains(output, phrase) {
			return true
		}
	}
	return false
}

// clearPrepareError removes a preparation failure once the database exists, so a
// retry that succeeded does not leave a stale warning on the record.
func (s *Supervisor) clearPrepareError(id string) {
	if s.database == nil {
		return
	}
	_, _ = db.ExecRetry(s.database, `UPDATE services SET error = ''
		WHERE id = ? AND status = ? AND error LIKE 'The database % could not be created%'`, id, StatusRunning)
}

// servicePorts lists every port an instance binds, so a start refuses when any
// of them is already held.
func servicePorts(service Instance) []int {
	ports := []int{service.Port}
	if service.HTTPPort > 0 {
		ports = append(ports, service.HTTPPort)
	}
	return ports
}

// serverArguments is the foreground command for one instance. Each engine keeps
// its own spelling; the supervisor's promises — recorded pid, captured output,
// loopback binding — are the same for every engine.
func serverArguments(service Instance) []string {
	switch service.Engine {
	case EngineMailpit:
		// Mailpit keeps its messages in a single file and serves the inbox on
		// its second port. Loopback only, as every managed engine is.
		return []string{
			"--smtp", net.JoinHostPort("127.0.0.1", strconv.Itoa(service.Port)),
			"--listen", net.JoinHostPort("127.0.0.1", strconv.Itoa(service.HTTPPort)),
			"--database", filepath.Join(service.DataDirectory, "mailpit.db"),
		}
	}
	if service.Engine == EngineMySQL {
		args := []string{
			"--datadir=" + service.DataDirectory,
			"--port=" + strconv.Itoa(service.Port),
			"--bind-address=127.0.0.1",
			"--mysqlx=OFF",
		}
		if runtime.GOOS == "windows" {
			// Without --console MySQL on Windows writes to its error log and the
			// supervised transcript stays empty, which would hide a failed start.
			args = append(args, "--console")
		}
		return args
	}
	return []string{
		"-D", service.DataDirectory,
		"-p", strconv.Itoa(service.Port),
		"-c", "listen_addresses=127.0.0.1",
	}
}

// prepareDatabaseArguments creates the project's database with the engine's own
// client. Both engines treat an existing database as success.
func prepareDatabaseArguments(service Instance) []string {
	if service.Engine == EngineMySQL {
		return []string{
			"--protocol=TCP",
			"-h", "127.0.0.1",
			"-P", strconv.Itoa(service.Port),
			"-u", service.UserName,
			"-e", "CREATE DATABASE IF NOT EXISTS `" + service.DatabaseName + "`",
		}
	}
	return []string{
		"-h", "127.0.0.1",
		"-p", strconv.Itoa(service.Port),
		"-U", service.UserName,
		"-w",
		service.DatabaseName,
	}
}

// initialiseData runs the engine's initialiser once, when the data directory
// has no cluster in it yet.
func initialiseData(service Instance, binaries binaries) error {
	switch service.Engine {
	case EngineMailpit:
		// Mailpit has no initialiser: it creates its message file on first
		// write, so the folder only has to exist.
		if err := os.MkdirAll(service.DataDirectory, 0o755); err != nil {
			return fmt.Errorf("create the data directory: %w", err)
		}
		return nil
	case EngineMySQL:
		return initialiseMySQLData(service, binaries)
	}
	return initialisePostgresData(service, binaries)
}

// initialiseMySQLData creates an empty data directory with an empty-password
// root account, the same posture PostgreSQL's trust rule gives on loopback.
func initialiseMySQLData(service Instance, binaries binaries) error {
	if _, err := os.Stat(filepath.Join(service.DataDirectory, "mysql")); err == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), initTimeout)
	defer cancel()

	argv := []string{
		"--initialize-insecure",
		"--datadir=" + service.DataDirectory,
		"--basedir=" + filepath.Dir(binaries.location),
	}
	command := process.CommandFor(ctx, binaries.init, argv)
	command.Dir = instanceDirectory(service.DataDirectory)
	command.Env = serviceEnvironment()
	output, err := command.CombinedOutput()
	if err != nil {
		tail := lastLines(string(output), 3)
		if tail == "" {
			return fmt.Errorf("initialise the data directory: %w", err)
		}
		return fmt.Errorf("initialise the data directory: %w: %s", err, tail)
	}
	return nil
}

func initialisePostgresData(service Instance, binaries binaries) error {
	if _, err := os.Stat(filepath.Join(service.DataDirectory, "PG_VERSION")); err == nil {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), initTimeout)
	defer cancel()

	argv := []string{
		"-D", service.DataDirectory,
		"-U", service.UserName,
		"--auth=trust",
		"--encoding=UTF8",
		"--locale=C",
	}
	command := process.CommandFor(ctx, binaries.init, argv)
	command.Dir = instanceDirectory(service.DataDirectory)
	command.Env = serviceEnvironment()
	output, err := command.CombinedOutput()
	if err != nil {
		tail := lastLines(string(output), 3)
		if tail == "" {
			return fmt.Errorf("initialise the data directory: %w", err)
		}
		return fmt.Errorf("initialise the data directory: %w: %s", err, tail)
	}
	return nil
}

// requestShutdown asks the engine's control program to stop the cluster. It is
// best effort: the caller falls back to killing the supervised tree.
func requestShutdown(service Instance) {
	// Mailpit has no control program: its supervised tree kill is the stop.
	if service.Engine == EngineMailpit {
		return
	}
	binaries, err := findEngine(service.Engine)
	if err != nil {
		return
	}

	// A data directory without a cluster in it has nothing to stop.
	marker := "PG_VERSION"
	if service.Engine == EngineMySQL {
		marker = "mysql"
	}
	if _, err := os.Stat(filepath.Join(service.DataDirectory, marker)); err != nil {
		return
	}

	var argv []string
	if service.Engine == EngineMySQL {
		argv = []string{
			"--protocol=TCP",
			"-h", "127.0.0.1",
			"-P", strconv.Itoa(service.Port),
			"-u", service.UserName,
			"shutdown",
		}
	} else {
		argv = []string{"stop", "-D", service.DataDirectory, "-m", "fast", "-w", "-t", "20"}
	}

	ctx, cancel := context.WithTimeout(context.Background(), stopTimeout)
	defer cancel()
	command := process.CommandFor(ctx, binaries.control, argv)
	command.Dir = instanceDirectory(service.DataDirectory)
	command.Env = serviceEnvironment()
	_ = command.Run()
}

// probePort reports whether anything accepts a connection on the port. It
// dials, closes and writes nothing.
func probePort(port int) error {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	connection, err := net.DialTimeout("tcp", address, healthTimeout)
	if err != nil {
		return fmt.Errorf("connect to %s: %w", address, err)
	}
	return connection.Close()
}

// fail records a start that did not happen, so the interface can say why.
func (s *Supervisor) fail(id string, err error) error {
	s.setStatus(id, StatusError, err.Error(), nil)
	s.emitState(id)
	return err
}

// setStatus writes a process state. A state that begins or ends a run also
// resets the health reading, so a stopped instance never shows a stale probe.
func (s *Supervisor) setStatus(id string, status string, message string, pid *int) {
	if s.database == nil {
		return
	}
	var result sql.Result
	var err error
	if status == StatusStopping {
		// Stop records "stopping" after releasing the supervisor lock, so the
		// run may already have finished; only move a record that still runs,
		// and never overwrite a terminal state with a stopping one.
		result, err = db.ExecRetry(s.database, `UPDATE services SET status = ?, error = ?, pid = ?
			WHERE id = ? AND status IN (?, ?)`,
			status, message, pid, id, StatusStarting, StatusRunning)
	} else {
		// A state that begins or ends a run also resets the health reading, in
		// the same statement: a separate clear would leave a window in which
		// the record says stopped and still carries the last run's reading.
		switch status {
		case StatusRunning:
			result, err = db.ExecRetry(s.database, `UPDATE services
				SET status = ?, error = ?, pid = ?,
					started_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now'),
					health = '', health_detail = '', health_checked_at = ''
				WHERE id = ?`, status, message, pid, id)
		case StatusStopped, StatusError:
			result, err = db.ExecRetry(s.database, `UPDATE services
				SET status = ?, error = ?, pid = ?,
					health = '', health_detail = '', health_checked_at = ''
				WHERE id = ?`, status, message, pid, id)
		default:
			result, err = db.ExecRetry(s.database, `UPDATE services SET status = ?, error = ?, pid = ? WHERE id = ?`,
				status, message, pid, id)
		}
	}
	if err != nil || result == nil {
		return
	}
	// Only a transition that actually moved the record belongs in the history: a
	// "stopping" write against a run that already finished is not one.
	if affected, affectedErr := result.RowsAffected(); affectedErr == nil && affected == 0 {
		return
	}
	history.RecordService(s.database, id, status)
}

func (s *Supervisor) setHealth(id string, pid int, health string, detail string) bool {
	if s.database == nil {
		return false
	}
	// The reading belongs to the process that produced it: the row must still be
	// running and still carry this run's pid, so neither a stale ticker from an
	// earlier run nor a mention of a terminal state can keep a reading alive.
	result, err := db.ExecRetry(s.database, `UPDATE services
		SET health = ?, health_detail = ?, health_checked_at = strftime('%Y-%m-%dT%H:%M:%SZ', 'now')
		WHERE id = ? AND status = ? AND pid = ?`, health, detail, id, StatusRunning, pid)
	if err != nil {
		return false
	}
	affected, err := result.RowsAffected()
	return err == nil && affected == 1
}

// emitState announces the record's current state.
func (s *Supervisor) emitState(id string) {
	if s.emit == nil {
		return
	}
	service, err := Get(s.database, id)
	if err != nil {
		return
	}
	s.emit(EventState, service)
}

// describeExit turns a failed exit into a sentence, keeping the engine's own
// last words where it produced any.
func describeExit(err error, exitCode *int, output []string) string {
	var message string
	switch {
	case exitCode != nil:
		message = fmt.Sprintf("The service stopped with exit code %d.", *exitCode)
	default:
		message = fmt.Sprintf("The service stopped: %v.", err)
	}
	if tail := lastLines(strings.Join(output, "\n"), 3); tail != "" {
		message += " " + tail
	}
	return message
}

// lastLines returns the last count non-empty lines of text, joined by a space.
func lastLines(text string, count int) string {
	lines := []string{}
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		lines = append(lines, trimmed)
	}
	if len(lines) > count {
		lines = lines[len(lines)-count:]
	}
	return strings.Join(lines, " ")
}

// tracef reports a lifecycle step on stderr when LOCAFY_TRACE_DB is set. It
// carries identifiers and states only, never a query or its arguments.
func tracef(format string, args ...any) {
	if !db.TraceEnabled() {
		return
	}
	fmt.Fprintf(os.Stderr, "[svc] "+format+"\n", args...)
}
