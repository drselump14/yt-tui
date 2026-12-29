package main

import (
	"bufio"
	"context"
	"encoding/json"
	"image"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const historyJSON = `{"contents":{"x":[
 {"itemSectionRenderer":{"header":{"itemSectionHeaderRenderer":{"title":{"runs":[{"text":"Yesterday"}]}}},"contents":[
  {"lockupViewModel":{"contentId":"vid1","contentType":"LOCKUP_CONTENT_TYPE_VIDEO",
    "contentImage":{"thumbnailViewModel":{"image":{"sources":[{"url":"https://a/s.jpg","width":168},{"url":"https://a/l.jpg","width":246}]},
      "overlays":[{"o":{"startPercent":32,"thumbnailBadgeViewModel":{"text":"15:26"}}}]}},
    "metadata":{"lockupMetadataViewModel":{"title":{"content":"One\u001b[31m"},"metadata":{"contentMetadataViewModel":{"metadataRows":[
      {"metadataParts":[{"text":{"content":"Chan","commandRuns":[{"browseEndpoint":{"browseId":"UCabc"}}]}},{"text":{"content":"1M views"}}]}]}}}}}},
  {"videoRenderer":{"videoId":"sh1","title":{"runs":[{"text":"A short"}]},"navigationEndpoint":{"reelWatchEndpoint":{"videoId":"sh1"}}}},
  {"lockupViewModel":{"contentId":"sku","contentType":"LOCKUP_CONTENT_TYPE_SKU"}}]}},
 {"itemSectionRenderer":{"header":{"itemSectionHeaderRenderer":{"title":{"simpleText":"Thursday"}}},"contents":[]}},
 {"continuationItemRenderer":{"continuationEndpoint":{"continuationCommand":{"token":"T1"}}}}]}}`

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestParseHistory(t *testing.T) {
	r := parsePage(decode(t, historyJSON), "")
	if len(r.Items) != 2 || r.Token != "T1" || r.Section != "Thursday" {
		t.Fatalf("got %d items, token %q, section %q", len(r.Items), r.Token, r.Section)
	}
	want := Item{ID: "vid1", Title: "One[31m", Channel: "Chan", ChannelID: "UCabc", Meta: "1M views",
		Badge: "15:26", Progress: 32, Thumb: "https://a/l.jpg", ThumbW: 246, Section: "Yesterday"}
	if r.Items[0] != want {
		t.Errorf("got %+v\nwant %+v", r.Items[0], want)
	}
	if r.Items[1].Kind != Short {
		t.Errorf("short not recognised: %+v", r.Items[1])
	}
}

func TestParseChannelPageHasNoChannelRow(t *testing.T) {
	r := parsePage(decode(t, `{"contents":{"lockupViewModel":{"contentId":"v","contentType":"LOCKUP_CONTENT_TYPE_VIDEO",
	 "metadata":{"lockupMetadataViewModel":{"metadata":{"contentMetadataViewModel":{"metadataRows":[{"metadataParts":[
	 {"text":{"content":"3K views"}},{"text":{"content":"1 year ago"}}]}]}}}}}}}`), "")
	if it := r.Items[0]; it.Channel != "" || it.Meta != "3K views · 1 year ago" {
		t.Errorf("got %+v", it)
	}
}

func TestParseAccounts(t *testing.T) {
	as := parseAccounts(decode(t, `{"a":[
	 {"accountItem":{"accountName":{"simpleText":"Main"},"isSelected":false,"t":[{"obfuscatedGaiaId":"1"},{"signinUrl":"/signin?x=1&authuser=1&next=%2F"}]}},
	 {"accountItem":{"accountName":{"simpleText":"Page"},"isSelected":true,"t":[{"pageId":"77"},{"obfuscatedGaiaId":"2"}]}}]}`))
	if len(as) != 2 || as[0].AuthUser != 1 || as[1].PageID != "77" || !as[1].Active {
		t.Errorf("got %+v", as)
	}
}

func TestCookies(t *testing.T) {
	c := parseCookies(strings.NewReader("# Netscape\n" +
		"#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t0\tSID\ts\n" +
		".youtube.com\tTRUE\t/\tTRUE\t0\tSAPISID\tabc\n" +
		".bank.example\tTRUE\t/\tTRUE\t0\tsecret\tx\n"))
	if got := c.header(); got != "SAPISID=abc; SID=s" {
		t.Errorf("header %q", got)
	}
	// sha1("1000 abc https://www.youtube.com")
	if got := c.authorization(time.Unix(1000, 0)); !strings.HasPrefix(got, "SAPISIDHASH 1000_") || len(got) != len("SAPISIDHASH 1000_")+40 {
		t.Errorf("authorization %q", got)
	}
}

func testModel(t *testing.T, w, h int) *model {
	m := newModel(newClient("firefox"), newThumbnailer(nil, false, false), &player{dir: t.TempDir()}, filepath.Join(t.TempDir(), "s.json"))
	m.ready, m.width, m.height = true, w, h
	p := m.page()
	p.loaded = true
	for i := range 30 {
		it := Item{ID: string(rune('a' + i)), Title: "日本語のとても長いタイトル and a lot of English words to wrap", Channel: "C", Meta: "1 view", Badge: "1:00", Section: "Today"}
		if i > 6 {
			it.Section = "Yesterday"
		}
		if i%5 == 4 {
			it.Kind = Short
		}
		p.items = append(p.items, it)
	}
	return m
}

func TestViewFillsScreen(t *testing.T) {
	for _, s := range [][2]int{{160, 50}, {80, 24}, {41, 12}, {20, 6}, {5, 3}} {
		m := testModel(t, s[0], s[1])
		for range 12 {
			lines := strings.Split(m.View(), "\n")
			if len(lines) != s[1] && s[1] > 3 {
				t.Fatalf("%v: %d lines", s, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > s[0] {
					t.Fatalf("%v: line %d wide: %q", s, w, l)
				}
			}
			m.move("j")
			m.scroll()
		}
	}
}

func TestMoveStaysInsideAndHidesShorts(t *testing.T) {
	m := testModel(t, 160, 50)
	if n := len(m.shown(m.page())); n != 24 {
		t.Fatalf("%d shown", n)
	}
	m.move("l")
	m.move("l")
	m.move("j") // the first section's second row is shorter
	if c := m.page().cursor; c != 5 {
		t.Errorf("cursor %d after j", c)
	}
	m.move("G")
	m.move("j")
	m.move("l")
	if c := m.page().cursor; c != 23 {
		t.Errorf("cursor %d at the end", c)
	}
	m.toggleShorts()
	if c := m.page().cursor; m.page().items[c].ID != string(rune('a'+28)) {
		t.Errorf("cursor moved to %d", c)
	}
}

func TestSwitchAccountDropsOldAnswers(t *testing.T) {
	m := testModel(t, 100, 40)
	m.acct = Account{Key: "1"}
	old := m.page()
	m.use(Account{Key: "2"})
	m.Update(pageMsg{page: old, seq: old.seq, res: Result{Items: []Item{{ID: "leak"}}}})
	if len(m.page().items) != 0 || !m.page().loading {
		t.Error("the new account shows the old one's page")
	}
}

func TestReloadIgnoresOlderAnswer(t *testing.T) {
	m := testModel(t, 100, 40)
	p := m.page()
	m.load(p, false)
	first := p.seq
	m.load(p, false)
	m.gotPage(pageMsg{page: p, seq: first, res: Result{}})
	if !p.loading || len(p.items) == 0 {
		t.Error("an older answer was used")
	}
}

func TestSearchKeysAreText(t *testing.T) {
	m := testModel(t, 100, 40)
	for _, r := range "/quit" {
		m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m.key(tea.KeyMsg{Type: tea.KeyEnter})
	if m.tab != tabSearch || m.page().req.Body["query"] != "quit" {
		t.Errorf("tab %d, req %+v", m.tab, m.page().req)
	}
}

func TestHalfBlocksSize(t *testing.T) {
	for _, r := range []image.Rectangle{image.Rect(0, 0, 320, 180), image.Rect(0, 0, 88, 88), image.Rect(0, 0, 10, 300)} {
		lines := halfBlocks(image.NewRGBA(r), 36, 10)
		if len(lines) != 10 {
			t.Fatalf("%d lines", len(lines))
		}
		for _, l := range lines {
			if w := ansi.StringWidth(l); w != 36 {
				t.Errorf("%v: width %d", r, w)
			}
		}
	}
}

func TestCrop(t *testing.T) {
	if b := crop(image.NewRGBA(image.Rect(0, 0, 480, 360)), 16, 9).Bounds(); b.Dx() != 480 || b.Dy() != 270 || b.Min.Y != 45 {
		t.Errorf("got %v", b)
	}
}

func TestKittySupported(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	for _, c := range []struct {
		env    func(string) string
		inTmux bool
		tmux   string
		want   bool
	}{
		{env("TERM", "xterm-kitty"), false, "", true},
		{env("TERM", "xterm-kitty", "TMUX", "inherited"), false, "", true},
		{env("TERM", "xterm-kitty", "SSH_CONNECTION", "x"), false, "", false},
		{env("TERM", "tmux-256color", "TMUX", "x"), true, "xterm-kitty|on\n", true},
		{env("TERM", "tmux-256color", "TMUX", "x"), true, "xterm-kitty|off\n", false},
		{env("TERM", "xterm-256color"), false, "", false},
	} {
		if got := kittySupported(c.env, c.inTmux, func() string { return c.tmux }); got != c.want {
			t.Errorf("%q: got %v", c.tmux, got)
		}
	}
}

func TestPlayerUsesRunningMpv(t *testing.T) {
	dir, err := os.MkdirTemp("", "yt") // t.TempDir is too long for a socket
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	p := &player{dir: dir}
	ln, err := net.Listen("unix", p.socket())
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	got := make(chan string, 10)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			got <- sc.Text()
			_, _ = c.Write([]byte("{\"event\":\"start-file\"}\n{\"error\":\"success\",\"request_id\":1}\n"))
		}
		close(got)
	}()
	wait, err := p.play([]string{"u1", "u2"}, false)
	if err != nil || wait != nil {
		t.Fatalf("wait %v, err %v", wait != nil, err)
	}
	var all []string
	for s := range got {
		all = append(all, s)
	}
	s := strings.Join(all, "\n")
	if len(all) != 3 || !strings.Contains(s, `"loadfile","u1","replace"`) || !strings.Contains(s, `"loadfile","u2","append-play"`) {
		t.Errorf("mpv got:\n%s", s)
	}
}

func TestInlineQueueFollowsNextVideo(t *testing.T) {
	m := testModel(t, 100, 40)
	m.tty = &lockedTTY{}
	if cmd := m.play([]Item{{ID: "q1"}}, true); cmd != nil || len(m.queue) != 1 {
		t.Fatalf("queue %v", m.queue)
	}
	if m.play([]Item{{ID: "v"}, {ID: "list", Kind: Playlist}}, false) == nil || m.queue != nil {
		t.Errorf("queue kept after playing: %v", m.queue)
	}
}

func TestEnterOpensThenPlays(t *testing.T) {
	m := testModel(t, 120, 40)
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	m.Update(enter)
	if len(m.stack) != 1 || m.page().video == nil || m.page().video.item.ID != "a" {
		t.Fatal("enter did not open the video's page")
	}
	if m.status != "" {
		t.Errorf("already playing: %q", m.status)
	}
	m.Update(enter)
	if m.status != "Opening mpv…" || len(m.stack) != 1 {
		t.Errorf("second enter: status %q, stack %d", m.status, len(m.stack))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	if m.status != "Opening mpv…" || len(m.stack) != 0 {
		t.Errorf("shift+enter: status %q, stack %d", m.status, len(m.stack))
	}
}

func TestClickHitsTheCardDrawnThere(t *testing.T) {
	m := testModel(t, 160, 50)
	items := m.shown(m.page())
	for i := range items {
		items[i].Title = "T" + items[i].ID
	}
	m.page().items = items
	for y, line := range strings.Split(m.View(), "\n") {
		for i, it := range items {
			if at := strings.Index(ansi.Strip(line), " T"+it.ID+" "); at >= 0 {
				x := ansi.StringWidth(ansi.Strip(line)[:at]) + 1
				if got := m.itemAt(x, y); got != i {
					t.Errorf("%s at %d,%d: got %d, want %d", it.ID, x, y, got, i)
				}
			}
		}
	}
	if m.tabAt(3) != tabHome || m.tabAt(11) != tabSubs || m.tabAt(9) != -1 {
		t.Errorf("tabs: %d %d %d", m.tabAt(3), m.tabAt(11), m.tabAt(9))
	}
}

func TestParseComments(t *testing.T) {
	c := parseComments(decode(t, `{"onResponseReceivedEndpoints":[
	 {"reloadContinuationItemsCommand":{"continuationItems":[{"commentsHeaderRenderer":{"countText":{"runs":[{"text":"2"},{"text":" Comments"}]}}}]}},
	 {"reloadContinuationItemsCommand":{"continuationItems":[
	  {"commentThreadRenderer":{"commentViewModel":{"commentViewModel":{"commentKey":"k2","pinnedText":"Pinned"}},"replies":{"x":{"continuationItemRenderer":{"token":"REPLIES"}}}}},
	  {"commentThreadRenderer":{"commentViewModel":{"commentViewModel":{"commentKey":"k1"}}}},
	  {"continuationItemRenderer":{"c":{"token":"NEXT"}}}]}}],
	 "frameworkUpdates":{"m":[
	  {"commentEntityPayload":{"key":"k1","author":{"displayName":"@one"},"properties":{"content":{"content":"a\n\u001b[2Jb"}}}},
	  {"commentEntityPayload":{"key":"k2","author":{"displayName":"@two","isCreator":true},"properties":{"content":{"content":"x"}},"toolbar":{"likeCountNotliked":"5"}}}]}}`))
	if c.Total != "2 Comments" || c.Token != "NEXT" || len(c.List) != 2 {
		t.Fatalf("got %+v", c)
	}
	if a, b := c.List[0], c.List[1]; a.Author != "@two" || !a.Pinned || !a.Creator || a.Likes != "5" || b.Text != "a\n[2Jb" {
		t.Errorf("got %+v", c.List)
	}
}

func TestDetailFitsAndScrolls(t *testing.T) {
	for _, s := range [][2]int{{160, 50}, {60, 20}, {24, 10}} {
		m := testModel(t, s[0], s[1])
		m.open(m.page().items[0])
		p := m.page()
		m.Update(detailMsg{page: p, seq: p.seq, d: Detail{Title: strings.Repeat("長い title ", 20), Description: strings.Repeat("https://example.com/a-very-long-address/without/spaces\n", 30), CommentsToken: "t"}})
		m.Update(commentsMsg{page: p, seq: p.seq, c: Comments{List: []Comment{{Author: "@a", Text: strings.Repeat("ことば words ", 60)}}}})
		for _, k := range []string{"g", "d", "G", "j", "k"} {
			m.detailKey(p, k)
			lines := strings.Split(m.View(), "\n")
			if len(lines) != s[1] {
				t.Fatalf("%v %s: %d lines", s, k, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > s[0] {
					t.Fatalf("%v: %d wide", s, w)
				}
			}
		}
	}
}

// writeTo makes a model on a video's page whose client talks to the given server.
func writeTo(t *testing.T, h http.HandlerFunc) *model {
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	m := testModel(t, 120, 40)
	m.acct = Account{Key: "1", Name: "Me", Handle: "@me", PageID: "77"}
	hc := srv.Client()
	tr := hc.Transport.(*http.Transport)
	tr.TLSClientConfig.InsecureSkipVerify = true
	tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	m.client.http, m.client.jar, m.client.jarAt = hc, cookies{"SAPISID": "x"}, time.Now()
	m.open(m.page().items[0])
	p := m.page()
	m.Update(detailMsg{page: p, seq: p.seq, d: Detail{CommentsToken: "t"}})
	m.Update(commentsMsg{page: p, seq: p.seq, c: Comments{Total: "0 Comments", Post: "PARAMS"}})
	return m
}

func press(m *model, keys ...string) (cmd tea.Cmd) {
	for _, k := range keys {
		switch k {
		case "enter":
			cmd = m.key(tea.KeyMsg{Type: tea.KeyEnter})
		case "shift+enter":
			cmd = m.key(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
		case "esc":
			cmd = m.key(tea.KeyMsg{Type: tea.KeyEsc})
		default:
			for _, r := range k {
				cmd = m.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			}
		}
	}
	return cmd
}

func TestCommentIsPostedOnlyAfterConfirming(t *testing.T) {
	var got []string
	m := writeTo(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(b, &body)
		got = append(got, r.URL.Path+"|"+r.Header.Get("X-Goog-PageId")+"|"+str(body["createCommentParams"])+"|"+str(body["commentText"]))
		_, _ = w.Write([]byte(`{"actionResult":{"status":"STATUS_SUCCEEDED"}}`))
	})
	press(m, "C", "quit yes", "shift+enter", "two", "enter")
	if !m.writing.confirm || !strings.Contains(m.View(), "publicly as Me @me") {
		t.Fatal("no confirmation naming the account")
	}
	if press(m, "n") != nil || press(m, "enter", "enter") != nil {
		t.Fatal("something was sent without y")
	}
	cmd := press(m, "y")
	if press(m, "y") != nil {
		t.Error("a second y sends again")
	}
	m.Update(cmd())
	if len(got) != 1 || got[0] != "/youtubei/v1/comment/create_comment|77|PARAMS|quit yes\ntwo" {
		t.Errorf("sent %q", got)
	}
	if c := m.page().video.comments; m.writing != nil || len(c) != 1 || c[0].Author != "@me" {
		t.Errorf("after posting: %+v", c)
	}
}

func TestFailedCommentKeepsText(t *testing.T) {
	calls := 0
	m := writeTo(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"actions":[]}`))
	})
	m.Update(press(m, "C", "hello", "enter", "y")())
	if calls != 1 || !m.isErr || m.writing == nil || m.writing.area.Value() != "hello" || len(m.page().video.comments) != 0 {
		t.Errorf("calls %d, error %v, status %q", calls, m.isErr, m.status)
	}
	press(m, "esc", "C")
	if m.writing.area.Value() != "hello" {
		t.Error("draft lost")
	}
}

func TestCannotCommentWithoutChannel(t *testing.T) {
	m := writeTo(t, nil)
	m.page().video.postParams = ""
	press(m, "C")
	if m.writing != nil || !strings.Contains(m.status, "channel") {
		t.Errorf("status %q", m.status)
	}
}

func TestComposerFits(t *testing.T) {
	m := writeTo(t, nil)
	press(m, "C", strings.Repeat("ことば words ", 40))
	for _, s := range [][2]int{{160, 50}, {60, 14}, {24, 8}} {
		m.Update(tea.WindowSizeMsg{Width: s[0], Height: s[1]})
		lines := strings.Split(m.View(), "\n")
		if len(lines) != s[1] {
			t.Errorf("%v: %d lines", s, len(lines))
		}
	}
}
