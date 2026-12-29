package main

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	tabHome = iota
	tabSubs
	tabChannels
	tabHistory
	tabSearch
	tabCount
)

// page is one screen of items: a tab, or something opened from one.
type page struct {
	title   string
	req     Request
	items   []Item
	token   string
	section string
	loaded  bool
	loading bool
	err     error
	empties int // continuations in a row that added nothing to show

	cursor int // index into the shown items
	top    int // first visible row
	seq    int // tells a reload's answer from an older one

	video *video // set on a video's own page, which has no items
}

type model struct {
	client *Client
	thumbs *thumbnailer // nil: no thumbnails
	player *player
	tty    *lockedTTY // nil: this terminal cannot show video
	queue  []Item     // for inline playback, after the next video
	path   string
	state  state

	width, height int
	aspect        float64
	blurred       bool

	accounts []Account
	acct     Account
	ready    bool // the account is known
	fatal    error

	tab   int
	tabs  [tabCount]*page
	stack []*page

	picking bool
	pick    int
	help    bool
	typing  bool
	writing *composer // nil unless a comment is being written
	input   textinput.Model

	status string
	isErr  bool
	seq    int

	images map[string]*thumb
}

type thumb struct {
	lines  []string // nil while loading, or when there is none
	id     int
	unseen bool // sent while another tmux window may have been in front
}

type (
	accountsMsg struct {
		list []Account
		err  error
	}
	pageMsg struct {
		page   *page
		seq    int
		append bool
		res    Result
		err    error
	}
	thumbMsg struct {
		key   string
		lines []string
		id    int
	}
	inlineDoneMsg struct{ err error }
	statusMsg     struct {
		text string
		err  error
	}
	playedMsg struct {
		text string
		wait func() error
		err  error
	}
)

func newModel(c *Client, th *thumbnailer, p *player, path string) *model {
	in := textinput.New()
	in.Prompt = "/ "
	in.Placeholder = "search YouTube"
	m := &model{client: c, thumbs: th, player: p, path: path, state: loadState(path),
		aspect: 2, input: in, images: map[string]*thumb{}}
	m.resetPages()
	return m
}

func browse(id string) Request {
	return Request{Endpoint: "browse", Body: map[string]any{"browseId": id}}
}

func (m *model) resetPages() {
	search := m.tabs[tabSearch]
	m.tabs = [tabCount]*page{
		{title: "Home", req: browse("FEwhat_to_watch")},
		{title: "Subscriptions", req: browse("FEsubscriptions")},
		{title: "Channels", req: browse("FEchannels")},
		{title: "History", req: browse("FEhistory")},
		{title: "Search", loaded: true},
	}
	if search != nil && search.req.Endpoint != "" {
		m.tabs[tabSearch] = &page{title: "Search", req: search.req}
	}
	m.stack = nil
}

func (m *model) page() *page {
	if n := len(m.stack); n > 0 {
		return m.stack[n-1]
	}
	return m.tabs[m.tab]
}

func (m *model) Init() tea.Cmd { return m.loadAccounts() }

func (m *model) loadAccounts() tea.Cmd {
	return func() tea.Msg {
		list, err := m.client.Accounts(context.Background())
		return accountsMsg{list, err}
	}
}

// load fetches a page from the start, or its next part.
func (m *model) load(p *page, more bool) tea.Cmd {
	if p.video != nil {
		return m.loadDetail(p)
	}
	if p.loading && more || !m.ready || p.req.Endpoint == "" || more && p.token == "" {
		return nil
	}
	m.seq++
	p.loading, p.err, p.seq = true, nil, m.seq
	req, token, section, acct, seq := p.req, p.token, p.section, m.acct, m.seq
	if !more {
		token, section = "", ""
	}
	return func() tea.Msg {
		res, err := m.client.Page(context.Background(), req, token, section, acct)
		return pageMsg{p, seq, more, res, err}
	}
}

// show makes sure the current page is loaded.
func (m *model) show() tea.Cmd {
	if p := m.page(); !p.loaded && !p.loading {
		return m.load(p, false)
	}
	return nil
}

func (m *model) say(format string, a ...any) { m.status, m.isErr = fmt.Sprintf(format, a...), false }
func (m *model) fail(err error)              { m.status, m.isErr = err.Error(), true }

