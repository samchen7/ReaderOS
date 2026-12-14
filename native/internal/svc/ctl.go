package svc

import (
	"bufio"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"readeros/internal/hal"
	"readeros/internal/ui"
)

// CtlRequest is one command on the UI's control socket. The socket is how
// the supervisor's health check, `readeros status`, the deployment checks
// and the tests look into the running UI. It is a local UNIX socket: nothing
// listens on the network.
type CtlRequest struct {
	Cmd  string `json:"cmd"` // ping | state | hits | rescan | scan-hold | screenshot | tap | key | swipe | export-notes | quit
	X    int    `json:"x,omitempty"`
	Y    int    `json:"y,omitempty"`
	X2   int    `json:"x2,omitempty"`
	Y2   int    `json:"y2,omitempty"`
	ID   string `json:"id,omitempty"`
	Key  string `json:"key,omitempty"`
	Path string `json:"path,omitempty"`
}

// CtlReply answers a CtlRequest.
type CtlReply struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// AppInfo is the answer to "ping".
type AppInfo struct {
	Version    string          `json:"version"`
	Pid        int             `json:"pid"`
	Role       string          `json:"role"` // "app" or "recovery-ui"
	UptimeSec  int             `json:"uptimeSec"`
	Display    hal.DisplayInfo `json:"display"`
	Inputs     []string        `json:"inputs"`
	Hardware   bool            `json:"hardware"` // hardware service reachable
	Books      int             `json:"books"`
	RSSKB      int             `json:"rssKb"`
	State      ui.State        `json:"state"`
	Platform   string          `json:"platform"`
	BooksDir   string          `json:"booksDir"`
	ExportsDir string          `json:"exportsDir"`
	// RealInputs counts touches and key presses that came from the input
	// devices (not from the control socket) since the UI started: proof that
	// a person can operate the screen.
	RealInputs int `json:"realInputs"`
}

// CtlServer serves the control socket.
type CtlServer struct {
	ln     net.Listener
	path   string
	Handle func(CtlRequest) CtlReply
}

// ListenCtl binds the socket, replacing a stale one.
func ListenCtl(path string, handle func(CtlRequest) CtlReply) (*CtlServer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if conn, err := net.DialTimeout("unix", path, 300*time.Millisecond); err == nil {
		conn.Close()
		return nil, errors.New("control socket " + path + " is in use by another process")
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(path, 0o600)
	s := &CtlServer{ln: ln, path: path, Handle: handle}
	go s.serve()
	return s, nil
}

func (s *CtlServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go func() {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
			line, err := bufio.NewReaderSize(conn, 1<<16).ReadBytes('\n')
			if err != nil && len(line) == 0 {
				return
			}
			var req CtlRequest
			rep := CtlReply{}
			if err := json.Unmarshal(line, &req); err != nil {
				rep.Error = "bad request"
			} else {
				rep = s.Handle(req)
			}
			out, _ := json.Marshal(rep)
			_, _ = conn.Write(append(out, '\n'))
		}()
	}
}

// Close stops the server and removes the socket.
func (s *CtlServer) Close() {
	s.ln.Close()
	_ = os.Remove(s.path)
}

// CtlCall sends one request.
func CtlCall(path string, req CtlRequest, timeout time.Duration) (CtlReply, error) {
	var rep CtlReply
	conn, err := net.DialTimeout("unix", path, min(timeout, 2*time.Second))
	if err != nil {
		return rep, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	out, _ := json.Marshal(req)
	if _, err := conn.Write(append(out, '\n')); err != nil {
		return rep, err
	}
	line, err := bufio.NewReaderSize(conn, 1<<20).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return rep, err
	}
	if err := json.Unmarshal(line, &rep); err != nil {
		return rep, err
	}
	if !rep.OK {
		return rep, errors.New(rep.Error)
	}
	return rep, nil
}

// PingApp asks the running UI for its state.
func PingApp(l Layout, timeout time.Duration) (AppInfo, error) {
	var info AppInfo
	rep, err := CtlCall(l.AppSocket(), CtlRequest{Cmd: "ping"}, timeout)
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(rep.Data, &info)
}

// mergedInput feeds the UI from the real input devices and from the control
// socket (tests, remote checks).
type mergedInput struct {
	ch   chan hal.InputEvent
	real hal.Input
	// presses from the devices; with countInjected (simulated platform only,
	// for tests) also those from the control socket
	realPresses   atomic.Int64
	countInjected bool
}

func newMergedInput(real hal.Input) *mergedInput {
	m := &mergedInput{ch: make(chan hal.InputEvent, 256), real: real}
	if real != nil {
		go func() {
			for ev := range real.Events() {
				if countsAsUse(ev) {
					m.realPresses.Add(1)
				}
				m.ch <- ev
			}
		}()
	}
	return m
}

// countsAsUse tells whether an event shows that a person can operate the
// screen: a touch or a page key. The power key does not: it also works on a
// device whose touch panel does not reach this program.
func countsAsUse(ev hal.InputEvent) bool {
	return ev.Kind == hal.TouchDown || (ev.Kind == hal.KeyDown && ev.Key != hal.KeyPower)
}

// Diag describes the real input devices (nil on the simulated platform).
func (m *mergedInput) Diag() []hal.DeviceStats {
	if d, ok := m.real.(hal.InputDiag); ok {
		return d.Diag()
	}
	return nil
}

// RealPresses is the number of touches and page key presses seen from the
// devices.
func (m *mergedInput) RealPresses() int { return int(m.realPresses.Load()) }

func (m *mergedInput) Events() <-chan hal.InputEvent { return m.ch }
func (m *mergedInput) Close() error {
	if m.real != nil {
		return m.real.Close()
	}
	return nil
}
func (m *mergedInput) inject(ev hal.InputEvent) {
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	select {
	case m.ch <- ev:
		if m.countInjected && countsAsUse(ev) {
			m.realPresses.Add(1)
		}
	default:
	}
}

// toPhysical converts logical screen coordinates to panel coordinates.
func toPhysical(x, y int, info hal.DisplayInfo, rot int) (int, int) {
	switch rot {
	case 90:
		return info.PhysW - 1 - y, x
	case 180:
		return info.PhysW - 1 - x, info.PhysH - 1 - y
	case 270:
		return y, info.PhysH - 1 - x
	}
	return x, y
}
