package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	red    = lipgloss.Color("9")
	bold   = lipgloss.NewStyle().Bold(true)
	dim    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	accent = lipgloss.NewStyle().Foreground(red).Bold(true)
	badge  = lipgloss.NewStyle().Reverse(true)
)

const (
	cardWidth = 38 // preferred, before zooming
	bodyTop   = 2  // lines above the body
	cardExtra = 6  // frame, two title lines, channel, views
)

type gridRow struct {
	from, to int
	heading  string
}

type layout struct {
	cols, inner int
	thumbRows   int
	visible     int // whole rows that fit
	body        int // lines between header and footer
	rows        []gridRow
}

func (l layout) rowOf(i int) int {
	for r, row := range l.rows {
		if i < row.to {
			return r
		}
	}
	return len(l.rows) - 1
}

func (l layout) height(r int) int {
	h := l.thumbRows + cardExtra
	if l.rows[r].heading != "" {
		h++
	}
	return h
}

func (m *model) layout() layout {
	l := layout{body: max(m.height-3, 1)}
	most := max(m.width/20, 1)
	l.cols = min(max(int(math.Round(float64(m.width)/cardWidth))-m.state.Zoom, 1), most)
	l.inner = max(m.width/l.cols-2, 1)
	if m.thumbs != nil {
		want := int(math.Round(float64(l.inner) * 9 / 16 / m.aspect))
		l.thumbRows = max(min(want, l.body-cardExtra-1), 0)
	}
	l.visible = max(l.body/(l.thumbRows+cardExtra), 1)

	items := m.shown(m.page())
	section := ""
	for i := 0; i < len(items); {
		row := gridRow{from: i}
		if s := items[i].Section; s != section {
			section, row.heading = s, s
		}
		for i < len(items) && i-row.from < l.cols && items[i].Section == section {
			i++
		}
		row.to = i
		l.rows = append(l.rows, row)
	}
	return l
}

// scroll keeps the cursor on a shown item and its row on screen.
func (m *model) scroll() {
	p, l := m.page(), m.layout()
	if p.video != nil {
		m.scrollDetail(p, 0)
		return
	}
	if len(l.rows) == 0 {
		p.cursor, p.top = 0, 0
		return
	}
	p.cursor = min(max(p.cursor, 0), l.rows[len(l.rows)-1].to-1)
	row := l.rowOf(p.cursor)
	p.top = min(p.top, row)
	for p.top < row {
		used := 0
		for r := p.top; r <= row; r++ {
			used += l.height(r)
		}
		if used <= l.body {
			break
		}
		p.top++
	}
}

func (m *model) View() string {
	if m.width == 0 {
		return ""
	}
	l := m.layout()
	var body []string
	switch {
	case m.help:
		body = strings.Split(helpText, "\n")
	case m.picking:
		body = m.accountLines()
	case m.page().video != nil:
		body = m.detailLines(m.page())
		body = body[min(m.page().video.scroll, len(body)):]
	default:
		body = m.gridLines(l)
	}
	if len(body) > l.body {
		body = body[:l.body]
	}
	for len(body) < l.body {
		body = append(body, "")
	}
	if m.writing != nil {
		box := m.composerLines()
		if len(box) > l.body {
			box = box[len(box)-l.body:]
		}
		copy(body[l.body-len(box):], box)
	}
	lines := append([]string{m.header(), ""}, body...)
	lines = append(lines, m.footer())
	for i, s := range lines {
		lines[i] = ansi.Truncate(s, m.width, "")
	}
	return strings.Join(lines, "\n")
}

// tabAt returns the tab drawn at column x of the header, or -1.
func (m *model) tabAt(x int) int {
	at := 2
	for i, p := range m.tabs {
		w := ansi.StringWidth(p.title) + 2
		if x >= at && x < at+w {
			return i
		}
		at += w + 2
	}
	return -1
}

// itemAt returns the item whose card covers a screen position, or -1.
func (m *model) itemAt(x, y int) int {
	l := m.layout()
	if y < bodyTop || y >= bodyTop+l.body {
		return -1
	}
	at := bodyTop
	for r := m.page().top; r < len(l.rows); r++ {
		h := l.height(r)
		if y < at+h {
			row := l.rows[r]
			i := row.from + x/(l.inner+2)
			if row.heading != "" && y == at || i >= row.to {
				return -1
			}
			return i
		}
		at += h
	}
	return -1
}

func (m *model) header() string {
	var b strings.Builder
	b.WriteString(accent.Render("▶ "))
	for i, p := range m.tabs {
		name := fmt.Sprintf("%d %s", i+1, p.title)
		if i == m.tab {
			b.WriteString(bold.Underline(true).Render(name))
		} else {
			b.WriteString(dim.Render(name))
		}
		b.WriteString("  ")
	}
	for _, p := range m.stack {
		b.WriteString(dim.Render("› ") + bold.Render(ansi.Truncate(p.title, 40, "…")) + " ")
	}
	who := m.acct.Name
	left := b.String()
	gap := m.width - ansi.StringWidth(left) - ansi.StringWidth(who)
	if who == "" || gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + who
}

func (m *model) footer() string {
	if m.typing {
		return m.input.View()
	}
	if m.status != "" {
		if m.isErr {
			return accent.Render(m.status)
		}
		return m.status
	}
	p := m.page()
	var parts []string
	if n := len(m.shown(p)); n > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d", p.cursor+1, n))
	}
	if p.loading {
		parts = append(parts, "loading…")
	}
	if hidden := len(p.items) - len(m.shown(p)); hidden > 0 {
		parts = append(parts, fmt.Sprintf("%d Shorts hidden", hidden))
	}
	keys := "enter open  shift+enter play  a queue  c channel  / search  A account  ? help"
	if p.video != nil {
		keys = "enter play  j/k scroll  C comment  a queue  c channel  o browser  esc back  ? help"
	}
	parts = append(parts, keys)
	return dim.Render(strings.Join(parts, "  ·  "))
}

