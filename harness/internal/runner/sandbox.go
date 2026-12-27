package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/safetext"
)

// A Sandbox starts the adapter process and kills it with everything it
// started. Local runs the adapter as a process group on the host; Container
// runs it in a Docker or Podman container (DESIGN.md 3.2).
type Sandbox interface {
	// Command returns the command that starts argv with exactly env.
	Command(argv, env []string) (*exec.Cmd, error)
	// Kill kills the adapter and everything it started, and releases what
	// Command set up. It is called once per started command. A call during
	// another Kill returns only after that one has finished.
	Kill(cmd *exec.Cmd)
	// Start starts cmd (from Command) under the sandbox's lock and records
	// its pid, so Kill(nil) from a signal handler never reads cmd.Process
	// while cmd.Start writes it. After Kill(nil) it starts nothing.
	Start(cmd *exec.Cmd) error
	// BeginRequest marks the start of one request; OOMKilled reports only
	// OOM kills after the latest mark.
	BeginRequest()
	// Watch is called about every 250 ms while a request runs.
	Watch()
	// OOMKilled reports whether the command was killed for memory since
	// the last BeginRequest. It is asked after the adapter exited or timed
	// out, and before Kill.
	OOMKilled() bool
	// SampleMemory reports whether the runner must sample memory itself
	// (local mode); a container's cgroup enforces it instead.
	SampleMemory() bool
	// Name is "local" or the container runtime.
	Name() string
}

// Local runs the adapter on the host in its own process group with a fresh
// temporary HOME. It enforces the timeout and output caps only: processes
// that leave the group (setsid, setpgid) are not killed, memory is sampled,
// and there is no network, disk, process-count or filesystem isolation. It
// is for debugging, never for publication.
type Local struct {
	mu     sync.Mutex // Kill may come from a signal handler
	killMu sync.Mutex // held for a whole Kill
	home   string
	cmd    *exec.Cmd
	pid    int  // cmd's pid once Start returned
	closed bool // Kill(nil) ran: start nothing more
}

func (l *Local) Name() string       { return "local" }
func (l *Local) SampleMemory() bool { return true }
func (l *Local) OOMKilled() bool    { return false }
func (l *Local) BeginRequest()      {}
func (l *Local) Watch()             {}

func (l *Local) Command(argv, env []string) (*exec.Cmd, error) {
	home, err := os.MkdirTemp("", "ts-conformance-home-")
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = home
	cmd.Env = withHome(env, home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		os.RemoveAll(home)
		return nil, errClosed
	}
	l.home, l.cmd, l.pid = home, cmd, 0
	return cmd, nil
}

func (l *Local) Start(cmd *exec.Cmd) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return errClosed
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if cmd == l.cmd {
		l.pid = cmd.Process.Pid
	}
	return nil
}

// Kill kills cmd's process group, or with a nil cmd (a signal handler) the
// live command's, and removes the temporary HOME if cmd is the live
// command. The group is never sent the harness's SIGINT (Setpgid), so it
// must be killed here.
func (l *Local) Kill(cmd *exec.Cmd) {
	l.killMu.Lock()
	defer l.killMu.Unlock()
	pid, home := 0, ""
	l.mu.Lock()
	if cmd == nil {
		l.closed = true
	}
	if cmd == nil || cmd == l.cmd {
		pid, home = l.pid, l.home
		l.cmd, l.pid, l.home = nil, 0, ""
	} else {
		// A stale command of the caller's own goroutine: its HOME is its
		// working directory (Command).
		if cmd.Process != nil {
			pid = cmd.Process.Pid
		}
		if d := cmd.Dir; filepath.Dir(d) == filepath.Clean(os.TempDir()) &&
			strings.HasPrefix(filepath.Base(d), "ts-conformance-home-") {
			home = d
		}
	}
	l.mu.Unlock()
	if pid > 0 {
		// The negative pid is the whole process group. Processes that left
		// the group survive this (README: local mode can leak processes).
		syscall.Kill(-pid, syscall.SIGKILL)
	}
	if home != "" {
		os.RemoveAll(home)
	}
}

var errClosed = errors.New("sandbox: killed by a signal")

// logf reports cleanup failures; tests replace it.
var logf = func(s string) { fmt.Fprintln(os.Stderr, s) }

