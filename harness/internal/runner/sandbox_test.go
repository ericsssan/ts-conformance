package runner

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestContainerArgs(t *testing.T) {
	c := &Container{Runtime: "podman", Image: "alpine:latest", MemoryBytes: 1 << 30, DiskBytes: 1 << 20, Pids: 64,
		Mounts: []Mount{{Host: "/h/build", Container: "/adapter"}}}
	if err := c.Check(); err != nil {
		t.Fatal(err)
	}
	a := strings.Join(c.RunArgs("n1", []string{"/adapter/run", "--x"}, []string{"PATH=/bin", "HOME=/Users/me"}), " ")
	for _, want := range []string{"--network none", "--read-only", "--memory 1073741824 --memory-swap 1073741824",
		"--pids-limit 64", "--cap-drop ALL", "--security-opt no-new-privileges", "--user 65534:65534",
		"--tmpfs /work:rw,exec,nosuid,nodev,size=1048576,mode=1777", "type=bind,src=/h/build,dst=/adapter,ro",
		"--env PATH=/bin --env HOME=/work", "-- alpine:latest /adapter/run --x"} {
		if !strings.Contains(a, want) {
			t.Errorf("missing %q in %s", want, a)
		}
	}
	if strings.Contains(a, "/Users/me") {
		t.Error("caller's HOME passed into the container")
	}
	for name, bad := range map[string]*Container{
		"runtime": {Runtime: "sh", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1},
		"image":   {Runtime: "docker", Image: "--privileged", MemoryBytes: 1, DiskBytes: 1, Pids: 1},
		"limits":  {Runtime: "docker", Image: "x"},
		"mount":   {Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1, Mounts: []Mount{{"/a", "/work"}}},
		"comma":   {Runtime: "docker", Image: "x", MemoryBytes: 1, DiskBytes: 1, Pids: 1, Mounts: []Mount{{"/a,rw", "/b"}}},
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
	c := &Container{Runtime: rt, Image: "docker.io/library/alpine:latest", MemoryBytes: 64 << 20, DiskBytes: 1 << 20, Pids: 32}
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
	out, _ := exec.Command(rt, "ps", "-a", "--filter", "name=ts-conformance-", "--format", "{{.Names}}").Output()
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
