// Package instance keeps one Siphon window running at a time and lets other
// programs hand it work.
//
// Closing the window only hides it, so launching the exe again is an easy
// mistake, and two instances would drive the same queue file and download
// into the same .part files. The running instance listens on a loopback port
// and writes the port into instance.port next to queue.json; a new launch
// connects and asks it to show its window, then exits.
//
// The same channel takes links: the browser integration (siphon's native
// messaging host) and a launch with links as arguments hand them to the
// running window. Draft links open the Add dialog. A captured browser
// download gets a reply only after it is saved to the queue. Adding needs a key
// the instance writes into instance.port, readable by the user only:
// finding the port isn't enough to queue anything.
package instance

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	fileName       = "instance.port"
	showRequest    = "siphon-show"
	addRequest     = "siphon-add"
	captureRequest = "siphon-capture"
	reply          = "siphon-ok"
	capturedReply  = "siphon-captured"
	// Why a capture wasn't saved, on one line, so the browser can say so.
	captureErrorReply = "siphon-capture-error"

	// Time to approve and save; the client gives the final response time to arrive.
	captureTimeout = 90 * time.Second

	// Bounds of an add request: plenty for a page full of links.
	maxLinks    = 10000
	maxLinkSize = 64 << 10

	// The longest reason a capture error reply carries.
	maxReasonSize = 500
)

// ErrNotRunning says no Siphon window answered.
var ErrNotRunning = errors.New("Siphon isn't running")

// Handlers are what the running instance does when asked. They are called
// from connection goroutines. Capture returns the number of jobs saved to
// the queue, or an error if the browser should keep the download.
type Handlers struct {
	Show    func()
	Add     func(links []string)
	Capture func(ctx context.Context, link string) (int, error)
}

// lockName is the file whose lock says which process is the instance.
const lockName = "instance.lock"

// startWait is how long a launch waits for an instance that holds the lock
// but doesn't answer yet (it is still starting) to show its window.
var startWait = 3 * time.Second

// Claim returns running=true if another instance is there (it has been asked
// to show its window; this one should exit). Otherwise this process becomes
// the instance: h is called whenever a later launch or the browser asks, and
// release stops listening. If dir is empty there is no guard (release is a
// no-op, running false).
//
// Who is the instance is decided by a lock on instance.lock, which the
// operating system gives to one process only. Asking the port in
// instance.port alone left a gap: two launches at the same moment both found
// nobody listening yet, both became the instance, and two engines drove one
// queue file and the same .part files. The port file stays how the instance
// is reached, and how a Siphon from before the lock is found.
func Claim(dir string, h Handlers) (release func(), running bool) {
	noop := func() {}
	if dir == "" {
		return noop, false
	}
	path := filepath.Join(dir, fileName)
	_ = os.MkdirAll(dir, 0o755)
	unlock, got, lockErr := tryLock(filepath.Join(dir, lockName))
	if lockErr == nil && !got {
		// Another launch holds the lock. It may not listen yet: give it a
		// moment to, but don't start beside it either way.
		for deadline := time.Now().Add(startWait); ; time.Sleep(50 * time.Millisecond) {
			if Show(dir) || time.Now().After(deadline) {
				return noop, true
			}
		}
	}
	if lockErr != nil {
		unlock = noop // a folder that takes no lock: the port file alone, as before
	}
	if Show(dir) {
		unlock()
		return noop, true
	}

	// Without a listener this process still is the one instance (it keeps
	// the lock): a later launch exits, it only can't be asked to show.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return unlock, false
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		ln.Close()
		return unlock, false
	}
	token := hex.EncodeToString(key)
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	if err := os.WriteFile(path, []byte(port+"\n"+token+"\n"), 0o600); err != nil {
		ln.Close()
		return unlock, false
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return // closed
			}
			go serve(c, token, h)
		}
	}()
	return func() {
		ln.Close()
		// Only remove the file if it still points at us.
		if p, _, err := readFile(path); err == nil && p == port {
			_ = os.Remove(path)
		}
		unlock()
	}, false
}

func serve(c net.Conn, token string, h Handlers) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	r := bufio.NewReaderSize(c, 4096)
	first, err := readLine(r)
	if err != nil {
		return
	}
	switch {
	case first == showRequest:
		_, _ = c.Write([]byte(reply + "\n"))
		if h.Show != nil {
			h.Show()
		}
	case strings.HasPrefix(first, addRequest+" "):
		given := strings.TrimPrefix(first, addRequest+" ")
		if subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			return
		}
		var links []string
		for len(links) < maxLinks {
			line, err := readLine(r)
			if err != nil {
				return
			}
			if line == "" {
				break
			}
			links = append(links, line)
		}
		_, _ = c.Write([]byte(reply + "\n"))
		if h.Add != nil && len(links) > 0 {
			h.Add(links)
		}
	case strings.HasPrefix(first, captureRequest+" "):
		given := strings.TrimPrefix(first, captureRequest+" ")
		if h.Capture == nil || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			return
		}
		link, err := readLine(r)
		if err != nil || link == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), captureTimeout)
		defer cancel()
		_ = c.SetDeadline(time.Now().Add(captureTimeout + 5*time.Second))
		go func() {
			// The client writes nothing more. Close the confirmation if it goes away.
			_, _ = r.ReadByte()
			cancel()
		}()
		n, err := h.Capture(ctx, link)
		if err == nil && n > 0 {
			_, _ = fmt.Fprintf(c, "%s %d\n", capturedReply, n)
			return
		}
		_, _ = fmt.Fprintf(c, "%s %s\n", captureErrorReply, captureReason(err))
	}
}