// withHome returns env with HOME replaced (or added).
func withHome(env []string, home string) []string {
	out := []string{}
	for _, e := range env {
		if !strings.HasPrefix(e, "HOME=") {
			out = append(out, e)
		}
	}
	return append(out, "HOME="+home)
}

// Mount is a bind mount into the container, read-only unless Writable.
type Mount struct {
	Host, Container string
	Writable        bool
}

// Container runs the adapter in a container (DESIGN.md 3.2):
//
//   - --network none; read-only root filesystem; the adapter build and any
//     other inputs mounted read-only; nothing else from the host;
//   - its own cgroup: memory.max and memory.swap.max through --memory and
//     --memory-swap, pids.max through --pids-limit; on kill the runtime
//     kills the whole cgroup, so processes that setsid or double-fork die
//     too;
//   - /work, the working directory and HOME, is a size-limited tmpfs, and
//     /tmp a small one; both are discarded with the container;
//   - non-root user, --cap-drop ALL, no-new-privileges, no environment from
//     the caller except what the harness names.
//
// The harness reads stdout and stderr itself, so their caps are the
// runner's.
type Container struct {
	Runtime     string // "docker" or "podman", looked up on PATH
	Image       string
	Mounts      []Mount
	MemoryBytes int64
	DiskBytes   int64
	Pids        int64
	// User is the uid:gid inside the container (default 65534:65534).
	User string

	// RunID labels every container of this harness process
	// (ts-conformance-run=<RunID>); default: a random nonce. Each container
	// also carries this host's name, the harness's pid and start time, and
	// its own creation time, for Sweep.
	RunID string

	mu sync.Mutex // guards name, cmd, pid, closed: Kill may come from a signal handler
	// killMu is held for a whole Kill, so that a signal handler's Kill(nil)
	// does not return, and the process exit, while another Kill has taken
	// the name and not yet removed the container.
	killMu sync.Mutex
	name   string
	cmd    *exec.Cmd // the runtime client of name
	// pid is the client pid once Start returned. Only Kill clears it, so a reused
	// pgid could be SIGKILLed in a tiny window; accepted.
	pid    int
	closed bool // Kill(nil) ran: start nothing more
	// OOM accounting (cgroup memory.events oom_kill): base is the count
	// at the last BeginRequest, seen the latest count read, hostEvents the
	// cgroup file on the host when the runtime's host is this host.
	base, seen int64
	hostEvents string
	lastWatch  time.Time
	// run executes a runtime command; tests replace it.
	run func(args ...string) ([]byte, error)
}

// runtimeTimeout bounds every runtime client call the harness makes besides
// run, so a stalled daemon or a full pids.max cannot hold up a test past its
// own timeout.
const runtimeTimeout = 5 * time.Second

func (c *Container) Name() string       { return c.Runtime }
func (c *Container) SampleMemory() bool { return false }

