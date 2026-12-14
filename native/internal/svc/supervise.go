package svc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Command describes one start of a supervised process.
type Command struct {
	Path     string
	Args     []string
	Env      []string // extra environment (KEY=value)
	Mode     string   // "normal" or "recovery"
	PreStart func() error
}

// Spec configures a supervisor.
type Spec struct {
	Name    string
	Command func() (Command, error) // evaluated before every start
	Health  func() error            // nil: "the process is alive" is all we know

	StartTimeout   time.Duration // the health check must pass this soon after a start
	HealthEvery    time.Duration
	HealthFailures int // consecutive failed checks before the process is restarted
	MinBackoff     time.Duration
	MaxBackoff     time.Duration
	StableAfter    time.Duration // a run this long resets the failure counter
	StopGrace      time.Duration // between SIGTERM and SIGKILL

	// CrashLimit consecutive failures in normal mode trigger OnCrashLoop
	// (0 = keep restarting forever).
	CrashLimit  int
	OnCrashLoop func(failures int, lastError string)
	// OnExit is told about every exit (code -1: killed by the supervisor).
	OnExit func(cmd Command, code int, requested bool)
	// OnRestartRequest is called when a restart was requested from outside.
	OnRestartRequest func()

	// ChildOnly signals just the supervised process instead of its whole
	// process group. The SSH server needs this: stopping or restarting the
	// listener must not kill the sessions that are already open.
	ChildOnly bool

	StatePath string
	PidPath   string
	Log       *Log
	Out       io.Writer
}

// State is published by a supervisor for `readeros status` and the scripts.
type State struct {
	Service       string `json:"service"`
	SupervisorPid int    `json:"supervisorPid"`
	ChildPid      int    `json:"childPid"`
	Mode          string `json:"mode"`
	Phase         string `json:"phase"` // starting | running | backoff | stopped
	Healthy       bool   `json:"healthy"`
	Starts        int    `json:"starts"`
	Failures      int    `json:"failures"` // consecutive
	TotalFailures int    `json:"totalFailures"`
	LastStart     string `json:"lastStart,omitempty"`
	LastExit      string `json:"lastExit,omitempty"`
	LastExitCode  int    `json:"lastExitCode"`
	LastError     string `json:"lastError,omitempty"`
	Version       string `json:"version"`
	UpdatedAt     string `json:"updatedAt"`
}

// Supervisor keeps one process running.
type Supervisor struct {
	Spec    Spec
	mu      sync.Mutex
	st      State
	restart chan struct{}
	lock    *os.File
}

// NewSupervisor fills in defaults.
func NewSupervisor(spec Spec) *Supervisor {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&spec.StartTimeout, 45*time.Second)
	def(&spec.HealthEvery, 10*time.Second)
	def(&spec.MinBackoff, time.Second)
	def(&spec.MaxBackoff, 30*time.Second)
	def(&spec.StableAfter, 60*time.Second)
	def(&spec.StopGrace, 5*time.Second)
	if spec.HealthFailures <= 0 {
		spec.HealthFailures = 3
	}
	if spec.Out == nil {
		spec.Out = io.Discard
	}
	return &Supervisor{Spec: spec, st: State{Service: spec.Name, SupervisorPid: os.Getpid(), Phase: "stopped", Version: Version}, restart: make(chan struct{}, 1)}
}

// RequestRestart restarts the supervised process (SIGHUP does the same).
func (s *Supervisor) RequestRestart() {
	select {
	case s.restart <- struct{}{}:
	default:
	}
}

// State returns a copy of the current state.
func (s *Supervisor) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st
}

