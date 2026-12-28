// Package runner drives one adapter over the protocol of DESIGN.md 3.2: the
// harness starts the adapter once, writes one JSON request line per test
// variant to its stdin and reads one JSON reply line from its stdout.
//
// The adapter is started by a Sandbox: a Container (docker or podman with
// --network none, read-only mounts, cgroup memory and pids limits, tmpfs
// scratch; killing it kills its whole cgroup) or Local (debugging only).
// Limits are enforced from outside the adapter, per test:
//
//   - timeout: the container, or locally the process group, is killed;
//   - memory: the container's cgroup memory.max; locally the process
//     group's resident set is sampled, an approximation;
//   - stdout: at most StdoutBytes per test and LineBytes per line, counted
//     by the harness as it reads; output after a reply is never read as the
//     next reply;
//   - stderr: the first StderrBytes per test are kept for the log, the rest
//     is read and dropped. stderr is drained concurrently, so which test a
//     line written just before a reply is filed under is best effort.
//
// After any limit, a protocol error or a crash the adapter is killed and
// started again for the next test, up to MaxConsecutiveFailures in a row.
// The command is an argv list run without a shell, and options reach the
// adapter only as JSON string values, checked against an option table.
package runner

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ericsssan/ts-conformance/harness/internal/config"
	"github.com/ericsssan/ts-conformance/harness/internal/score"
)

// Limits are the per-test limits (harness.toml).
type Limits struct {
	Timeout     time.Duration
	MemoryBytes int64
	StdoutBytes int64
	LineBytes   int64
	StderrBytes int64
	// MaxConsecutiveFailures stops the run after this many tests in a row
	// end with the adapter killed (crash, timeout, oom, output-limit,
	// protocol-error), instead of restarting it for every remaining test.
	// 0 means no limit.
	MaxConsecutiveFailures int
}

// ErrTooManyFailures is returned by Run, with the outcome of the test that
// reached Limits.MaxConsecutiveFailures.
var ErrTooManyFailures = errors.New("runner: too many consecutive adapter failures")

// Request is one protocol request (DESIGN.md 3.2).
type Request struct {
	Test     string            `json:"test"`
	Options  map[string]string `json:"options"`
	Files    []File            `json:"files"`
	Symlinks map[string]string `json:"symlinks,omitempty"`
	Queries  []Query           `json:"queries"`
}

// File is one file of a test. Lib files have no text: the adapter reads them
// from the pinned lib files it is given.
type File struct {
	Name string `json:"name"`
	Text string `json:"text,omitempty"`
	Lib  bool   `json:"lib,omitempty"`
}

// Query is one span query. It never carries the reference type.
type Query struct {
	ID    string `json:"id"`
	File  string `json:"file"`
	Start int    `json:"start"`
	End   int    `json:"end"`
	Line  int    `json:"line"`
	Text  string `json:"text"`
}

// Reply is one protocol reply.
type Reply struct {
	Test    string         `json:"test"`
	Status  string         `json:"status"`
	Results []score.Result `json:"results"`
}

// Outcome is the harness's view of one test.
type Outcome struct {
	Status  string
	Answers map[string]score.Answer
	// Detail says why a harness status was given (empty for ok).
	Detail string
	// Stderr is the adapter's stderr during this test, up to the cap.
	Stderr []byte
}

// Statuses an adapter may report.
var adapterStatuses = map[string]bool{
	score.StatusOK: true, score.StatusCrash: true, score.StatusParseError: true, score.StatusUnsupportedOptions: true,
}

var optionName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ValidateRequest checks what the harness is about to send: option names
// are lower-case identifiers, option values are strings without NUL or line
// breaks, and every file and query path is an absolute virtual path without
// a `..` segment, NUL or backslash. Values are sent as JSON strings and never
// reach a shell.
func ValidateRequest(r *Request) error {
	if r.Test == "" {
		return errors.New("request without a test name")
	}
	for k, v := range r.Options {
		if !optionName.MatchString(k) {
			return fmt.Errorf("%s: bad option name %q", r.Test, k)
		}
		if err := checkOption(k, v); err != nil {
			return fmt.Errorf("%s: %w", r.Test, err)
		}
	}
	for _, f := range r.Files {
		if err := CheckPath(f.Name); err != nil {
			return fmt.Errorf("%s: %w", r.Test, err)
		}
	}
	for from, to := range r.Symlinks {
		if err := CheckPath(from); err != nil {
			return fmt.Errorf("%s: %w", r.Test, err)
		}
		if err := CheckPath(to); err != nil {
			return fmt.Errorf("%s: %w", r.Test, err)
		}
	}
	for _, q := range r.Queries {
		if err := CheckPath(q.File); err != nil {
			return fmt.Errorf("%s: %w", r.Test, err)
		}
	}
	return nil
}

