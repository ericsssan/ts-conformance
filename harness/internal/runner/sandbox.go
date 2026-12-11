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
	// OOMKilled reports whether the last command was killed for memory. It
	// is asked after the adapter exited and before Kill.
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

	name string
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
			m.Container == "/work" || m.Container == "/tmp" || strings.ContainsAny(m.Host+m.Container, ",:\x00") {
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
	a := []string{"run", "-i", "--name", name,
		"--network", "none",
		"--read-only",
		"--memory", mem, "--memory-swap", mem,
		"--pids-limit", strconv.FormatInt(c.Pids, 10),
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--user", user,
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
	c.name = "ts-conformance-" + hex.EncodeToString(b[:])
	cmd := exec.Command(c.Runtime, c.RunArgs(c.name, argv, env)...)
	// The runtime client gets a minimal environment of its own; none of it
	// reaches the container, which gets only the --env values above.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	// The client is its own process group, so the harness's own signals do
	// not reach it, and killing the group never touches the harness.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, nil
}

// OOMKilled asks the runtime whether the container was killed for memory.
func (c *Container) OOMKilled() bool {
	if c.name == "" {
		return false
	}
	out, err := c.exec("inspect", "--format", "{{.State.OOMKilled}}", c.name)
	if err == nil && strings.TrimSpace(string(out)) == "true" {
		return true
	}
	// The kernel may have killed only a child, leaving the adapter waiting
	// for it: ask the container's own cgroup how many OOM kills it saw.
	out, err = c.exec("exec", c.name, "cat", "/sys/fs/cgroup/memory.events")
	return err == nil && oomKills(string(out)) > 0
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
// that left the adapter's process group survives) and removes it.
func (c *Container) Kill(cmd *exec.Cmd) {
	if c.name != "" {
		c.exec("kill", "--signal", "KILL", c.name)
		c.exec("rm", "--force", c.name)
		c.name = ""
	}
	if cmd != nil && cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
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