func (s *Supervisor) update(fn func(*State)) {
	s.mu.Lock()
	fn(&s.st)
	s.st.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	st := s.st
	s.mu.Unlock()
	if s.Spec.StatePath == "" {
		return
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	tmp := s.Spec.StatePath + ".tmp"
	_ = os.MkdirAll(filepath.Dir(s.Spec.StatePath), 0o755)
	if os.WriteFile(tmp, append(data, '\n'), 0o644) == nil {
		_ = os.Rename(tmp, s.Spec.StatePath)
	}
}

func (s *Supervisor) logf(format string, args ...any) {
	if s.Spec.Log != nil {
		s.Spec.Log.Info("supervisor", fmt.Sprintf(format, args...), "service", s.Spec.Name)
	}
}

// ErrAlreadyRunning means another supervisor owns this service.
var ErrAlreadyRunning = errors.New("a supervisor for this service is already running")

// acquire takes the single-instance lock and writes the pid file.
func (s *Supervisor) acquire() error {
	if s.Spec.PidPath == "" {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(s.Spec.PidPath), 0o755)
	f, err := os.OpenFile(s.Spec.PidPath+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return ErrAlreadyRunning
	}
	s.lock = f
	return os.WriteFile(s.Spec.PidPath, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
}

func (s *Supervisor) release() {
	if s.lock != nil {
		_ = os.Remove(s.Spec.PidPath)
		s.lock.Close()
		s.lock = nil
	}
}

func killGroup(pid int, sig syscall.Signal) {
	if pid <= 0 {
		return
	}
	if err := syscall.Kill(-pid, sig); err != nil {
		_ = syscall.Kill(pid, sig)
	}
}

// stop ends the child: SIGTERM, then SIGKILL after the grace period.
func (s *Supervisor) stop(pid int, exited <-chan error) {
	kill := killGroup
	if s.Spec.ChildOnly {
		kill = func(pid int, sig syscall.Signal) { _ = syscall.Kill(pid, sig) }
	}
	kill(pid, syscall.SIGTERM)
	select {
	case <-exited:
		return
	case <-time.After(s.Spec.StopGrace):
	}
	kill(pid, syscall.SIGKILL)
	select {
	case <-exited:
	case <-time.After(3 * time.Second):
	}
}

// killStale ends a process left behind by a supervisor that was killed
// (SIGKILL, out of memory): two user interfaces must never draw on the same
// screen, and a stale SSH listener would keep the port from the new one.
func (s *Supervisor) killStale() {
	if s.Spec.StatePath == "" {
		return
	}
	old, err := ReadState(s.Spec.StatePath)
	if err != nil || old.ChildPid <= 0 || old.SupervisorPid == os.Getpid() || !Alive(old.ChildPid) {
		return
	}
	// Guard against a recycled pid: only a ReaderOS process is signalled.
	// /proc first: BusyBox ps does not understand -p on every device.
	var args string
	if data, rerr := os.ReadFile("/proc/" + strconv.Itoa(old.ChildPid) + "/cmdline"); rerr == nil {
		args = string(data)
	} else if out, perr := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(old.ChildPid)).Output(); perr == nil {
		args = string(out)
	}
	if !strings.Contains(args, "readeros") && !strings.Contains(args, "dropbear") {
		return
	}
	s.logf("%s: ending pid %d left behind by an earlier supervisor", s.Spec.Name, old.ChildPid)
	kill := killGroup
	if s.Spec.ChildOnly {
		kill = func(pid int, sig syscall.Signal) { _ = syscall.Kill(pid, sig) }
	}
	kill(old.ChildPid, syscall.SIGTERM)
	for i := 0; i < 30 && Alive(old.ChildPid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if Alive(old.ChildPid) {
		kill(old.ChildPid, syscall.SIGKILL)
		time.Sleep(200 * time.Millisecond)
	}
}

type outcome struct {
	code      int
	err       string
	requested bool // stop or restart was asked for: not a failure
	stopping  bool
}

// Run supervises until the context is cancelled.
func (s *Supervisor) Run(ctx context.Context) error {
	if err := s.acquire(); err != nil {
		return err
	}
	defer s.release()
	s.killStale()
	failures := 0
	backoff := s.Spec.MinBackoff
	for ctx.Err() == nil {
		select { // a restart request with nothing running is already fulfilled
		case <-s.restart:
			if s.Spec.OnRestartRequest != nil {
				s.Spec.OnRestartRequest()
			}
		default:
		}
		started := time.Now()
		cmd, out := s.runOnce(ctx)
		ran := time.Since(started)
		if s.Spec.OnExit != nil {
			s.Spec.OnExit(cmd, out.code, out.requested)
		}
		if out.stopping {
			break
		}
		if out.requested || (out.code == 0 && out.err == "") {
			// asked for from outside, or the process restarted itself on purpose
			failures, backoff = 0, s.Spec.MinBackoff
			s.update(func(st *State) { st.Failures = 0; st.Phase = "backoff"; st.ChildPid = 0; st.Healthy = false })
			if !sleepCtx(ctx, 200*time.Millisecond, nil) {
				break
			}
			continue
		}
		if ran >= s.Spec.StableAfter {
			failures, backoff = 0, s.Spec.MinBackoff
		}
		failures++
		s.update(func(st *State) {
			st.Failures = failures
			st.TotalFailures++
			st.Phase = "backoff"
			st.ChildPid = 0
			st.Healthy = false
			st.LastError = out.err
		})
		s.logf("%s failed (%s) after %s; consecutive failures: %d", s.Spec.Name, out.err, ran.Round(time.Millisecond), failures)
		if s.Spec.CrashLimit > 0 && failures >= s.Spec.CrashLimit && cmd.Mode != "recovery" && s.Spec.OnCrashLoop != nil {
			s.logf("%s is crash-looping, taking the fallback path", s.Spec.Name)
			s.Spec.OnCrashLoop(failures, out.err)
			failures, backoff = 0, s.Spec.MinBackoff
			s.update(func(st *State) { st.Failures = 0 })
			continue
		}
		if !sleepCtx(ctx, backoff, s.restart) {
			break
		}
		backoff = min(backoff*2, s.Spec.MaxBackoff)
	}
	s.update(func(st *State) { st.Phase = "stopped"; st.ChildPid = 0; st.Healthy = false })
	return nil
}

// sleepCtx waits; it returns false when the context ended. A value on wake
// ends the wait early (the value is left for the caller's next loop).
func sleepCtx(ctx context.Context, d time.Duration, wake chan struct{}) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	case v := <-wake:
		select {
		case wake <- v:
		default:
		}
		return true
	}
}

