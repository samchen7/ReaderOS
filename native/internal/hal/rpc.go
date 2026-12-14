package hal

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

// The hardware service owns frontlight, battery, power, Wi-Fi and USB and
// serves them over a UNIX socket (one JSON request and one JSON reply per
// line). The UI is a client: if the UI crashes, the network configuration
// that keeps SSH reachable is untouched, and if the hardware service
// restarts, the UI simply reconnects on its next request.

type rpcRequest struct {
	Op   string `json:"op"`
	Int  int    `json:"int,omitempty"`
	Str  string `json:"str,omitempty"`
	Str2 string `json:"str2,omitempty"`
	Bool bool   `json:"bool,omitempty"`
}

type rpcReply struct {
	OK       bool      `json:"ok"`
	Err      string    `json:"err,omitempty"`
	Code     string    `json:"code,omitempty"`
	Int      int       `json:"int,omitempty"`
	Snapshot *Snapshot `json:"snapshot,omitempty"`
	Networks []Network `json:"networks,omitempty"`
}

// Server exposes a System on a UNIX socket.
type Server struct {
	Sys *System
	Sim *Sim // set when the system is simulated (enables the sim.* operations)
	Log func(format string, args ...any)
	// WifiAsked is set once a client has switched the radio or joined a
	// network: what the user chose wins over the state wanted at boot.
	WifiAsked atomic.Bool
	ln        net.Listener
	path      string
}

// Listen binds the socket (replacing a stale one).
func (s *Server) Listen(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		c.Close()
		return fmt.Errorf("another hardware service is already listening on %s", path)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600)
	s.ln, s.path = ln, path
	return nil
}

// Serve handles clients until the listener is closed.
func (s *Server) Serve() error {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return err
		}
		go s.handle(conn)
	}
}

// Close stops the server.
func (s *Server) Close() {
	if s.ln != nil {
		s.ln.Close()
		_ = os.Remove(s.path)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	enc := json.NewEncoder(conn)
	for sc.Scan() {
		var req rpcRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			_ = enc.Encode(rpcReply{Err: "bad request"})
			continue
		}
		rep := s.dispatch(req)
		if rep.Err != "" && s.Log != nil {
			s.Log("op %s failed: %s", req.Op, rep.Err)
		}
		if enc.Encode(rep) != nil {
			return
		}
	}
}

// suspendOnce is held while the device is being suspended.
var suspendOnce sync.Mutex

func (s *Server) dispatch(req rpcRequest) (rep rpcReply) {
	defer func() {
		if r := recover(); r != nil {
			rep = rpcReply{Err: fmt.Sprint("hardware adapter panic: ", r)}
		}
	}()
	done := func(err error) rpcReply {
		if err != nil {
			code := ""
			if errors.Is(err, ErrWifiAuth) {
				code = "wifi-auth"
			}
			return rpcReply{Err: err.Error(), Code: code}
		}
		return rpcReply{OK: true}
	}
	missing := rpcReply{Err: "capability not available on this device", Code: "unavailable"}
	sys := s.Sys
	switch req.Op {
	case "ping":
		return rpcReply{OK: true}
	case "snapshot":
		snap := sys.Snapshot()
		return rpcReply{OK: true, Snapshot: &snap}
	case "frontlight.set":
		if sys.Frontlight == nil {
			return missing
		}
		return done(sys.Frontlight.Set(req.Int))
	case "wifi.enable":
		if sys.Wifi == nil {
			return missing
		}
		s.WifiAsked.Store(true)
		return done(sys.Wifi.SetEnabled(req.Bool))
	case "wifi.scan":
		if sys.Wifi == nil {
			return missing
		}
		nets, err := sys.Wifi.Scan()
		rep := done(err)
		rep.Networks = nets
		return rep
	case "wifi.connect":
		if sys.Wifi == nil {
			return missing
		}
		s.WifiAsked.Store(true)
		return done(sys.Wifi.Connect(req.Str, req.Str2))
	case "wifi.disconnect":
		if sys.Wifi == nil {
			return missing
		}
		return done(sys.Wifi.Disconnect())
	case "usb.set":
		if sys.USB == nil {
			return missing
		}
		return done(sys.USB.SetMode(req.Str))
	case "power.suspend":
		if sys.Power == nil {
			return missing
		}
		// One at a time: a second request while the first is still on its
		// way into (or out of) suspend would put the device to sleep again
		// right after it woke up.
		if !suspendOnce.TryLock() {
			return rpcReply{Err: "a suspend is already under way"}
		}
		defer suspendOnce.Unlock()
		return done(sys.Power.Suspend())
	case "power.shutdown":
		if sys.Power == nil {
			return missing
		}
		return done(sys.Power.Shutdown())
	case "power.reboot":
		if sys.Power == nil {
			return missing
		}
		return done(sys.Power.Reboot())
	case "sim.wake":
		if s.Sim == nil {
			return missing
		}
		s.Sim.Wake()
		return rpcReply{OK: true}
	}
	return rpcReply{Err: "unknown operation " + req.Op}
}