func (m *model) save() {
	if err := m.state.save(m.path); err != nil {
		m.fail(err)
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height, m.aspect = msg.Width, msg.Height, cellAspect()
		m.input.Width = max(msg.Width-6, 10)
		m.sizeComposer()
	case tea.BlurMsg:
		m.blurred = true
	case tea.FocusMsg:
		m.blurred = false
		for k, t := range m.images {
			if t.unseen {
				delete(m.images, k)
			}
		}
	case tea.KeyMsg:
		cmd = m.key(msg)
	case accountsMsg:
		cmd = m.gotAccounts(msg)
	case tea.MouseMsg:
		cmd = m.mouse(msg)
	case pageMsg:
		m.gotPage(msg)
	case detailMsg:
		cmd = m.gotDetail(msg)
	case postedMsg:
		m.posted(msg)
	case commentsMsg:
		m.gotComments(msg)
	case playItemsMsg:
		if msg.err != nil {
			m.fail(msg.err)
		} else {
			cmd = m.play(msg.items, false)
		}
	case thumbMsg:
		if msg.id != 0 { // the id's previous image is gone from the terminal
			for k, t := range m.images {
				if t.id == msg.id {
					delete(m.images, k)
				}
			}
		}
		if t := m.images[msg.key]; t != nil {
			t.lines, t.id, t.unseen = msg.lines, msg.id, m.blurred
		}
	case playedMsg:
		if msg.err != nil {
			m.fail(msg.err)
			break
		}
		m.say("%s", msg.text)
		if msg.wait != nil {
			cmd = func() tea.Msg { return mpvExitMsg{msg.wait()} }
		}
	case inlineDoneMsg:
		clear(m.images) // mpv cleared the terminal's images
		cmd = tea.EnableMouseCellMotion
		if msg.err != nil {
			m.fail(fmt.Errorf("mpv could not play this (%w); w switches to a separate window, which keeps a log", msg.err))
		}
	case mpvExitMsg:
		if msg.err != nil {
			m.fail(msg.err)
		} else {
			m.say("")
		}
	case statusMsg:
		if msg.err != nil {
			m.fail(msg.err)
		} else {
			m.say("%s", msg.text)
		}
	default:
		if m.typing {
			m.input, cmd = m.input.Update(msg)
		} else if m.writing != nil {
			m.writing.area, cmd = m.writing.area.Update(msg)
		}
	}
	m.scroll()
	return m, tea.Batch(cmd, m.loadMore(), m.wantThumbs())
}

func (m *model) gotAccounts(msg accountsMsg) tea.Cmd {
	if msg.err != nil {
		if m.ready {
			m.fail(msg.err)
		} else {
			m.fatal = msg.err
		}
		return nil
	}
	m.accounts, m.fatal = msg.list, nil
	want := m.state.Account.Key
	if m.ready {
		want = m.acct.Key
	}
	pick := -1
	for i, a := range m.accounts {
		if a.Key == want {
			pick = i
			break
		}
		if a.Active {
			pick = i
		}
	}
	return m.use(m.accounts[max(pick, 0)])
}

// use switches to an account and reloads everything if it is another one.
func (m *model) use(a Account) tea.Cmd {
	if m.ready && a.Key == m.acct.Key {
		m.acct = a
		return m.show()
	}
	m.acct, m.ready = a, true
	m.resetPages()
	return m.show()
}

func (m *model) gotPage(msg pageMsg) {
	p := msg.page
	if msg.seq != p.seq {
		return // reloaded since
	}
	p.loading = false
	if msg.err != nil {
		p.err, p.loaded = msg.err, true
		return
	}
	if !msg.append {
		p.items, p.cursor, p.top, p.empties = nil, 0, 0, 0
	}
	before := len(m.shown(p))
	p.items = append(p.items, msg.res.Items...)
	p.token, p.section, p.loaded = msg.res.Token, msg.res.Section, true
	if len(m.shown(p)) == before {
		p.empties++
	} else {
		p.empties = 0
	}
}

// shown is the page's items without the Shorts, unless they are wanted.
func (m *model) shown(p *page) []Item {
	if m.state.Shorts {
		return p.items
	}
	out := make([]Item, 0, len(p.items))
	for _, it := range p.items {
		if it.Kind != Short {
			out = append(out, it)
		}
	}
	return out
}