func (s *Supervisor) runOnce(ctx context.Context) (Command, outcome) {
	cmd, err := s.Spec.Command()
	if err != nil {
		return cmd, outcome{code: -1, err: "cannot prepare: " + err.Error()}
	}
	if cmd.Mode == "" {
		cmd.Mode = "normal"
	}
	if cmd.PreStart != nil {
		if err := cmd.PreStart(); err != nil {
			s.logf("%s pre-start: %v", s.Spec.Name, err) // not fatal: try to start anyway
		}
	}
	child := exec.Command(cmd.Path, cmd.Args...)
	child.Env = append(os.Environ(), cmd.Env...)
	child.Stdout, child.Stderr = s.Spec.Out, s.Spec.Out
	child.SysProcAttr = childAttr(s.Spec.ChildOnly)
	if err := child.Start(); err != nil {
		return cmd, outcome{code: -1, err: "cannot start " + cmd.Path + ": " + err.Error()}
	}
	pid := child.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	now := time.Now()
	s.update(func(st *State) {
		st.ChildPid, st.Mode, st.Phase, st.Healthy = pid, cmd.Mode, "starting", false
		st.Starts++
		st.LastStart = now.UTC().Format(time.RFC3339)
	})
	s.logf("%s started (pid %d, mode %s)", s.Spec.Name, pid, cmd.Mode)

	finish := func(waitErr error) outcome {
		code := 0
		msg := ""
		if waitErr != nil {
			code = -1
			msg = waitErr.Error()
			var ee *exec.ExitError
			if errors.As(waitErr, &ee) {
				code = ee.ExitCode()
			}
		}
		s.update(func(st *State) {
			st.LastExit = time.Now().UTC().Format(time.RFC3339)
			st.LastExitCode = code
			st.ChildPid = 0
			st.Healthy = false
		})
		return outcome{code: code, err: msg}
	}
	kill := func(reason string, requested, stopping bool) outcome {
		s.logf("%s: stopping pid %d (%s)", s.Spec.Name, pid, reason)
		s.stop(pid, exited)
		s.update(func(st *State) {
			st.LastExit = time.Now().UTC().Format(time.RFC3339)
			st.LastExitCode = -1
			st.ChildPid = 0
			st.Healthy = false
		})
		return outcome{code: -1, err: reason, requested: requested, stopping: stopping}
	}

	healthy := false
	misses := 0
	startDeadline := now.Add(s.Spec.StartTimeout)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var nextCheck time.Time
	for {
		select {
		case <-ctx.Done():
			return cmd, kill("supervisor is stopping", true, true)
		case <-s.restart:
			if s.Spec.OnRestartRequest != nil {
				s.Spec.OnRestartRequest()
			}
			return cmd, kill("restart requested", true, false)
		case err := <-exited:
			out := finish(err)
			if out.err == "" && out.code == 0 {
				s.logf("%s exited normally", s.Spec.Name)
			} else if out.err == "" {
				out.err = fmt.Sprintf("exit code %d", out.code)
			}
			if !healthy && out.code != 0 && out.err == "" {
				out.err = "exited before becoming healthy"
			}
			return cmd, out
		case t := <-tick.C:
			if t.Before(nextCheck) {
				continue
			}
			var herr error
			if s.Spec.Health != nil {
				herr = s.Spec.Health()
			} else if t.Sub(now) < time.Second {
				continue // give a process without health check a second to fail
			}
			if !healthy {
				if herr == nil {
					healthy = true
					s.update(func(st *State) { st.Phase, st.Healthy, st.LastError = "running", true, "" })
					s.logf("%s is healthy after %s", s.Spec.Name, time.Since(now).Round(time.Millisecond))
					nextCheck = t.Add(s.Spec.HealthEvery)
				} else if t.After(startDeadline) {
					return cmd, kill(fmt.Sprintf("start timeout after %s: %v", s.Spec.StartTimeout, herr), false, false)
				}
				continue
			}
			nextCheck = t.Add(s.Spec.HealthEvery)
			if herr == nil {
				if misses > 0 {
					s.update(func(st *State) { st.Healthy = true })
				}
				misses = 0
				continue
			}
			misses++
			s.update(func(st *State) { st.Healthy = false; st.LastError = herr.Error() })
			nextCheck = t.Add(s.Spec.HealthEvery / 3)
			if misses >= s.Spec.HealthFailures {
				return cmd, kill(fmt.Sprintf("health check failed %d times: %v", misses, herr), false, false)
			}
		}
	}
}

// ReadState loads the published state of a service.
func ReadState(path string) (State, error) {
	var st State
	data, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(data, &st)
}

// Alive reports whether a process exists.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