// Client talks to the hardware service. Each call opens its own connection,
// so a restarted service is picked up automatically.
type Client struct {
	Path string
	mu   sync.Mutex
}

// ErrUnavailable means the hardware service cannot be reached.
var ErrUnavailable = errors.New("hardware service is not reachable")

func (c *Client) call(req rpcRequest, timeout time.Duration) (rpcReply, error) {
	conn, err := net.DialTimeout("unix", c.Path, 2*time.Second)
	if err != nil {
		return rpcReply{}, ErrUnavailable
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return rpcReply{}, ErrUnavailable
	}
	var rep rpcReply
	if err := json.NewDecoder(bufio.NewReader(conn)).Decode(&rep); err != nil {
		return rpcReply{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if !rep.OK {
		if rep.Code == "wifi-auth" {
			return rep, ErrWifiAuth
		}
		return rep, errors.New(rep.Err)
	}
	return rep, nil
}

// Ping checks that the service answers.
func (c *Client) Ping() error { _, err := c.call(rpcRequest{Op: "ping"}, 3*time.Second); return err }

// Snapshot reads the whole hardware state in one round trip.
func (c *Client) Snapshot() (Snapshot, error) {
	rep, err := c.call(rpcRequest{Op: "snapshot"}, 10*time.Second)
	if err != nil || rep.Snapshot == nil {
		return Snapshot{}, err
	}
	return *rep.Snapshot, nil
}

func (c *Client) SetFrontlight(level int) error {
	_, err := c.call(rpcRequest{Op: "frontlight.set", Int: level}, 8*time.Second)
	return err
}
func (c *Client) WifiEnable(on bool) error {
	_, err := c.call(rpcRequest{Op: "wifi.enable", Bool: on}, 40*time.Second)
	return err
}
func (c *Client) WifiScan() ([]Network, error) {
	rep, err := c.call(rpcRequest{Op: "wifi.scan"}, 30*time.Second)
	return rep.Networks, err
}
func (c *Client) WifiConnect(ssid, pass string) error {
	_, err := c.call(rpcRequest{Op: "wifi.connect", Str: ssid, Str2: pass}, 90*time.Second)
	return err
}
func (c *Client) WifiDisconnect() error {
	_, err := c.call(rpcRequest{Op: "wifi.disconnect"}, 10*time.Second)
	return err
}
func (c *Client) USBSetMode(mode string) error {
	_, err := c.call(rpcRequest{Op: "usb.set", Str: mode}, 40*time.Second)
	return err
}

// Suspend returns after the device woke up.
func (c *Client) Suspend() error {
	_, err := c.call(rpcRequest{Op: "power.suspend"}, 7*24*time.Hour)
	return err
}
func (c *Client) Shutdown() error {
	_, err := c.call(rpcRequest{Op: "power.shutdown"}, 40*time.Second)
	return err
}
func (c *Client) Reboot() error {
	_, err := c.call(rpcRequest{Op: "power.reboot"}, 40*time.Second)
	return err
}

// SimWake ends a simulated suspend (tests only).
func (c *Client) SimWake() error {
	_, err := c.call(rpcRequest{Op: "sim.wake"}, 3*time.Second)
	return err
}