// loadMore fetches the next part when the cursor gets near the end.
func (m *model) loadMore() tea.Cmd {
	p := m.page()
	if p.video != nil {
		return m.moreComments(p)
	}
	if !p.loaded || p.err != nil || p.empties >= 5 || m.width == 0 {
		return nil
	}
	l := m.layout()
	if p.cursor+l.cols*(l.visible+1) < len(m.shown(p)) {
		return nil
	}
	return m.load(p, true)
}

func (m *model) wantThumbs() tea.Cmd {
	if m.thumbs == nil || m.width == 0 {
		return nil
	}
	if len(m.images) > 600 {
		clear(m.images)
	}
	if p := m.page(); p.video != nil {
		if cols, rows := m.detailThumb(); cols > 0 {
			return m.wantThumb(p.video.item, cols, rows)
		}
		return nil
	}
	l := m.layout()
	items := m.shown(m.page())
	var cmds []tea.Cmd
	for r := m.page().top; r < len(l.rows) && r <= m.page().top+l.visible+1; r++ {
		for i := l.rows[r].from; i < l.rows[r].to; i++ {
			if cmd := m.wantThumb(items[i], l.inner, l.thumbRows); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}
	return tea.Batch(cmds...)
}

func thumbKey(it Item, cols, rows int) string { return fmt.Sprintf("%s|%d|%d", it.ID, cols, rows) }

func (m *model) wantThumb(it Item, cols, rows int) tea.Cmd {
	key := thumbKey(it, cols, rows)
	if m.images[key] != nil {
		return nil
	}
	m.images[key] = &thumb{}
	return func() tea.Msg {
		lines, id, err := m.thumbs.render(context.Background(), it, cols, rows)
		if err != nil {
			return nil // the frame stays empty
		}
		return thumbMsg{key, lines, id}
	}
}

func (m *model) key(k tea.KeyMsg) tea.Cmd {
	s := k.String()
	if s == "ctrl+c" {
		return tea.Quit
	}
	if m.typing {
		return m.typeKey(k)
	}
	if m.writing != nil {
		return m.composeKey(k)
	}
	if m.help {
		m.help = false
		return nil
	}
	if m.picking {
		return m.pickKey(s)
	}
	m.say("")
	switch s {
	case "q":
		return tea.Quit
	case "?":
		m.help = true
	case "1", "2", "3", "4", "5":
		return m.goTab(int(s[0] - '1'))
	case "tab", "L":
		return m.goTab((m.tab + 1) % tabCount)
	case "shift+tab", "H":
		return m.goTab((m.tab + tabCount - 1) % tabCount)
	case "/":
		return m.startSearch()
	case "A":
		if len(m.accounts) == 0 {
			return nil
		}
		m.picking, m.pick = true, 0
		for i, a := range m.accounts {
			if a.Key == m.acct.Key {
				m.pick = i
			}
		}
	case "r":
		if !m.ready {
			m.fatal = nil
			return m.loadAccounts()
		}
		return m.load(m.page(), false)
	case "s":
		m.toggleShorts()
	case "w":
		if m.tty == nil {
			m.say("Video plays in a separate window: this terminal cannot show it (needs kitty, outside tmux)")
			return nil
		}
		m.state.Window = !m.state.Window
		m.save()
		m.say("Videos play in %s", map[bool]string{true: "a separate window", false: "this window"}[m.state.Window])
	case "+", "=":
		m.state.Zoom++
		m.save()
	case "-":
		m.state.Zoom--
		m.save()
	case "ctrl+l":
		clear(m.images)
		return tea.ClearScreen
	case "esc", "backspace":
		if n := len(m.stack); n > 0 {
			m.stack = m.stack[:n-1]
		}
	default:
		if p := m.page(); p.video != nil {
			return m.detailKey(p, s)
		}
		if m.move(s) {
			return nil
		}
		return m.itemKey(s)
	}
	return nil
}

func (m *model) goTab(i int) tea.Cmd {
	m.tab, m.stack = i, nil
	if i == tabSearch && m.tabs[tabSearch].req.Endpoint == "" {
		return m.startSearch()
	}
	return m.show()
}

func (m *model) startSearch() tea.Cmd {
	m.typing = true
	m.input.SetValue("")
	return m.input.Focus()
}

func (m *model) typeKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc":
		m.typing = false
		m.input.Blur()
		return nil
	case "enter":
		q := strings.TrimSpace(m.input.Value())
		m.typing = false
		m.input.Blur()
		if q == "" {
			return nil
		}
		m.tab, m.stack = tabSearch, nil
		m.tabs[tabSearch] = &page{title: "Search", req: Request{Endpoint: "search", Body: map[string]any{"query": q}}}
		return m.show()
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	return cmd
}

