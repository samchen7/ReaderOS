// Package pdf talks to the readeros-pdf helper process (MuPDF).
//
// The renderer lives in its own process: a damaged PDF can only crash the
// helper, which is restarted transparently, and all renderer memory goes back
// to the system when the client is closed.
package pdf

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Char is one character of a page with its box in normalized page coordinates.
// A line break is a Char with R == '\n' and an empty box.
type Char struct {
	R              rune
	X0, Y0, X1, Y1 float32
}

// Client drives one helper process. It is safe for concurrent use; requests
// are serialized.
type Client struct {
	Helper  string        // path of the helper binary
	Timeout time.Duration // per request watchdog

	mu       sync.Mutex
	cmd      *exec.Cmd
	in       io.WriteCloser
	out      *bufio.Reader
	path     string // currently opened document
	pages    int
	Restarts int // number of times the helper had to be restarted
}

// HelperPath locates the helper: $READEROS_PDF_HELPER, next to the running
// binary, or ../runtime relative to it (the release layout).
func HelperPath() string {
	if p := os.Getenv("READEROS_PDF_HELPER"); p != "" {
		return p
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, c := range []string{filepath.Join(dir, "readeros-pdf"), filepath.Join(dir, "..", "runtime", "readeros-pdf")} {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	return "readeros-pdf"
}

// New returns a client; the helper starts on first use.
func New(helper string) *Client {
	if helper == "" {
		helper = HelperPath()
	}
	return &Client{Helper: helper, Timeout: 40 * time.Second}
}

func (c *Client) start() error {
	cmd := exec.Command(c.Helper)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("cannot start PDF helper %s: %w", c.Helper, err)
	}
	c.cmd, c.in, c.out = cmd, in, bufio.NewReaderSize(out, 1<<16)
	return nil
}

func (c *Client) kill() {
	if c.cmd != nil {
		_ = c.in.Close()
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
		c.cmd = nil
	}
}

// errHelper marks transport failures (helper died or hung), as opposed to
// errors the helper reported itself.
type errHelper struct{ err error }

func (e errHelper) Error() string { return "PDF helper failed: " + e.err.Error() }

// request sends one command and reads the "ok ..." line. payload, if not nil,
// is called with the fields after "ok" to read binary data.
func (c *Client) request(cmd string, body []byte, payload func(fields []string, r *bufio.Reader) error) error {
	if c.cmd == nil {
		if err := c.start(); err != nil {
			return errHelper{err}
		}
	}
	timer := time.AfterFunc(c.Timeout, func() {
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
	})
	defer timer.Stop()
	if _, err := io.WriteString(c.in, cmd+"\n"); err != nil {
		c.kill()
		return errHelper{err}
	}
	if body != nil {
		if _, err := c.in.Write(body); err != nil {
			c.kill()
			return errHelper{err}
		}
	}
	line, err := c.out.ReadString('\n')
	if err != nil {
		c.kill()
		return errHelper{err}
	}
	line = strings.TrimRight(line, "\n")
	if strings.HasPrefix(line, "err ") {
		return errors.New(strings.TrimPrefix(line, "err "))
	}
	if !strings.HasPrefix(line, "ok") {
		c.kill()
		return errHelper{fmt.Errorf("unexpected reply %q", line)}
	}
	if payload != nil {
		if err := payload(strings.Fields(line)[1:], c.out); err != nil {
			c.kill()
			return errHelper{err}
		}
	}
	return nil
}

// do runs a request; if the helper died it is restarted, the document is
// reopened and the request is tried once more.
func (c *Client) do(cmd string, payload func([]string, *bufio.Reader) error) error {
	err := c.request(cmd, nil, payload)
	var he errHelper
	if errors.As(err, &he) && c.path != "" {
		c.Restarts++
		if oerr := c.openLocked(c.path); oerr != nil {
			return err
		}
		err = c.request(cmd, nil, payload)
	}
	return err
}

func atoi(s string) int {
	n := 0
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return -1
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

func (c *Client) openLocked(path string) error {
	pages := 0
	err := c.request(fmt.Sprintf("open %d", len(path)), []byte(path), func(f []string, _ *bufio.Reader) error {
		if len(f) < 1 || atoi(f[0]) <= 0 {
			return errors.New("bad open reply")
		}
		pages = atoi(f[0])
		return nil
	})
	if err != nil {
		c.path, c.pages = "", 0
		return err
	}
	c.path, c.pages = path, pages
	return nil
}

// Open loads a document and returns its page count.
func (c *Client) Open(path string) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	err := c.openLocked(path)
	var he errHelper
	if errors.As(err, &he) { // helper could not start or died: one retry
		c.Restarts++
		err = c.openLocked(path)
	}
	return c.pages, err
}

// Pages is the page count of the open document.
func (c *Client) Pages() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pages
}

