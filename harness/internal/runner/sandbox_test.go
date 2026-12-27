package runner

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestContainerArgs(t *testing.T) {
	c := &Container{Runtime: "podman", Image: "alpine:latest", MemoryBytes: 1 << 30, DiskBytes: 1 << 20, Pids: 64,
		Mounts: []Mount{{Host: "/h/build", Container: "/adapter"}, {Host: "/h/out", Container: "/out", Writable: true}}}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	a := strings.Join(c.RunArgs("n1", []string{"/adapter/run", "--x"}, []string{"PATH=/bin", "HOME=/Users/me"}), " ")
	for _, want := range []string{"--network none", "--read-only", "--memory 1073741824 --memory-swap 1073741824",
		"--pids-limit 64", "run -i --name n1 --label ts-conformance-run=", "--label ts-conformance-host=", "--label ts-conformance-pid=", "--label ts-conformance-start=", "--label ts-conformance-created=", "--init", "--ipc none", "--cap-drop ALL", "--security-opt no-new-privileges", "--user 65534:65534",
		"--tmpfs /work:rw,exec,nosuid,nodev,size=1048576,mode=1777", "type=bind,src=/h/build,dst=/adapter,ro", "type=bind,src=/h/out,dst=/out --env",
		"--env PATH=/bin --env HOME=/work", "-- alpine:latest /adapter/run --x"} {
		if !strings.Contains(a, want) {
			t.Errorf("missing %q in %s", want, a)
		}
	}
	if strings.Contains(a, "--rm") {
		t.Error("--rm would remove an OOM-killed container before its state is read")
	}
	if strings.Contains(a, "/Users/me") {
		t.Error("caller's HOME passed into the container")
	}
	for name, bad := range map[string]*Container{
		"runtime": {Runtime: "sh", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1},
		"image":   {Runtime: "docker", Image: "--privileged", MemoryBytes: 1, DiskBytes: 1, Pids: 1},
		"limits":  {Runtime: "docker", Image: "x"},
		"mount":   {Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1, Mounts: []Mount{{Host: "/a", Container: "/work"}}},
		"equals":  {Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1, Mounts: []Mount{{Host: "/a=b", Container: "/b"}}},
		"quote":   {Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1, Mounts: []Mount{{Host: "/a\"", Container: "/b"}}},
		"comma":   {Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1, Mounts: []Mount{{Host: "/a,rw", Container: "/b"}}},
	} {
		if bad.Check() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestOOMKills(t *testing.T) {
	if oomKills("low 0\nhigh 0\nmax 3\noom 1\noom_kill 2\n") != 2 || oomKills("") != 0 {
		t.Error("oomKills")
	}
}

// TestContainerOOMBase: an OOM kill counted during an earlier request does
// not make a later request's timeout an oom; cat runs by absolute path.
func TestContainerOOMBase(t *testing.T) {
	count, gone := "oom_kill 1\n", false
	var calls []string
	c := &Container{Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1,
		run: func(a ...string) ([]byte, error) {
			calls = append(calls, strings.Join(a, " "))
			switch {
			case a[0] == "inspect":
				return []byte("false\n"), nil
			case a[0] == "exec" && gone:
				return nil, os.ErrNotExist
			case a[0] == "exec":
				return []byte(count), nil
			}
			return nil, nil
		}}
	if _, err := c.Command([]string{"/a"}, nil); err != nil {
		t.Fatal(err)
	}
	c.BeginRequest()
	if c.OOMKilled() {
		t.Error("earlier oom_kill relabelled this request")
	}
	if !slices.Contains(calls, "exec --env PATH=/usr/bin:/bin "+c.name+" /bin/cat /sys/fs/cgroup/memory.events") {
		t.Errorf("calls %q", calls)
	}
	count = "oom_kill 2\n"
	c.Watch()
	gone = true // removed by now: the last count seen still tells
	if !c.OOMKilled() {
		t.Error("oom kill during this request missed")
	}
}

func TestContainerKill(t *testing.T) {
	var calls []string
	c := &Container{Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1,
		run: func(a ...string) ([]byte, error) {
			calls = append(calls, strings.Join(a, " "))
			return []byte("true\n"), nil
		}}
	cmd, err := c.Command([]string{"/a"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	name := c.name
	if !c.OOMKilled() {
		t.Error("OOMKilled")
	}
	c.Kill(cmd)
	if !slices.Contains(calls, "kill --signal KILL "+name) || !slices.Contains(calls, "rm --force "+name) {
		t.Errorf("calls %q", calls)
	}
}

// TestContainerSandbox runs a real container. It needs docker or podman
// and the alpine image; set TS_CONFORMANCE_CONTAINER_TEST=1 to run it.
func TestContainerSandbox(t *testing.T) {
	if os.Getenv("TS_CONFORMANCE_CONTAINER_TEST") == "" {
		t.Skip("set TS_CONFORMANCE_CONTAINER_TEST=1 to run (needs docker or podman and alpine:latest)")
	}
	rt := Available()
	if rt == "" {
		t.Fatal("TS_CONFORMANCE_CONTAINER_TEST is set but no docker or podman server answers")
	}
	script := `while read -r line; do
case "$line" in
*probe*)
  touch /x 2>/dev/null && ro=writable || ro=readonly
  nets=$(ls /sys/class/net | tr '\n' ' ')
  wget -q -T 2 -O /dev/null http://1.1.1.1 2>/dev/null && net=online || net=offline
  echo "$line" >/work/req && w=work-ok
  printf '{"test":"probe","status":"ok","results":[{"id":"q1","type":"%s|%s|%s|%s|uid=%s|home=%s"}]}\n' "$ro" "$nets" "$net" "$w" "$(id -u)" "$HOME" ;;
*escape*)
  setsid sh -c 'sleep 3600' & sleep 3600 ;;
*oom*)
  tail /dev/zero ;;
esac
done`
	c := &Container{Runtime: rt, Image: "docker.io/library/alpine@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc", MemoryBytes: 64 << 20, DiskBytes: 1 << 20, Pids: 32}
	l := lim
	l.Timeout = 20 * time.Second
	r, err := New([]string{"sh", "-c", script}, c, Env("/usr/sbin:/usr/bin:/sbin:/bin"), l)
	if err != nil {
		t.Fatal(err)
	}
	r.lim.LineBytes = 1 << 16
	defer r.Close()
	q := &Request{Test: "probe", Files: []File{{Name: "/a.ts", Text: "x"}}, Queries: []Query{{ID: "q1", File: "/a.ts", Start: 0, End: 1, Text: "x"}}}
	o, err := r.Run(q)
	if err != nil || o.Status != "ok" {
		t.Fatalf("%+v %v", o, err)
	}
	got := *o.Answers["q1"].Type
	t.Log(got)
	for _, want := range []string{"readonly|lo |offline|work-ok|uid=65534|home=/work"} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}

	// setsid escapes the process group but not the cgroup.
	r.lim.Timeout = 5 * time.Second
	q.Test = "escape"
	o, _ = r.Run(q)
	if o.Status != "timeout" {
		t.Errorf("escape: %+v", o)
	}
	out, _ := exec.Command(rt, "ps", "-a", "--filter", "label="+runLabel+"="+c.runID(), "--format", "{{.Names}}").Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("containers left after kill: %s", out)
	}

	r.lim.Timeout = 20 * time.Second
	q.Test = "oom"
	o, _ = r.Run(q)
	if o.Status != "oom" {
		t.Errorf("oom: %+v", o)
	}
}

// TestSweep: only an old container of a dead harness on this host, from
// another harness start, is removed; foreign-host, young, live and this
// process's containers stay.
func TestSweep(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	old, young := "999000", "999900"
	host, self := hostID(), strconv.FormatInt(harnessStart.UnixNano(), 10)
	ps := strings.Join([]string{
		"ts-conformance-a-1 " + host + " 41 7 " + old,            // removed
		"ts-conformance-b-1 otherhost 41 7 " + old,               // other host
		"ts-conformance-c-1 " + host + " 41 7 " + young,          // young
		"ts-conformance-d-1 " + host + " 42 7 " + old,            // pid alive
		"ts-conformance-e-1 " + host + " 41 " + self + " " + old, // this process
		"ts-conformance-f-1 " + host + " 41 7",                   // no created label
		"other-g " + host + " 41 7 " + old,
	}, "\n")
	defer func(f func(int) bool) { pidDead = f }(pidDead)
	pidDead = func(p int) bool { return p == 41 }
	var rm []string
	c := &Container{Runtime: "docker", run: func(a ...string) ([]byte, error) {
		switch a[0] {
		case "ps":
			return []byte(ps), nil
		case "rm":
			rm = append(rm, a[len(a)-1])
		}
		return nil, nil
	}}
	sweep(c, now)
	if !slices.Equal(rm, []string{"ts-conformance-a-1"}) {
		t.Errorf("removed %q", rm)
	}
}

// TestCgroupEventsFor: a /proc/<pid>/cgroup whose path does not name the
// container (pid from another namespace) is not used.
func TestCgroupEventsFor(t *testing.T) {
	pid := strconv.Itoa(os.Getpid())
	if got := cgroupEventsFor(pid, strings.Repeat("ab", 32)); got != "-" {
		t.Errorf("own cgroup accepted for a container: %q", got)
	}
	if cgroupEventsFor("../1", strings.Repeat("ab", 32)) != "-" || cgroupEventsFor(pid, "x") != "-" {
		t.Error("bad pid or id accepted")
	}
}

// TestLocalKillNil: Kill(nil), as from a signal handler, kills the live
// command's process group and removes its HOME.
func TestLocalKillNil(t *testing.T) {
	l := &Local{}
	cmd, err := l.Command([]string{"/bin/sh", "-c", "sleep 60 & wait"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	home := l.home
	if err := l.Start(cmd); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	l.Kill(nil)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("process group not killed")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Error("HOME not removed")
	}
	l.Kill(nil) // nothing live: no panic
}

// TestKillStaleAndClosed: Kill of a stale command keeps the live HOME, and
// after Kill(nil) Command refuses and the container's rm runs.
func TestKillStaleAndClosed(t *testing.T) {
	l := &Local{}
	stale, err := l.Command([]string{"true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Command([]string{"true"}, nil); err != nil {
		t.Fatal(err)
	}
	home := l.home
	l.Kill(stale)
	if _, err := os.Stat(home); err != nil {
		t.Errorf("live HOME removed: %v", err)
	}
	os.RemoveAll(stale.Dir)
	l.Kill(nil)
	if _, err := os.Stat(home); err == nil {
		t.Error("HOME kept after Kill(nil)")
	}
	if _, err := l.Command([]string{"true"}, nil); err == nil {
		t.Error("Command after Kill(nil)")
	}

	var calls []string
	c := &Container{Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1,
		run: func(a ...string) ([]byte, error) { calls = append(calls, a[0]); return nil, nil }}
	if _, err := c.Command([]string{"a"}, nil); err != nil {
		t.Fatal(err)
	}
	c.Kill(nil)
	if strings.Join(calls, " ") != "kill rm" {
		t.Errorf("calls %v", calls)
	}
	if _, err := c.Command([]string{"a"}, nil); err == nil {
		t.Error("Command after Kill(nil)")
	}
}

// TestLocalKillStaleHome: killing a stale command removes its own HOME.
func TestLocalKillStaleHome(t *testing.T) {
	l := &Local{}
	stale, err := l.Command([]string{"/bin/true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	live, err := l.Command([]string{"/bin/true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	l.Kill(stale)
	if _, err := os.Stat(stale.Dir); !os.IsNotExist(err) {
		t.Errorf("stale HOME %s kept: %v", stale.Dir, err)
	}
	if _, err := os.Stat(live.Dir); err != nil {
		t.Errorf("live HOME removed: %v", err)
	}
	l.Kill(live)
}

// TestLocalStartKillRace: Kill(nil) from another goroutine (a signal
// handler) while Start runs either stops Start from starting the command or
// kills it, and never reads cmd.Process unsynchronised (go test -race).
func TestLocalStartKillRace(t *testing.T) {
	for i := 0; i < 20; i++ {
		l := &Local{}
		cmd, err := l.Command([]string{"/bin/sleep", "30"}, []string{"PATH=/bin"})
		if err != nil {
			t.Fatal(err)
		}
		started := make(chan error, 1)
		go func() { started <- l.Start(cmd) }()
		l.Kill(nil)
		if err := <-started; err != nil {
			if !errors.Is(err, errClosed) {
				t.Fatal(err)
			}
			continue
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			t.Fatal("Kill(nil) during Start left the command running")
		}
		os.RemoveAll(cmd.Dir)
	}
}

func TestCleanupLogQuoted(t *testing.T) {
	var got string
	old := logf
	logf = func(s string) { got = s }
	defer func() { logf = old }()
	c := &Container{Runtime: "docker", run: func(a ...string) ([]byte, error) {
		return []byte("\x1b[31m" + strings.Repeat("x", 2000)), os.ErrPermission
	}}
	c.cleanup("rm", "--force", "n")
	if strings.ContainsRune(got, 0x1b) || len(got) > 700 || !strings.Contains(got, `"docker rm --force n"`) {
		t.Errorf("log line %q", got)
	}
}

// TestContainerKillNil: Kill(nil) kills the started runtime client and
// removes the container, and Start refuses afterwards.
func TestContainerKillNil(t *testing.T) {
	var calls []string
	c := &Container{Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1,
		run: func(a ...string) ([]byte, error) { calls = append(calls, strings.Join(a, " ")); return nil, nil }}
	if _, err := c.Command([]string{"/a"}, nil); err != nil {
		t.Fatal(err)
	}
	name := c.name
	cmd := exec.Command("/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.cmd = cmd
	if err := c.Start(cmd); err != nil {
		t.Fatal(err)
	}
	c.Kill(nil)
	// SIGKILL is asynchronous: poll for up to 1 s before calling it a failure.
	var ws syscall.WaitStatus
	for deadline := time.Now().Add(time.Second); ; time.Sleep(10 * time.Millisecond) {
		p, err := syscall.Wait4(cmd.Process.Pid, &ws, syscall.WNOHANG, nil)
		if err == syscall.EINTR {
			continue
		}
		if p != 0 || err == syscall.ECHILD {
			break // reaped here, or already by waitGone
		}
		if err != nil {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatal("client still running 1 s after Kill(nil)")
		}
	}
	if !slices.Contains(calls, "rm --force "+name) {
		t.Errorf("calls %v", calls)
	}
	if err := c.Start(exec.Command("/bin/true")); !errors.Is(err, errClosed) {
		t.Errorf("Start after Kill(nil): %v", err)
	}
}

// TestKillWaitsForKill: the signal handler's Kill(nil) does not return while
// another Kill is still removing the container.
func TestKillWaitsForKill(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	removed := false
	c := &Container{Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1}
	c.run = func(args ...string) ([]byte, error) {
		switch args[0] {
		case "kill":
			close(entered)
			<-release
		case "rm":
			removed = true
		}
		return nil, nil
	}
	cmd, err := c.Command([]string{"a"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	go c.Kill(cmd)
	<-entered
	done := make(chan struct{})
	go func() { c.Kill(nil); close(done) }()
	select {
	case <-done:
		t.Fatal("Kill(nil) returned during another Kill")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	<-done
	if !removed {
		t.Error("not removed")
	}
}
