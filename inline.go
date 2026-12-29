package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/charmbracelet/x/ansi"
)

// inlinePlayer runs mpv in this terminal, drawing through kitty graphics, in
// place of the interface until the video ends or q quits it. It is a
// tea.ExecCommand.
type inlinePlayer struct {
	tty   *lockedTTY
	cmd   *exec.Cmd
	title string
}

func (p *player) inline(tty *lockedTTY, title string, urls []string) *inlinePlayer {
	args := append([]string{
		"--vo=kitty",
		"--vo-kitty-use-shm=yes", // frames through shared memory, not the tty
		"--profile=sw-fast",      // the scaling happens on the CPU
		"--hwdec=auto-copy",      // frames must come back from the GPU
		"--force-window=no",
		"--really-quiet", // messages would land on the picture
		"--ytdl-raw-options-append=cookies-from-browser=" + p.browser,
	}, p.args...)
	cmd := exec.Command("mpv", append(append(args, "--"), urls...)...)
	// The terminal itself: Bubble Tea's own output is a wrapper, which exec
	// would connect through a pipe.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return &inlinePlayer{tty, cmd, title}
}

func (i *inlinePlayer) Run() error {
	// Thumbnails that finish loading now wait until the video is over.
	i.tty.mu.Lock()
	defer i.tty.mu.Unlock()
	fmt.Fprintf(i.tty.File, "%s%sLoading %s…\r\n\r\nq cancels", ansi.EraseEntireScreen, ansi.CursorHomePosition, i.title)
	err := i.cmd.Run()
	fmt.Fprint(i.tty.File, ansi.EraseEntireScreen, ansi.CursorHomePosition)
	return err
}

func (*inlinePlayer) SetStdin(io.Reader)  {}
func (*inlinePlayer) SetStdout(io.Writer) {}
func (*inlinePlayer) SetStderr(io.Writer) {}