func (m *model) gridLines(l layout) []string {
	p := m.page()
	switch {
	case m.fatal != nil:
		return []string{accent.Render(m.fatal.Error()), "", "r to try again, q to quit"}
	case !m.ready:
		return []string{dim.Render("Reading your " + m.client.browser + " session…")}
	case len(l.rows) == 0 && p.err != nil:
		return []string{accent.Render(p.err.Error()), "", "r to try again"}
	case len(l.rows) == 0 && (p.loading || !p.loaded):
		return []string{dim.Render("Loading " + p.title + "…")}
	case len(l.rows) == 0 && p.req.Endpoint == "":
		return []string{dim.Render("Press / to search")}
	case len(l.rows) == 0 && len(p.items) > 0:
		return []string{dim.Render("Only Shorts here; s shows them")}
	case len(l.rows) == 0:
		return []string{dim.Render("Nothing here")}
	}
	items := m.shown(p)
	var out []string
	for r := p.top; r < len(l.rows) && len(out) < l.body; r++ {
		row := l.rows[r]
		if row.heading != "" {
			out = append(out, " "+bold.Render(row.heading))
		}
		block := make([]string, l.thumbRows+cardExtra)
		for i := row.from; i < row.to; i++ {
			for n, s := range m.card(items[i], l, i == p.cursor) {
				block[n] += s
			}
		}
		out = append(out, block...)
	}
	if p.err != nil && len(out) >= l.body {
		out = append(out[:l.body-1], accent.Render(p.err.Error()+" (r reloads)"))
	} else if p.err != nil {
		out = append(out, accent.Render(p.err.Error()+" (r reloads)"))
	}
	return out
}

func fit(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
}

// card draws one item in thumbRows+cardExtra lines of inner+2 cells.
func (m *model) card(it Item, l layout, selected bool) []string {
	body := make([]string, 0, l.thumbRows+cardExtra-2)
	var pic []string
	if t := m.images[thumbKey(it, l.inner, l.thumbRows)]; t != nil {
		pic = t.lines
	}
	label := it.Badge
	if label != "" {
		label = " " + label + " "
	}
	for r := range l.thumbRows {
		s := strings.Repeat(" ", l.inner)
		if r < len(pic) {
			s = pic[r]
		}
		if w := ansi.StringWidth(label); r == l.thumbRows-1 && label != "" && w < l.inner {
			s = ansi.Truncate(s, l.inner-w, "") + badge.Render(label)
		}
		body = append(body, s)
	}
	title := strings.Split(ansi.Wrap(it.Title, l.inner, ""), "\n")
	if len(title) > 2 {
		title = []string{title[0], ansi.Truncate(title[1], l.inner-1, "") + "…"}
	}
	for len(title) < 2 {
		title = append(title, "")
	}
	for _, s := range title {
		body = append(body, bold.Render(fit(s, l.inner)))
	}
	meta := it.Meta
	if l.thumbRows == 0 && it.Badge != "" {
		meta = it.Badge + " · " + meta
	}
	if it.Progress > 0 {
		meta = fmt.Sprintf("%d%% watched · %s", it.Progress, meta)
	}
	body = append(body, fit(it.Channel, l.inner), dim.Render(fit(strings.Trim(meta, " ·"), l.inner)))

	if !selected {
		out := []string{strings.Repeat(" ", l.inner+2)}
		for _, s := range body {
			out = append(out, " "+s+" ")
		}
		return append(out, out[0])
	}
	bar := strings.Repeat("━", l.inner)
	out := []string{accent.Render("┏" + bar + "┓")}
	for _, s := range body {
		out = append(out, accent.Render("┃")+s+accent.Render("┃"))
	}
	return append(out, accent.Render("┗"+bar+"┛"))
}

func (m *model) accountLines() []string {
	out := []string{bold.Render("Change account"), ""}
	for i, a := range m.accounts {
		mark, name := "  ", a.Name
		if i == m.pick {
			mark, name = accent.Render("▌ "), bold.Render(a.Name)
		}
		note := a.Handle
		if a.Key == m.acct.Key {
			note += "  in use"
		}
		out = append(out, mark+name+"  "+dim.Render(strings.TrimSpace(note)))
	}
	return append(out, "", dim.Render("enter switch  ·  esc back  ·  r reread (after signing in to another account in "+m.client.browser+")"))
}

const helpText = `Move      h j k l, arrows     ctrl+d ctrl+u by screen     g G first, last
Pages     1 Home  2 Subscriptions  3 Channels  4 History  5 Search
          tab, shift+tab next, previous

enter     open: video details and comments, channel, playlist
          on a video's page, play it
shift+enter  play straight away, on any page (or alt+enter)
d         on a video's page, unfold the description
C         on a video's page, write a comment
a         queue: plays after the current or next video
w         play in this window or a separate one
P         play everything from here on
c         the video's channel
esc       back
click     same as enter; on a video's page, the picture plays
o  y      open in the browser, copy the link

/         search
A         change account
s         show or hide Shorts
+  -      bigger, smaller thumbnails
r         reload
ctrl+l    redraw, thumbnails too
q         quit; a separate mpv window keeps playing

Any key closes this.`
