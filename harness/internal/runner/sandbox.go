package runner

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// A Sandbox starts the adapter process and kills it with everything it
// started. Local runs the adapter as a process group on the host; Container
// runs it in a Docker or Podman container (DESIGN.md 3.2).
type Sandbox interface {
	// Command returns the command that starts argv with exactly env.
	Command(argv, env []string) (*exec.Cmd, error)
	// Kill kills the adapter and everything it started, and releases what
	// Command set up. It is called once per started command.
	Kill(cmd *exec.Cmd)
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
	home string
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
	l.home = home
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = home
	cmd.Env = withHome(env, home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, nil
}

func (l *Local) Kill(cmd *exec.Cmd) {
	if cmd.Process != nil {
		// The negative pid is the whole process group. Processes that left
		// the group survive this (README: local mode can leak processes).
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if l.home != "" {
		os.RemoveAll(l.home)
		l.home = ""
	}
}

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

// Mount is a read-only bind mount into the container.
type Mount struct {
	Host, Container string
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
	// (ts-conformance-run=<RunID>) for Sweep; default: the harness's pid.
	RunID string

	mu   sync.Mutex // guards name: Kill may come from a signal handler
	name string
	// OOM accounting (cgroup memory.events oom_kill): base is the count
	// at the last BeginRequest, seen the latest count read, hostEvents the
	// cgroup file on the host when the runtime's host is this host.
	base, seen int64
	hostEvents string
	lastWatch  time.Time
	// run executes a runtime command; tests replace it.
	run func(args ...string) ([]byte, error)
}

func (c *Container) Name() string       { return c.Runtime }
func (c *Container) SampleMemory() bool { return false }

func (c *Container) exec(args ...string) ([]byte, error) {
	if c.run != nil {
		return c.run(args...)
	}
	cmd := exec.Command(c.Runtime, args...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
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
	a := []string{"run", "-i", "--rm", "--name", name,
		"--label", runLabel + "=" + c.runID(),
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
		a = append(a, "--mount", "type=bind,src="+m.Host+",dst="+m.Container+",ro")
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
	c.mu.Lock()
	c.name = "ts-conformance-" + c.runID() + "-" + hex.EncodeToString(b[:])
	name := c.name
	c.mu.Unlock()
	c.base, c.seen, c.hostEvents, c.lastWatch = 0, 0, "", time.Time{}
	cmd := exec.Command(c.Runtime, c.RunArgs(name, argv, env)...)
	// The runtime client gets a minimal environment of its own; none of it
	// reaches the container, which gets only the --env values above.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	// The client is its own process group, so the harness's own signals do
	// not reach it, and killing the group never touches the harness.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, nil
}

const runLabel = "ts-conformance-run"

func (c *Container) runID() string {
	if c.RunID == "" {
		c.RunID = strconv.Itoa(os.Getpid())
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
// container is gone; callers then use the last count seen.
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
	out, err := c.exec("inspect", "--format", "{{.State.Pid}}", name)
	pid := strings.TrimSpace(string(out))
	if err != nil || pid == "" || pid == "0" {
		return ""
	}
	b, err := os.ReadFile("/proc/" + pid + "/cgroup")
	if err != nil {
		return "-"
	}
	for _, l := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(l, "0::"); ok {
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
// kill is still seen after the container (--rm) is gone.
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
// safe to call from a signal handler with a nil cmd.
func (c *Container) Kill(cmd *exec.Cmd) {
	c.mu.Lock()
	name := c.name
	c.name = ""
	c.mu.Unlock()
	if name != "" {
		c.exec("kill", "--signal", "KILL", name)
		c.exec("rm", "--force", name)
	}
	if cmd != nil && cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// Sweep removes containers left by earlier harness processes that died
// without cleaning up (SIGKILL, crash): every container labelled
// ts-conformance-run whose harness pid (in its name) is not alive. A
// concurrent run on this host keeps its containers.
func Sweep(runtime string) {
	c := &Container{Runtime: runtime}
	out, err := c.exec("ps", "-a", "--filter", "label="+runLabel, "--format", "{{.Names}}")
	if err != nil {
		return
	}
	for _, n := range strings.Fields(string(out)) {
		rest, ok := strings.CutPrefix(n, "ts-conformance-")
		pid, _, ok2 := strings.Cut(rest, "-")
		p, err := strconv.Atoi(pid)
		if !ok || !ok2 || err != nil || p <= 0 {
			continue
		}
		if p != os.Getpid() && syscall.Kill(p, 0) == syscall.ESRCH {
			c.exec("rm", "--force", n)
		}
	}
}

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