// Meta returns the title and author from the document information.
func (c *Client) Meta() (title, author string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	err = c.do("meta", func(f []string, r *bufio.Reader) error {
		if len(f) < 1 || atoi(f[0]) < 0 {
			return errors.New("bad meta reply")
		}
		buf := make([]byte, atoi(f[0]))
		if _, err := io.ReadFull(r, buf); err != nil {
			return err
		}
		parts := strings.SplitN(string(buf), "\n", 3)
		if len(parts) >= 2 {
			title, author = strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		}
		return nil
	})
	return
}

// PageSize returns the size of a page in PDF points.
func (c *Client) PageSize(page int) (w, h float64, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	err = c.do(fmt.Sprintf("size %d", page), func(f []string, _ *bufio.Reader) error {
		if len(f) < 2 || atoi(f[0]) <= 0 || atoi(f[1]) <= 0 {
			return errors.New("bad size reply")
		}
		w, h = float64(atoi(f[0]))/1000, float64(atoi(f[1]))/1000
		return nil
	})
	return
}

// Render draws a page as 8-bit gray, scaled to the given pixel width.
func (c *Client) Render(page, width int) (*image.Gray, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var img *image.Gray
	err := c.do(fmt.Sprintf("render %d %d", page, width), func(f []string, r *bufio.Reader) error {
		if len(f) < 3 {
			return errors.New("bad render reply")
		}
		w, h, n := atoi(f[0]), atoi(f[1]), atoi(f[2])
		if w <= 0 || h <= 0 || n != w*h {
			return errors.New("bad render size")
		}
		img = image.NewGray(image.Rect(0, 0, w, h))
		_, err := io.ReadFull(r, img.Pix)
		return err
	})
	return img, err
}

// RenderRegion draws one part of a page: r is given in the pixels of the
// page rendered width wide. An enlarged page is drawn one screen at a time,
// so the memory needed does not grow with the enlargement.
func (c *Client) RenderRegion(page, width int, r image.Rectangle) (*image.Gray, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var img *image.Gray
	err := c.do(fmt.Sprintf("region %d %d %d %d %d %d", page, width, r.Min.X, r.Min.Y, r.Dx(), r.Dy()), func(f []string, rd *bufio.Reader) error {
		if len(f) < 3 {
			return errors.New("bad render reply")
		}
		w, h, n := atoi(f[0]), atoi(f[1]), atoi(f[2])
		if w != r.Dx() || h != r.Dy() || n != w*h {
			return errors.New("bad render size")
		}
		img = image.NewGray(image.Rect(0, 0, w, h))
		_, err := io.ReadFull(rd, img.Pix)
		return err
	})
	return img, err
}

// Text returns the characters of a page with their boxes.
func (c *Client) Text(page int) ([]Char, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var chars []Char
	err := c.do(fmt.Sprintf("text %d", page), func(f []string, r *bufio.Reader) error {
		if len(f) < 2 {
			return errors.New("bad text reply")
		}
		count, n := atoi(f[0]), atoi(f[1])
		if count < 0 || n != count*20 {
			return errors.New("bad text size")
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return err
		}
		chars = make([]Char, count)
		for i := range chars {
			b := buf[i*20:]
			chars[i] = Char{
				R:  rune(int32(binary.LittleEndian.Uint32(b))),
				X0: math.Float32frombits(binary.LittleEndian.Uint32(b[4:])),
				Y0: math.Float32frombits(binary.LittleEndian.Uint32(b[8:])),
				X1: math.Float32frombits(binary.LittleEndian.Uint32(b[12:])),
				Y1: math.Float32frombits(binary.LittleEndian.Uint32(b[16:])),
			}
		}
		return nil
	})
	return chars, err
}

// PlainText flattens page characters into a string.
func PlainText(chars []Char) string {
	var sb strings.Builder
	for _, ch := range chars {
		sb.WriteRune(ch.R)
	}
	return sb.String()
}

// CloseDocument releases the open document but keeps the helper running.
func (c *Client) CloseDocument() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != nil && c.path != "" {
		_ = c.request("close", nil, nil)
	}
	c.path, c.pages = "", 0
}

// Close stops the helper process.
func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd != nil {
		_, _ = io.WriteString(c.in, "quit\n")
		_ = c.in.Close()
		done := make(chan struct{})
		cmd := c.cmd
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		c.cmd = nil
	}
	c.path, c.pages = "", 0
}

// Pid returns the helper's process id, or 0 when it is not running.
func (c *Client) Pid() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cmd == nil || c.cmd.Process == nil {
		return 0
	}
	return c.cmd.Process.Pid
}
