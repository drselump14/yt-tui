package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"golang.org/x/sys/unix"
)

// Thumbnails are drawn as text, which Bubble Tea and tmux move around like any
// other: in kitty (and Ghostty) with Unicode placeholders that stand for real
// pixels, elsewhere with coloured half blocks.

const (
	kittyPlaceholder = '\U0010EEEE'
	// The image id travels as a 256-colour foreground, which tmux never
	// converts. Ids below 16 could be rewritten as basic colours.
	kittyFirstID = 16
	kittyIDs     = 240
)

// lockedTTY keeps image commands from landing inside a frame. It stays an
// *os.File so that Bubble Tea still finds a terminal.
type lockedTTY struct {
	*os.File
	mu sync.Mutex
}

func (t *lockedTTY) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.File.Write(p)
}

type thumbnailer struct {
	kitty bool
	tmux  bool
	out   io.Writer
	http  *http.Client
	slots chan struct{}

	mu   sync.Mutex
	next int
	used map[int]bool
	sent []string // image files; kitty deletes those it reads
}

func newThumbnailer(out io.Writer, kitty, tmux bool) *thumbnailer {
	return &thumbnailer{
		kitty: kitty, tmux: tmux, out: out,
		http:  &http.Client{Timeout: 20 * time.Second},
		slots: make(chan struct{}, 8),
		next:  rand.IntN(kittyIDs), // keeps two instances in one window apart
		used:  map[int]bool{},
	}
}

// kittySupported reports whether images can reach the terminal.
func kittySupported(env func(string) string, tmux bool, tmuxInfo func() string) bool {
	if env("SSH_CONNECTION") != "" {
		return false // images are handed over as local files
	}
	term := env("TERM")
	if tmux {
		t, pass, _ := strings.Cut(strings.TrimSpace(tmuxInfo()), "|")
		if pass == "" || pass == "off" || pass == "0" {
			return false
		}
		term = t
	}
	return strings.Contains(term, "kitty") || strings.Contains(term, "ghostty")
}

// insideTmux reports whether tmux draws this terminal. $TMUX alone does not
// tell: a kitty window opened from a tmux shell inherits it.
func insideTmux() bool {
	if os.Getenv("TMUX") == "" {
		return false
	}
	out, err := exec.Command("tmux", "display-message", "-p", "-t", os.Getenv("TMUX_PANE"), "#{pane_tty}").Output()
	if err != nil {
		return false
	}
	var pane, own unix.Stat_t
	return unix.Stat(strings.TrimSpace(string(out)), &pane) == nil &&
		unix.Fstat(int(os.Stdout.Fd()), &own) == nil && pane.Rdev == own.Rdev
}

func tmuxInfo() string {
	out, _ := exec.Command("tmux", "display-message", "-p", "#{client_termname}|#{allow-passthrough}").Output()
	return string(out)
}

// thumbURLs lists the addresses to try, best first.
func thumbURLs(it Item) []string {
	if it.ThumbW < 320 && it.Kind != Channel && it.Kind != Playlist {
		return []string{"https://i.ytimg.com/vi/" + it.ID + "/hq720.jpg", it.Thumb}
	}
	return []string{it.Thumb}
}

// render returns the lines that show the item's thumbnail in cols×rows cells,
// and the kitty image id behind them (0 for half blocks).
func (t *thumbnailer) render(ctx context.Context, it Item, cols, rows int) ([]string, int, error) {
	t.slots <- struct{}{}
	defer func() { <-t.slots }()
	var img image.Image
	err := errors.New("no thumbnail")
	for _, u := range thumbURLs(it) {
		if u == "" {
			continue
		}
		if img, err = t.fetch(ctx, u); err == nil {
			break
		}
	}
	if err != nil {
		return nil, 0, err
	}
	if it.Kind != Channel {
		img = crop(img, 16, 9)
	}
	if t.kitty {
		return t.kittyLines(img, cols, rows)
	}
	return halfBlocks(img, cols, rows), 0, nil
}

func (t *thumbnailer) fetch(ctx context.Context, url string) (image.Image, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// crop cuts the middle w:h out of img; it removes the black bars of 4:3 thumbnails.
func crop(img image.Image, w, h int) image.Image {
	b := img.Bounds()
	cw, ch := b.Dx(), b.Dx()*h/w
	if ch > b.Dy() {
		cw, ch = b.Dy()*w/h, b.Dy()
	}
	x, y := b.Min.X+(b.Dx()-cw)/2, b.Min.Y+(b.Dy()-ch)/2
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok || cw == 0 || ch == 0 {
		return img
	}
	return sub.SubImage(image.Rect(x, y, x+cw, y+ch))
}

func scale(img image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, max(w, 1), max(h, 1)))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