// CheckPath accepts an absolute virtual POSIX path with no `..` segment, NUL
// byte or backslash (DESIGN.md 3.2).
func CheckPath(p string) error {
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\x00\\") {
		return fmt.Errorf("invalid path %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return fmt.Errorf("invalid path %q", p)
		}
	}
	return nil
}

// Runner holds one adapter process, restarted as needed.
type Runner struct {
	argv   []string
	env    []string
	lim    Limits
	sb     Sandbox
	sample func(pgid int) (int64, error)
	fails  int
	// Restarts counts adapter restarts, LeftoverRestarts those caused by
	// output the adapter wrote after its reply.
	Restarts, LeftoverRestarts int

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	stderr *capBuffer
	exited chan struct{}
}

// New returns a runner for the adapter command argv (no shell), started by
// sb (nil: Local) with exactly the environment env plus a fresh HOME.
func New(argv []string, sb Sandbox, env []string, lim Limits) (*Runner, error) {
	if len(argv) == 0 {
		return nil, errors.New("runner: empty adapter command")
	}
	if lim.Timeout <= 0 || lim.MemoryBytes <= 0 || lim.StdoutBytes <= 0 || lim.LineBytes <= 0 || lim.StderrBytes < 0 {
		return nil, fmt.Errorf("runner: bad limits %+v", lim)
	}
	if sb == nil {
		sb = &Local{}
	}
	return &Runner{argv: argv, env: env, lim: lim, sb: sb, sample: groupRSS}, nil
}

func (r *Runner) start() error {
	env := r.env
	if env == nil {
		env = []string{}
	}
	cmd, err := r.sb.Command(r.argv, env)
	if err != nil {
		return err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		r.sb.Kill(cmd)
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		r.sb.Kill(cmd)
		return err
	}
	errp, err := cmd.StderrPipe()
	if err != nil {
		r.sb.Kill(cmd)
		return err
	}
	if err := r.sb.Start(cmd); err != nil {
		r.sb.Kill(cmd)
		return fmt.Errorf("runner: start %s: %w", r.argv[0], err)
	}
	r.cmd, r.stdin = cmd, in
	r.stdout = bufio.NewReaderSize(out, 64<<10)
	// The copier gets its own buffer and channel: after a restart r.stderr
	// and r.exited belong to the next adapter.
	stderr, exited := &capBuffer{max: r.lim.StderrBytes}, make(chan struct{})
	r.stderr, r.exited = stderr, exited
	go func() {
		io.Copy(stderr, errp)
		close(exited)
	}()
	return nil
}

// Close kills the adapter's process group.
func (r *Runner) Close() {
	r.kill()
}

func (r *Runner) kill() {
	if r.cmd == nil {
		return
	}
	r.sb.Kill(r.cmd)
	r.stdin.Close()
	r.cmd.Wait()
	// Wait closed the stderr pipe; let the copier finish before a restart.
	<-r.exited
	r.cmd = nil
	r.Restarts++
}

type readResult struct {
	line []byte
	err  error
}

var errOutputLimit = errors.New("output limit")

// Run sends one request and returns the outcome. A request that fails
// validation is never sent; it is an error of the harness's input.
func (r *Runner) Run(req *Request) (*Outcome, error) {
	if err := ValidateRequest(req); err != nil {
		return nil, err
	}
	line, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	line = append(line, '\n')
	ids := make([]string, len(req.Queries))
	for i, q := range req.Queries {
		ids[i] = q.ID
	}
	if r.cmd != nil && r.stdout.Buffered() > 0 {
		// Output after the last reply: it would be read as this test's
		// reply, so start a fresh adapter instead.
		r.kill()
		r.LeftoverRestarts++
	}
	if r.cmd == nil {
		if err := r.start(); err != nil {
			return nil, err
		}
	}
	r.stderr.reset()
	r.sb.BeginRequest()
	o := r.run(req, line, ids)
	if o.Status == score.StatusOK || adapterStatuses[o.Status] && o.Status != score.StatusCrash {
		r.fails = 0
		return o, nil
	}
	r.fails++
	if r.lim.MaxConsecutiveFailures > 0 && r.fails >= r.lim.MaxConsecutiveFailures {
		return o, fmt.Errorf("%w (%d in a row, last %s)", ErrTooManyFailures, r.fails, o.Status)
	}
	return o, nil
}

