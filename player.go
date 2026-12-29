package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// player drives one mpv window. mpv runs in its own session, so it outlives
// yt-tui, and the next yt-tui finds it again by its socket.
type player struct {
	browser string
	dir     string
	args    []string // extra mpv arguments

	mu      sync.Mutex
	started time.Time
	running bool
}

type mpvExitMsg struct{ err error }

func (p *player) socket() string { return filepath.Join(p.dir, "mpv.sock") }

// connect returns mpv's socket, or nil if no mpv of ours is running.
func (p *player) connect() net.Conn {
	for {
		c, err := net.DialTimeout("unix", p.socket(), time.Second)
		if err == nil {
			return c
		}
		// One that was just started needs a moment to open its socket.
		if !p.running || time.Since(p.started) > 5*time.Second {
			return nil
		}
		p.mu.Unlock()
		time.Sleep(100 * time.Millisecond)
		p.mu.Lock()
	}
}

// play opens the URLs, replacing what mpv plays now, or after it if enqueue is
// set. A non-nil wait means a new mpv was started; it blocks until that exits.
func (p *player) play(urls []string, enqueue bool) (wait func() error, err error) {
	if len(urls) == 0 {
		return nil, errors.New("nothing to play")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.connect(); c != nil {
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(c)
		for i, u := range urls {
			mode := "append-play"
			if i == 0 && !enqueue {
				mode = "replace"
			}
			if err := mpvCommand(c, r, "loadfile", u, mode); err != nil {
				return nil, err
			}
		}
		if !enqueue {
			return nil, mpvCommand(c, r, "set_property", "pause", false)
		}
		return nil, nil
	}

	log, err := os.Create(filepath.Join(p.dir, "mpv.log"))
	if err != nil {
		return nil, err
	}
	defer log.Close()
	args := append([]string{
		"--input-ipc-server=" + p.socket(),
		"--input-terminal=no",
		"--force-window=immediate",
		"--ytdl-raw-options-append=cookies-from-browser=" + p.browser,
	}, p.args...)
	cmd := exec.Command("mpv", append(append(args, "--"), urls...)...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p.running, p.started = true, time.Now()
	return func() error {
		err := cmd.Wait()
		p.mu.Lock()
		p.running = false
		p.mu.Unlock()
		if err != nil {
			return fmt.Errorf("mpv stopped (%w), see %s", err, log.Name())
		}
		return nil
	}, nil
}

func mpvCommand(c net.Conn, r *bufio.Reader, cmd ...any) error {
	if err := json.NewEncoder(c).Encode(map[string]any{"command": cmd, "request_id": 1}); err != nil {
		return fmt.Errorf("mpv: %w", err)
	}
	for { // events come through the same socket
		line, err := r.ReadBytes('\n')
		if err != nil {
			return fmt.Errorf("mpv: %w", err)
		}
		var reply struct {
			ID    int    `json:"request_id"`
			Error string `json:"error"`
		}
		if json.Unmarshal(line, &reply) != nil || reply.ID != 1 {
			continue
		}
		if reply.Error != "success" {
			return fmt.Errorf("mpv: %s", reply.Error)
		}
		return nil
	}
}