func (t *thumbnailer) command(s string) string {
	s = "\x1b_G" + s + "\x1b\\"
	if t.tmux {
		s = "\x1bPtmux;" + strings.ReplaceAll(s, "\x1b", "\x1b\x1b") + "\x1b\\"
	}
	return s
}

func (t *thumbnailer) kittyLines(img image.Image, cols, rows int) ([]string, int, error) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w > 640 {
		w, h = 640, h*640/w
	}
	px := scale(img, w, h)
	w, h = px.Rect.Dx(), px.Rect.Dy()
	rgb := make([]byte, 0, w*h*3)
	for i := 0; i < len(px.Pix); i += 4 {
		rgb = append(rgb, px.Pix[i], px.Pix[i+1], px.Pix[i+2])
	}
	// kitty deletes the file after reading it, if the name has this marker.
	f, err := os.CreateTemp("", "yt-tui-tty-graphics-protocol-*")
	if err != nil {
		return nil, 0, err
	}
	_, err = f.Write(rgb)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(f.Name())
		return nil, 0, err
	}
	t.mu.Lock()
	id := kittyFirstID + t.next
	t.next = (t.next + 1) % kittyIDs
	t.used[id] = true
	t.sent = append(t.sent, f.Name())
	t.mu.Unlock()
	cmd := t.command(fmt.Sprintf("a=d,d=I,q=2,i=%d", id)) +
		t.command(fmt.Sprintf("a=T,U=1,q=2,f=24,s=%d,v=%d,t=t,i=%d,c=%d,r=%d;%s",
			w, h, id, cols, rows, base64.StdEncoding.EncodeToString([]byte(f.Name()))))
	if _, err := io.WriteString(t.out, cmd); err != nil {
		os.Remove(f.Name())
		return nil, 0, err
	}
	lines := make([]string, rows)
	for r := range rows {
		var b strings.Builder
		fmt.Fprintf(&b, "\x1b[38;5;%dm", id)
		for c := range cols {
			b.WriteRune(kittyPlaceholder)
			b.WriteRune(kittyDiacritics[r])
			b.WriteRune(kittyDiacritics[c])
		}
		b.WriteString("\x1b[39m")
		lines[r] = b.String()
	}
	return lines, id, nil
}

// clear frees every image this process sent, and the files the terminal never
// read (tmux drops images for a window that is not in front).
func (t *thumbnailer) clear() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id := range t.used {
		_, _ = io.WriteString(t.out, t.command(fmt.Sprintf("a=d,d=I,q=2,i=%d", id)))
	}
	clear(t.used)
	for _, f := range t.sent {
		_ = os.Remove(f)
	}
	t.sent = nil
}

// halfBlocks draws two pixels per cell, fitting img into the box.
func halfBlocks(img image.Image, cols, rows int) []string {
	b := img.Bounds()
	w, h := cols, cols*b.Dy()/b.Dx()
	if h > rows*2 {
		w, h = rows*2*b.Dx()/b.Dy(), rows*2
	}
	px := scale(img, w, h)
	w, h = px.Rect.Dx(), px.Rect.Dy()
	left, top := (cols-w)/2, (rows-(h+1)/2)/2
	lines := make([]string, rows)
	for r := range rows {
		y := (r - top) * 2
		if y < 0 || y >= h {
			lines[r] = strings.Repeat(" ", cols)
			continue
		}
		var sb strings.Builder
		sb.WriteString(strings.Repeat(" ", left))
		for x := range w {
			up := px.RGBAAt(x, y)
			down := color.RGBA{}
			if y+1 < h {
				down = px.RGBAAt(x, y+1)
			}
			fmt.Fprintf(&sb, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm▀", up.R, up.G, up.B, down.R, down.G, down.B)
		}
		sb.WriteString("\x1b[0m" + strings.Repeat(" ", cols-w-left))
		lines[r] = sb.String()
	}
	return lines
}

// cellAspect is a terminal cell's height divided by its width, 2 if unknown.
func cellAspect() float64 {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 || ws.Xpixel == 0 || ws.Ypixel == 0 {
		return 2
	}
	a := (float64(ws.Ypixel) / float64(ws.Row)) / (float64(ws.Xpixel) / float64(ws.Col))
	if a < 1 || a > 4 {
		return 2
	}
	return a
}