// captureReason is why a capture wasn't saved, as the browser shows it: one
// line of at most maxReasonSize bytes.
func captureReason(err error) string {
	var reason string
	switch {
	case err == nil:
		reason = "Siphon saved nothing from this link"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "the download wasn't confirmed in Siphon in time"
	case errors.Is(err, context.Canceled):
		reason = "Siphon closed before saving the download"
	default:
		reason = err.Error()
	}
	reason = strings.Join(strings.FieldsFunc(reason, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
	if len(reason) > maxReasonSize {
		cut := maxReasonSize
		for cut > 0 && !utf8.RuneStart(reason[cut]) {
			cut--
		}
		reason = reason[:cut] + "…"
	}
	if reason == "" {
		reason = "Siphon didn't save the download"
	}
	return reason
}

// readLine reads one line of at most maxLinkSize bytes, without its ending.
func readLine(r *bufio.Reader) (string, error) {
	var b strings.Builder
	for {
		part, isPrefix, err := r.ReadLine()
		if err != nil {
			return "", err
		}
		b.Write(part)
		if b.Len() > maxLinkSize {
			return "", errors.New("line too long")
		}
		if !isPrefix {
			return strings.TrimSpace(b.String()), nil
		}
	}
}

// readFile reads instance.port: the port, then the key (missing in files
// written before links could be handed over).
func readFile(path string) (port, token string, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", "", err
	}
	lines := strings.Fields(string(b))
	if len(lines) == 0 {
		return "", "", errors.New("empty port file")
	}
	if len(lines) > 1 {
		token = lines[1]
	}
	return lines[0], token, nil
}

// Show asks the instance recorded in dir to show its window. True only if
// Siphon answered.
func Show(dir string) bool {
	port, _, err := readFile(filepath.Join(dir, fileName))
	if err != nil {
		return false
	}
	return ask(port, showRequest+"\n")
}

// Add hands links to the running instance, which opens its Add dialog with
// them. ErrNotRunning if no instance answered. Blank lines are dropped.
func Add(dir string, links []string) error {
	port, token, err := readFile(filepath.Join(dir, fileName))
	if err != nil || token == "" {
		return ErrNotRunning
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", addRequest, token)
	n := 0
	for _, l := range links {
		l = strings.TrimSpace(l)
		if l == "" || strings.ContainsAny(l, "\r\n") || len(l) > maxLinkSize {
			continue
		}
		if n++; n > maxLinks {
			break
		}
		b.WriteString(l + "\n")
	}
	b.WriteString("\n")
	if !ask(port, b.String()) {
		return ErrNotRunning
	}
	return nil
}

// Capture asks the running instance to approve and save a browser download.
// A draft Add acknowledgement cannot complete this handoff.
func Capture(dir, link string) (int, error) {
	link = strings.TrimSpace(link)
	if link == "" || len(link) > maxLinkSize || strings.ContainsAny(link, "\r\n") {
		return 0, errors.New("invalid browser download link")
	}
	port, token, err := readFile(filepath.Join(dir, fileName))
	if err != nil {
		return 0, ErrNotRunning
	}
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second)
	if err != nil {
		return 0, ErrNotRunning
	}
	defer c.Close()
	if token == "" {
		return 0, errors.New("this Siphon instance doesn't support browser download capture")
	}
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(c, "%s %s\n%s\n", captureRequest, token, link); err != nil {
		return 0, fmt.Errorf("could not send the browser download to Siphon: %w", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(captureTimeout + 5*time.Second))
	line, err := readLine(bufio.NewReader(c))
	if err != nil {
		return 0, errors.New("Siphon didn't confirm that it saved the download")
	}
	if reason, ok := strings.CutPrefix(line, captureErrorReply+" "); ok && reason != "" {
		return 0, errors.New(reason)
	}
	count, ok := strings.CutPrefix(line, capturedReply+" ")
	n, err := strconv.Atoi(count)
	if !ok || err != nil || n <= 0 {
		return 0, errors.New("Siphon didn't confirm that it saved the download")
	}
	return n, nil
}

// ask sends msg to the port and reports whether Siphon replied.
func ask(port, msg string) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second)
	if err != nil {
		return false // stale file: the instance that wrote it is gone
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(msg)); err != nil {
		return false
	}
	line, _ := bufio.NewReader(c).ReadString('\n')
	return strings.TrimSpace(line) == reply
}