func (r *Runner) run(req *Request, line []byte, ids []string) *Outcome {

	done := make(chan readResult, 1)
	go func() {
		if _, err := r.stdin.Write(line); err != nil {
			done <- readResult{err: fmt.Errorf("writing the request: %w", err)}
			return
		}
		l, err := readLine(r.stdout, r.lim.LineBytes, r.lim.StdoutBytes)
		done <- readResult{l, err}
	}()

	timer := time.NewTimer(r.lim.Timeout)
	defer timer.Stop()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	fail := func(status, detail string) *Outcome {
		r.kill()
		<-done
		return r.outcome(ids, status, detail)
	}
	for {
		select {
		case <-timer.C:
			if r.sb.OOMKilled() {
				return fail(score.StatusOOM, "killed by the memory cap (cgroup memory.max)")
			}
			return fail(score.StatusTimeout, fmt.Sprintf("no reply within %v", r.lim.Timeout))
		case <-tick.C:
			if !r.sb.SampleMemory() {
				r.sb.Watch()
				continue
			}
			if rss, err := r.sample(r.cmd.Process.Pid); err == nil && rss > r.lim.MemoryBytes {
				return fail(score.StatusOOM, fmt.Sprintf("resident set %d bytes over the %d cap", rss, r.lim.MemoryBytes))
			}
		case res := <-done:
			if errors.Is(res.err, errOutputLimit) {
				r.kill()
				return r.outcome(ids, score.StatusOutputLimit, res.err.Error())
			}
			if res.err != nil {
				status, detail := score.StatusCrash, "adapter gave no reply: "+res.err.Error()
				// Let the process finish exiting so the runtime can say
				// whether its cgroup ran out of memory.
				select {
				case <-r.exited:
				case <-time.After(2 * time.Second):
				}
				if r.sb.OOMKilled() {
					status, detail = score.StatusOOM, "killed by the memory cap (cgroup memory.max)"
				}
				r.kill()
				return r.outcome(ids, status, detail)
			}
			o, ok := r.parse(req.Test, ids, res.line)
			if ok && r.stdout.Buffered() > 0 {
				o, ok = r.outcome(ids, score.StatusProtocolError, "output after the reply line"), false
			}
			if !ok {
				r.kill()
			}
			return o
		}
	}
}

func (r *Runner) outcome(ids []string, status, detail string) *Outcome {
	a := make(map[string]score.Answer, len(ids))
	for _, id := range ids {
		a[id] = score.Answer{Reason: status}
	}
	return &Outcome{Status: status, Answers: a, Detail: detail, Stderr: r.stderr.bytes()}
}

// parse checks one reply line. ok is false on a protocol error, after which
// the adapter is restarted.
func (r *Runner) parse(test string, ids []string, line []byte) (*Outcome, bool) {
	rep, err := decodeReply(line, len(ids))
	if err != nil {
		return r.outcome(ids, score.StatusProtocolError, "invalid reply: "+err.Error()), false
	}
	if rep.Test != test {
		return r.outcome(ids, score.StatusProtocolError, fmt.Sprintf("reply for test %q, asked %q", rep.Test, test)), false
	}
	if !adapterStatuses[rep.Status] {
		return r.outcome(ids, score.StatusProtocolError, fmt.Sprintf("unknown status %q", rep.Status)), false
	}
	if rep.Status != score.StatusOK {
		if len(rep.Results) != 0 {
			return r.outcome(ids, score.StatusProtocolError, "results with status "+rep.Status), false
		}
		return r.outcome(ids, rep.Status, ""), true
	}
	ans, status, err := score.ApplyResults(ids, rep.Results)
	if err != nil {
		return r.outcome(ids, status, err.Error()), false
	}
	return &Outcome{Status: status, Answers: ans, Stderr: r.stderr.bytes()}, true
}

