// yt-tui browses YouTube in the terminal and plays it in mpv.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"
)

// state is what yt-tui remembers between runs.
type state struct {
	Account Account `json:"account"`
	Shorts  bool    `json:"shorts"`
	Zoom    int     `json:"zoom"`
	Window  bool    `json:"window"` // play in a separate mpv window
}

func statePath() (string, error) {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".local", "state")
	}
	dir = filepath.Join(dir, "yt-tui")
	return filepath.Join(dir, "state.json"), os.MkdirAll(dir, 0o700)
}

func loadState(path string) state {
	var s state
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s) // a damaged file means starting afresh
	}
	return s
}

func (s state) save(path string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func main() {
	browser := os.Getenv("YT_TUI_BROWSER")
	if browser == "" {
		browser = "firefox"
	}
	flag.StringVar(&browser, "browser", browser, "browser you are signed in with, as in yt-dlp's --cookies-from-browser\n(firefox, chrome, brave, firefox:PROFILE…); also $YT_TUI_BROWSER")
	images := flag.String("images", "auto", "thumbnails: auto, kitty, blocks or off")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: yt-tui [flags] [-- mpv arguments]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if err := run(browser, *images, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "yt-tui:", err)
		os.Exit(1)
	}
}

func run(browser, images string, mpvArgs []string) error {
	for _, p := range []string{"mpv", "yt-dlp"} {
		if _, err := exec.LookPath(p); err != nil {
			return fmt.Errorf("%s is not installed", p)
		}
	}
	path, err := statePath()
	if err != nil {
		return err
	}
	tty := &lockedTTY{File: os.Stdout}
	var th *thumbnailer
	tmux := insideTmux()
	switch images {
	case "auto":
		th = newThumbnailer(tty, kittySupported(os.Getenv, tmux, tmuxInfo), tmux)
	case "kitty", "blocks":
		th = newThumbnailer(tty, images == "kitty", tmux)
	case "off":
	default:
		return fmt.Errorf("-images %s: want auto, kitty, blocks or off", images)
	}
	m := newModel(newClient(browser), th, &player{browser: browser, dir: filepath.Dir(path), args: mpvArgs}, path)
	// mpv cannot place its picture correctly through tmux.
	if !tmux && kittySupported(os.Getenv, false, nil) {
		m.tty = tty
	}
	_, err = tea.NewProgram(m, tea.WithAltScreen(), tea.WithReportFocus(), tea.WithMouseCellMotion(), tea.WithOutput(tty)).Run()
	if th != nil {
		th.clear()
	}
	return err
}