func (c *Container) exec(args ...string) ([]byte, error) {
	if c.run != nil {
		return c.run(args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), runtimeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Runtime, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	cmd.WaitDelay = time.Second
	return cmd.CombinedOutput()
}

// Check validates the configuration.
func (c *Container) Check() error {
	if c.Runtime != "docker" && c.Runtime != "podman" {
		return fmt.Errorf("sandbox: runtime %q is neither docker nor podman", c.Runtime)
	}
	if c.Image == "" || strings.HasPrefix(c.Image, "-") {
		return fmt.Errorf("sandbox: bad image %q", c.Image)
	}
	if c.MemoryBytes <= 0 || c.DiskBytes <= 0 || c.Pids <= 0 {
		return errors.New("sandbox: memory, disk and pids limits are required")
	}
	for _, m := range c.Mounts {
		if !path.IsAbs(m.Container) || path.Clean(m.Container) != m.Container || m.Container == "/" ||
			m.Container == "/work" || m.Container == "/tmp" || strings.ContainsAny(m.Host+m.Container, ",:=\"\x00") {
			return fmt.Errorf("sandbox: bad mount %q -> %q", m.Host, m.Container)
		}
	}
	return nil
}

// RunArgs returns the runtime arguments that start argv in a container
// named name with exactly env (HOME is set to /work).
func (c *Container) RunArgs(name string, argv, env []string) []string {
	user := c.User
	if user == "" {
		user = "65534:65534"
	}
	mem := strconv.FormatInt(c.MemoryBytes, 10)
	// No --rm: the container must outlive an OOM kill until OOMKilled has
	// read its state; Kill removes it, and Sweep any a dead harness left.
	a := []string{"run", "-i", "--name", name,
		"--label", runLabel + "=" + c.runID(),
		"--label", hostLabel + "=" + hostID(),
		"--label", pidLabel + "=" + strconv.Itoa(os.Getpid()),
		"--label", startLabel + "=" + strconv.FormatInt(harnessStart.UnixNano(), 10),
		"--label", createdLabel + "=" + strconv.FormatInt(time.Now().Unix(), 10),
		// --init: a minimal init as pid 1 reaps zombies and forwards
		// signals, so the adapter is not pid 1 with its special rules.
		"--init",
		"--network", "none",
		"--ipc", "none",
		"--read-only",
		"--memory", mem, "--memory-swap", mem,
		"--pids-limit", strconv.FormatInt(c.Pids, 10),
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--user", user,
		// /work is exec: adapters may unpack or JIT helper binaries into
		// their working directory; it is size-capped and discarded with the
		// container, and the root and mounts stay read-only. /tmp is not.
		"--tmpfs", "/work:rw,exec,nosuid,nodev,size=" + strconv.FormatInt(c.DiskBytes, 10) + ",mode=1777",
		"--tmpfs", "/tmp:rw,nosuid,nodev,size=16m,mode=1777",
		"--workdir", "/work",
		"--log-driver", "none",
	}
	for _, m := range c.Mounts {
		spec := "type=bind,src=" + m.Host + ",dst=" + m.Container
		if !m.Writable {
			spec += ",ro"
		}
		a = append(a, "--mount", spec)
	}
	for _, e := range withHome(env, "/work") {
		a = append(a, "--env", e)
	}
	a = append(a, "--", c.Image)
	return append(a, argv...)
}

func (c *Container) Command(argv, env []string) (*exec.Cmd, error) {
	if err := c.Check(); err != nil {
		return nil, err
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	name := "ts-conformance-" + c.runID() + "-" + hex.EncodeToString(b[:])
	c.base, c.seen, c.hostEvents, c.lastWatch = 0, 0, "", time.Time{}
	cmd := exec.Command(c.Runtime, c.RunArgs(name, argv, env)...)
	// The runtime client gets a minimal environment of its own; none of it
	// reaches the container, which gets only the --env values above.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	// The client is its own process group, so the harness's own signals do
	// not reach it, and killing the group never touches the harness.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, errClosed
	}
	c.name, c.cmd, c.pid = name, cmd, 0
	return cmd, nil
}

func (c *Container) Start(cmd *exec.Cmd) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errClosed
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if cmd == c.cmd {
		c.pid = cmd.Process.Pid
	}
	return nil
}

const (
	runLabel     = "ts-conformance-run"
	hostLabel    = "ts-conformance-host"
	pidLabel     = "ts-conformance-pid"
	startLabel   = "ts-conformance-start"
	createdLabel = "ts-conformance-created"
	// sweepAge: Sweep leaves younger containers alone.
	sweepAge = 10 * time.Minute
)

// harnessStart identifies this harness process together with its pid: a
// later process that reuses the pid has another start time.
var harnessStart = time.Now()

// hostID names this host in labels: its hostname and, where there are
// these, its machine id and pid namespace (two containerized harnesses with
// one hostname and image share the first two); only characters safe in a
// label value. Its pid label is only meaningful within that namespace.
// Builds before the pid namespace was added labelled Linux containers
// without it; Sweep does not remove those, so remove them once by hand,
// only while no harness run (from any host sharing the daemon) is active:
// docker rm --force $(docker ps -aq --filter label=ts-conformance-run).
func hostID() string {
	h, _ := os.Hostname()
	if b, err := os.ReadFile("/etc/machine-id"); err == nil {
		h += "." + strings.TrimSpace(string(b))
	}
	if ns, err := os.Readlink("/proc/self/ns/pid"); err == nil {
		h += "." + ns
	}
	h = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, h)
	if h == "" {
		h = "unknown"
	}
	return h
}

func (c *Container) runID() string {
	if c.RunID == "" {
		var b [6]byte
		rand.Read(b[:])
		c.RunID = hex.EncodeToString(b[:])
	}
	return c.RunID
}

func (c *Container) current() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.name
}