func (m *model) pickKey(s string) tea.Cmd {
	switch s {
	case "j", "down", "ctrl+n", "tab":
		m.pick = min(m.pick+1, len(m.accounts)-1)
	case "k", "up", "ctrl+p", "shift+tab":
		m.pick = max(m.pick-1, 0)
	case "esc", "q", "A":
		m.picking = false
	case "r":
		return m.loadAccounts()
	case "enter", "l":
		m.picking = false
		a := m.accounts[m.pick]
		m.state.Account = a
		m.save()
		return m.use(a)
	}
	return nil
}

// toggleShorts keeps the cursor on the same item when it can.
func (m *model) toggleShorts() {
	p := m.page()
	var id string
	if list := m.shown(p); p.cursor < len(list) {
		id = list[p.cursor].ID
	}
	m.state.Shorts = !m.state.Shorts
	m.save()
	p.cursor, p.empties = 0, 0
	for i, it := range m.shown(p) {
		if it.ID == id {
			p.cursor = i
			break
		}
	}
	m.say("Shorts %s", map[bool]string{true: "shown", false: "hidden"}[m.state.Shorts])
}

func (m *model) move(s string) bool {
	p, l := m.page(), m.layout()
	n := len(m.shown(p))
	if n == 0 {
		return false
	}
	row := l.rowOf(p.cursor)
	// vertical moves by rows, keeping the column
	vertical := func(d int) {
		to := l.rows[min(max(row+d, 0), len(l.rows)-1)]
		p.cursor = min(to.from+p.cursor-l.rows[row].from, to.to-1)
	}
	switch s {
	case "h", "left":
		p.cursor = max(p.cursor-1, 0)
	case "l", "right":
		p.cursor = min(p.cursor+1, n-1)
	case "j", "down", "ctrl+n":
		vertical(1)
	case "k", "up", "ctrl+p":
		vertical(-1)
	case "ctrl+d", "ctrl+f", "pgdown", " ":
		vertical(l.visible)
	case "ctrl+u", "ctrl+b", "pgup":
		vertical(-l.visible)
	case "g", "home":
		p.cursor = 0
	case "G", "end":
		p.cursor = n - 1
	default:
		return false
	}
	return true
}

func (m *model) itemKey(s string) tea.Cmd {
	p := m.page()
	items := m.shown(p)
	if p.cursor >= len(items) {
		return nil
	}
	it := items[p.cursor]
	switch s {
	case "enter":
		return m.open(it)
	case "P":
		return m.play(items[p.cursor:], false)
	}
	return m.actOn(it, s)
}

// actOn runs a key that works on one item, on any page.
func (m *model) actOn(it Item, s string) tea.Cmd {
	switch s {
	case "alt+enter": // what terminals can send for shift+enter
		switch it.Kind {
		case Channel:
			return m.open(it)
		case Playlist:
			return m.playPlaylist(it)
		}
		return m.play([]Item{it}, false)
	case "a":
		if it.Kind == Video || it.Kind == Short {
			return m.play([]Item{it}, true)
		}
	case "c":
		if it.ChannelID == "" {
			m.say("No channel known for this one")
			return nil
		}
		return m.open(Item{Kind: Channel, ID: it.ChannelID, Title: it.Channel})
	case "o":
		return m.openBrowser(it.URL())
	case "y":
		return m.copy(it.URL())
	}
	return nil
}

// open shows a video's details, a channel's videos or a playlist on top of
// the current page.
func (m *model) open(it Item) tea.Cmd {
	p := &page{title: it.Title}
	if it.Kind == Video || it.Kind == Short {
		p.video = &video{item: it}
	} else {
		p.req = contents(it)
	}
	m.stack = append(m.stack, p)
	return m.show()
}