func decodeReply(line []byte, maxResults int) (Reply, error) {
	var rep Reply
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	tok, err := dec.Token()
	if err != nil {
		return Reply{}, err
	}
	if tok != json.Delim('{') {
		return Reply{}, errors.New("reply must be a JSON object")
	}
	seenResults := false
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return Reply{}, err
		}
		name := key.(string) // Token returns a string for an object key.
		switch {
		case strings.EqualFold(name, "test"):
			err = dec.Decode(&rep.Test)
		case strings.EqualFold(name, "status"):
			err = dec.Decode(&rep.Status)
		case strings.EqualFold(name, "results"):
			if seenResults {
				return Reply{}, errors.New("duplicate results field")
			}
			seenResults = true
			rep.Results, err = decodeResults(dec, maxResults)
		default:
			return Reply{}, fmt.Errorf("unknown field %q", name)
		}
		if err != nil {
			return Reply{}, err
		}
	}
	if _, err := dec.Token(); err != nil {
		return Reply{}, err
	}
	if len(bytes.Trim(line[dec.InputOffset():], " \t\r\n")) > 0 {
		return Reply{}, errors.New("unexpected data after reply object")
	}
	return rep, nil
}

func decodeResults(dec *json.Decoder, maxResults int) ([]score.Result, error) {
	tok, err := dec.Token()
	if err != nil || tok == nil { // null is an empty result list
		return nil, err
	}
	if tok != json.Delim('[') {
		return nil, errors.New("results must be an array or null")
	}
	var results []score.Result
	for dec.More() {
		// Check before decoding another result or growing the slice.
		if len(results) == maxResults {
			return nil, fmt.Errorf("more results than queries (%d)", maxResults)
		}
		var result score.Result
		if err := dec.Decode(&result); err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	_, err = dec.Token()
	return results, err
}

// readLine reads one '\n'-terminated line of at most lineMax bytes (newline
// excluded), reading no more than totalMax bytes.
func readLine(br *bufio.Reader, lineMax, totalMax int64) ([]byte, error) {
	limit := min(lineMax, totalMax)
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		line = append(line, chunk...)
		n := int64(len(line))
		if len(line) > 0 && line[len(line)-1] == '\n' {
			n--
		}
		if n > limit {
			return nil, fmt.Errorf("%w: reply line passes %d bytes", errOutputLimit, limit)
		}
		if err == nil {
			return line[:len(line)-1], nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return nil, err
		}
	}
}

// capBuffer keeps the first max bytes written to it and drops the rest.
type capBuffer struct {
	mu  sync.Mutex
	max int64
	b   []byte
}

func (c *capBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.max - int64(len(c.b)); room > 0 {
		c.b = append(c.b, p[:min(int64(len(p)), room)]...)
	}
	return len(p), nil
}

func (c *capBuffer) reset() {
	c.mu.Lock()
	c.b = nil
	c.mu.Unlock()
}

func (c *capBuffer) bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.b...)
}

// groupRSS sums the resident set size of every process in process group
// pgid, from ps (Linux and macOS).
func groupRSS(pgid int) (int64, error) {
	out, err := exec.Command("ps", "-A", "-o", "pgid=,rss=").Output()
	if err != nil {
		return 0, err
	}
	var total int64
	for _, l := range strings.Split(string(out), "\n") {
		var g, kb int64
		if n, _ := fmt.Sscan(l, &g, &kb); n == 2 && g == int64(pgid) {
			total += kb << 10
		}
	}
	return total, nil
}

// Env returns the minimal environment an adapter gets: PATH and LC_ALL,
// never the caller's whole environment. The sandbox adds a fresh HOME.
func Env(path string) []string {
	return []string{"PATH=" + path, "LC_ALL=C"}
}

// LimitsFrom converts harness.toml limits.
func LimitsFrom(c config.Limits) Limits {
	return Limits{Timeout: time.Duration(c.TimeoutSeconds) * time.Second, MemoryBytes: c.MemoryBytes,
		StdoutBytes: c.StdoutBytes, LineBytes: c.StdoutLineBytes, StderrBytes: c.StderrBytes,
		MaxConsecutiveFailures: int(c.MaxConsecutiveFailures)}
}