// oomCount reads the container cgroup's oom_kill count: from the host
// cgroup file when the runtime runs on this host, else with /bin/cat inside
// the container (by absolute path, so the adapter's PATH cannot put its own
// cat first; the root file system is read-only). It fails once the
// container is gone; callers then use the last count seen. The exec
// fallback can also fail near the memory or pids limit (exec needs a new
// process in the cgroup), so a request at the limit may miss its count;
// OOMKilled still has the runtime's own OOMKilled state.
func (c *Container) oomCount() (int64, bool) {
	name := c.current()
	if name == "" {
		return 0, false
	}
	if c.hostEvents == "" && c.run == nil {
		c.hostEvents = hostCgroupEvents(c, name)
	}
	if c.hostEvents != "" && c.hostEvents != "-" {
		if b, err := os.ReadFile(c.hostEvents); err == nil {
			c.seen = oomKills(string(b))
			return c.seen, true
		}
	}
	out, err := c.exec("exec", "--env", "PATH=/usr/bin:/bin", name, "/bin/cat", "/sys/fs/cgroup/memory.events")
	if err != nil {
		return c.seen, false
	}
	c.seen = oomKills(string(out))
	return c.seen, true
}

// hostCgroupEvents finds the container's memory.events on this host (cgroup
// v2 on Linux, runtime on this host), or returns "-".
func hostCgroupEvents(c *Container, name string) string {
	out, err := c.exec("inspect", "--format", "{{.State.Pid}} {{.Id}}", name)
	pid, id, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	if err != nil || pid == "" || pid == "0" {
		return ""
	}
	return cgroupEventsFor(pid, id)
}

// cgroupEventsFor returns the memory.events of /proc/<pid>'s cgroup if that
// cgroup path holds the container id, else "-". The pid is in the daemon's
// pid namespace; when that is not this one (a daemon in a VM or another
// namespace) /proc/<pid> is some other process, whose cgroup will not name
// the container.
func cgroupEventsFor(pid, id string) string {
	if len(id) < 12 || strings.ContainsAny(pid, "/.") {
		return "-"
	}
	b, err := os.ReadFile("/proc/" + pid + "/cgroup")
	if err != nil {
		return "-"
	}
	for _, l := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(l, "0::"); ok {
			if !strings.Contains(p, id) {
				return "-"
			}
			f := path.Join("/sys/fs/cgroup", path.Clean("/"+p), "memory.events")
			if _, err := os.Stat(f); err == nil {
				return f
			}
		}
	}
	return "-"
}

// BeginRequest records the oom_kill count before a request, so an OOM kill
// of a child during an earlier request does not relabel a later timeout.
func (c *Container) BeginRequest() {
	n, _ := c.oomCount()
	c.base = n
}

// Watch samples the count about once a second while a request runs, so a
// kill is still seen if the container is gone.
func (c *Container) Watch() {
	if time.Since(c.lastWatch) < time.Second {
		return
	}
	c.lastWatch = time.Now()
	c.oomCount()
}

// OOMKilled reports whether the runtime says the container was killed for
// memory, or its cgroup counted an OOM kill since the last BeginRequest.
func (c *Container) OOMKilled() bool {
	name := c.current()
	if name == "" {
		return false
	}
	out, err := c.exec("inspect", "--format", "{{.State.OOMKilled}}", name)
	if err == nil && strings.TrimSpace(string(out)) == "true" {
		return true
	}
	// The kernel may have killed only a child, leaving the adapter waiting
	// for it.
	n, _ := c.oomCount()
	return n > c.base
}

// oomKills reads oom_kill from a cgroup v2 memory.events file.
func oomKills(events string) int64 {
	for _, l := range strings.Split(events, "\n") {
		if v, ok := strings.CutPrefix(l, "oom_kill "); ok {
			n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			return n
		}
	}
	return 0
}