// contents asks for what is in a channel or playlist.
func contents(it Item) Request {
	switch {
	case it.Kind == Channel:
		r := browse(it.ID)
		r.Body["params"] = "EgZ2aWRlb3PyBgQKAjoA" // the Videos tab, newest first
		return r
	case strings.HasPrefix(it.ID, "RD"): // mixes exist only next to a playing video
		return Request{Endpoint: "next", Body: map[string]any{"videoId": it.VideoID, "playlistId": it.ID}}
	}
	return browse("VL" + it.ID)
}

func (m *model) playPlaylist(it Item) tea.Cmd {
	m.say("Loading %s…", it.Title)
	acct := m.acct
	return func() tea.Msg {
		res, err := m.client.Page(context.Background(), contents(it), "", "", acct)
		return playItemsMsg{res.Items, err}
	}
}

// mouse: a click opens what it hits, the wheel scrolls.
func (m *model) mouse(e tea.MouseMsg) tea.Cmd {
	if m.typing || m.writing != nil || m.picking || m.help || e.Action != tea.MouseActionPress {
		return nil
	}
	p := m.page()
	switch e.Button {
	case tea.MouseButtonWheelDown, tea.MouseButtonWheelUp:
		down := e.Button == tea.MouseButtonWheelDown
		switch {
		case p.video != nil && down:
			m.scrollDetail(p, 3)
		case p.video != nil:
			m.scrollDetail(p, -3)
		case down:
			m.move("j")
		default:
			m.move("k")
		}
	case tea.MouseButtonLeft:
		m.say("")
		if e.Y == 0 {
			if i := m.tabAt(e.X); i >= 0 {
				return m.goTab(i)
			}
			return nil
		}
		if p.video != nil {
			// the picture plays
			cols, rows := m.detailThumb()
			if y := e.Y - bodyTop + p.video.scroll; e.Y >= bodyTop && y < rows && e.X < cols+2 {
				return m.play([]Item{p.video.item}, false)
			}
			return nil
		}
		if i := m.itemAt(e.X, e.Y); i >= 0 {
			p.cursor = i
			return m.open(m.shown(p)[i])
		}
	}
	return nil
}

func (m *model) play(items []Item, enqueue bool) tea.Cmd {
	var urls []string
	title := ""
	for _, it := range items {
		if it.Kind == Video || it.Kind == Short {
			if title == "" {
				title = it.Title
			}
			urls = append(urls, it.URL())
		}
	}
	if m.tty != nil && !m.state.Window && len(urls) > 0 {
		return m.playInline(items, title, enqueue)
	}
	verb := "Playing"
	if enqueue {
		verb = "Queued"
	}
	done := fmt.Sprintf("%s: %s", verb, title)
	if len(urls) > 1 {
		done += fmt.Sprintf(" and %d more", len(urls)-1)
	}
	m.say("Opening mpv…")
	return func() tea.Msg {
		wait, err := m.player.play(urls, enqueue)
		return playedMsg{done, wait, err}
	}
}

// playInline hands this terminal to mpv. The interface cannot be used
// meanwhile, so the queue is kept here and follows the next video.
func (m *model) playInline(items []Item, title string, enqueue bool) tea.Cmd {
	if enqueue {
		m.queue = append(m.queue, items...)
		m.say("Queued after the next video: %s (%d in the queue)", title, len(m.queue))
		return nil
	}
	var urls []string
	for _, it := range append(slices.Clone(items), m.queue...) {
		if it.Kind == Video || it.Kind == Short {
			urls = append(urls, it.URL())
		}
	}
	m.queue = nil
	return tea.Exec(m.player.inline(m.tty, title, urls), func(err error) tea.Msg { return inlineDoneMsg{err} })
}

func (m *model) openBrowser(url string) tea.Cmd {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	return func() tea.Msg {
		return statusMsg{"Opened in the browser", exec.Command(name, url).Run()}
	}
}

func (m *model) copy(url string) tea.Cmd {
	name := "wl-copy"
	if runtime.GOOS == "darwin" {
		name = "pbcopy"
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, name)
		cmd.Stdin = strings.NewReader(url)
		return statusMsg{"Copied " + url, cmd.Run()}
	}
}