// Kill kills the container (the runtime kills its whole cgroup, so nothing
// that left the adapter's process group survives) and removes it. It is
// safe to call from a signal handler with a nil cmd. Then the runtime
// client may still be creating the container (the signal came just after
// Start returned), so Kill(nil) kills the client, waits for it to exit, and runs
// rm --force once more.
func (c *Container) Kill(cmd *exec.Cmd) {
	c.killMu.Lock()
	defer c.killMu.Unlock()
	pid := 0
	c.mu.Lock()
	name := c.name
	c.name = ""
	if cmd == nil {
		c.closed = true
	}
	if cmd == nil || cmd == c.cmd {
		pid = c.pid
		c.cmd, c.pid = nil, 0
	} else if cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	c.mu.Unlock()
	if pid > 0 {
		syscall.Kill(-pid, syscall.SIGKILL)
	}
	if name == "" {
		return
	}
	c.cleanup("kill", "--signal", "KILL", name)
	c.cleanup("rm", "--force", name)
	if cmd == nil && pid > 0 {
		// Best effort: waitGone's Wait4 races the runner's cmd.Wait, and
		// whichever reaps the client first wins; either way the client has
		// exited or the timeout passed before this second rm.
		waitGone(pid, runtimeTimeout)
		c.cleanup("rm", "--force", name)
	}
}

// cleanup runs a runtime call and logs a failure (rm of a container that
// never existed is not one).
func (c *Container) cleanup(args ...string) {
	out, err := c.exec(args...)
	msg := strings.ToLower(string(out))
	// kill of a container that already exited: docker says "is not
	// running", podman "can only kill running containers".
	exited := args[0] == "kill" && (strings.Contains(msg, "is not running") || strings.Contains(msg, "can only kill running containers"))
	if err != nil && !exited && !strings.Contains(msg, "no such container") {
		logf(fmt.Sprintf("sandbox: %s: %v: %s", capQuote(c.Runtime+" "+strings.Join(args, " ")), err,
			capQuote(strings.TrimSpace(string(out)))))
	}
}

// logCap bounds each quoted piece of a cleanup log line.
const logCap = 512

// capQuote quotes s for the log (safetext.Quote), cut to logCap bytes first.
func capQuote(s string) string {
	if len(s) > logCap {
		s = s[:logCap] + "..."
	}
	return safetext.Quote(s)
}

// waitGone reaps pid, waiting up to d. Only the signal handler uses it: the
// harness exits next, so taking the runner's Wait does not matter.
func waitGone(pid int, d time.Duration) {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var ws syscall.WaitStatus
		if p, err := syscall.Wait4(pid, &ws, syscall.WNOHANG, nil); p == pid || err != nil {
			return
		}
	}
}

// Sweep removes containers left by earlier harness processes that died
// without cleaning up (SIGKILL, crash). It removes a container labelled
// ts-conformance-run only if its host label is this host, its harness pid is
// not alive here, its harness start time is not this process's, and it was
// created more than sweepAge ago. Containers of runs on other hosts sharing
// the daemon (CI jobs on one docker.sock, a remote DOCKER_HOST) and of live
// or recent runs are left alone.
func Sweep(runtime string) { sweep(&Container{Runtime: runtime}, time.Now()) }

func sweep(c *Container, now time.Time) {
	out, err := c.exec("ps", "-a", "--filter", "label="+runLabel, "--format",
		`{{.Names}} {{.Label "`+hostLabel+`"}} {{.Label "`+pidLabel+`"}} {{.Label "`+startLabel+`"}} {{.Label "`+createdLabel+`"}}`)
	if err != nil {
		return
	}
	host, self := hostID(), strconv.FormatInt(harnessStart.UnixNano(), 10)
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) != 5 || !strings.HasPrefix(f[0], "ts-conformance-") || f[1] != host || f[3] == self {
			continue
		}
		p, err1 := strconv.Atoi(f[2])
		created, err2 := strconv.ParseInt(f[4], 10, 64)
		if err1 != nil || err2 != nil || p <= 0 || now.Sub(time.Unix(created, 0)) < sweepAge {
			continue
		}
		if p != os.Getpid() && pidDead(p) {
			c.exec("rm", "--force", f[0])
		}
	}
}

// pidDead reports whether no process has pid p; tests replace it.
var pidDead = func(p int) bool { return syscall.Kill(p, 0) == syscall.ESRCH }

// Available returns the first of docker and podman whose server answers
// within a few seconds, or "".
func Available() string {
	for _, rt := range []string{"podman", "docker"} {
		if _, err := exec.LookPath(rt); err != nil {
			continue
		}
		cmd := exec.Command(rt, "version", "--format", "{{.Server.Version}}")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
		done := make(chan error, 1)
		if err := cmd.Start(); err != nil {
			continue
		}
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			if err == nil {
				return rt
			}
		case <-time.After(10 * time.Second):
			cmd.Process.Kill()
			<-done
		}
	}
	return ""
}
