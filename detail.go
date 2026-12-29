package main

import (
	"context"
	"fmt"
	"math"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Detail is what a video's own page adds to its Item.
type Detail struct {
	Title, Channel, ChannelID, Subscribers string
	Views, Date, Likes                     string
	Description                            string
	CommentsToken                          string // empty: comments are off
}

type Comment struct {
	Author, When, Text, Likes, Replies string
	Pinned, Creator                    bool
}

type Comments struct {
	List  []Comment
	Total string
	Token string
	Post  string // what posting needs; empty if this account cannot comment
}

func (c *Client) Detail(ctx context.Context, id string, acct Account) (Detail, error) {
	res, err := c.innertube(ctx, "next", map[string]any{"videoId": id}, acct)
	if err != nil {
		return Detail{}, err
	}
	return parseDetail(res), nil
}

func (c *Client) Comments(ctx context.Context, token string, acct Account) (Comments, error) {
	res, err := c.innertube(ctx, "next", map[string]any{"continuation": token}, acct)
	if err != nil {
		return Comments{}, err
	}
	return parseComments(res), nil
}

func parseDetail(res map[string]any) Detail {
	first := find(res, "videoPrimaryInfoRenderer")
	second := find(res, "videoSecondaryInfoRenderer")
	owner := dig(second, "owner", "videoOwnerRenderer")
	d := Detail{
		Title:       text(dig(first, "title")),
		Channel:     text(dig(owner, "title")),
		ChannelID:   str(dig(owner, "navigationEndpoint", "browseEndpoint", "browseId")),
		Subscribers: text(dig(owner, "subscriberCountText")),
		Views:       text(dig(first, "viewCount", "videoViewCountRenderer", "viewCount")),
		Date:        text(dig(first, "dateText")),
		Likes:       clean(str(dig(find(find(first, "likeButtonViewModel"), "defaultButtonViewModel"), "buttonViewModel", "title"))),
		Description: cleanLines(str(dig(second, "attributedDescription", "content"))),
	}
	if d.Likes == "Like" { // the owner hides the count
		d.Likes = ""
	}
	for _, s := range findAll(res, "itemSectionRenderer") {
		if d.CommentsToken == "" && str(dig(s, "sectionIdentifier")) == "comment-item-section" {
			d.CommentsToken = str(find(s, "token"))
		}
	}
	return d
}

// parseComments joins the threads, which give the order, with the texts, which
// come separately.
func parseComments(res map[string]any) Comments {
	out := Comments{Total: text(dig(find(res, "commentsHeaderRenderer"), "countText"))}
	out.Post = str(dig(find(dig(find(res, "commentsHeaderRenderer"), "createRenderer"), "createCommentEndpoint"), "createCommentParams"))
	texts := map[string]any{}
	for _, p := range findAll(res["frameworkUpdates"], "commentEntityPayload") {
		texts[str(dig(p, "key"))] = p
	}
	for _, list := range findAll(res["onResponseReceivedEndpoints"], "continuationItems") {
		items, _ := list.([]any)
		for _, x := range items {
			if next := dig(x, "continuationItemRenderer"); next != nil {
				out.Token = str(find(next, "token"))
				continue
			}
			view := dig(x, "commentThreadRenderer", "commentViewModel", "commentViewModel")
			p := texts[str(dig(view, "commentKey"))]
			if p == nil {
				continue
			}
			creator, _ := dig(p, "author", "isCreator").(bool)
			out.List = append(out.List, Comment{
				Author:  clean(str(dig(p, "author", "displayName"))),
				When:    clean(str(dig(p, "properties", "publishedTime"))),
				Text:    cleanLines(str(dig(p, "properties", "content", "content"))),
				Likes:   clean(str(dig(p, "toolbar", "likeCountNotliked"))),
				Replies: clean(str(dig(p, "toolbar", "replyCount"))),
				Pinned:  dig(view, "pinnedText") != nil,
				Creator: creator,
			})
		}
	}
	return out
}

func cleanLines(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = clean(lines[i])
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// video is the state of a page that shows one video.
type video struct {
	item     Item
	detail   *Detail // nil until loaded
	comments []Comment
	total    string
	token    string
	loading  bool // comments
	err      error
	full     bool // the whole description
	scroll   int

	postParams string
	draft      string
}

type (
	detailMsg struct {
		page *page
		seq  int
		d    Detail
		err  error
	}
	commentsMsg struct {
		page *page
		seq  int
		c    Comments
		err  error
	}
	playItemsMsg struct {
		items []Item
		err   error
	}
)

func (m *model) loadDetail(p *page) tea.Cmd {
	m.seq++
	p.loading, p.err, p.seq = true, nil, m.seq
	id, seq, acct := p.video.item.ID, m.seq, m.acct
	return func() tea.Msg {
		d, err := m.client.Detail(context.Background(), id, acct)
		return detailMsg{p, seq, d, err}
	}
}

func (m *model) gotDetail(msg detailMsg) tea.Cmd {
	p, v := msg.page, msg.page.video
	if msg.seq != p.seq {
		return nil
	}
	p.loading, p.loaded, p.err = false, true, msg.err
	if msg.err != nil {
		return nil
	}
	v.detail, v.comments, v.token, v.err = &msg.d, nil, msg.d.CommentsToken, nil
	if v.item.ChannelID == "" {
		v.item.ChannelID = msg.d.ChannelID
	}
	if v.item.Channel == "" {
		v.item.Channel = msg.d.Channel
	}
	return m.loadComments(p)
}

func (m *model) loadComments(p *page) tea.Cmd {
	v := p.video
	if v.loading || v.token == "" || v.err != nil {
		return nil
	}
	v.loading = true
	token, seq, acct := v.token, p.seq, m.acct
	return func() tea.Msg {
		c, err := m.client.Comments(context.Background(), token, acct)
		return commentsMsg{p, seq, c, err}
	}
}

func (m *model) gotComments(msg commentsMsg) {
	v := msg.page.video
	v.loading = false
	if msg.seq != msg.page.seq {
		return
	}
	if v.err = msg.err; v.err != nil {
		return
	}
	v.comments = append(v.comments, msg.c.List...)
	v.token = msg.c.Token
	if msg.c.Total != "" {
		v.total = msg.c.Total
	}
	if msg.c.Post != "" {
		v.postParams = msg.c.Post
	}
}

// detailThumb is the size of the picture on a video's page.
func (m *model) detailThumb() (cols, rows int) {
	if m.thumbs == nil {
		return 0, 0
	}
	cols = min(56, m.width/2-2)
	rows = int(math.Round(float64(cols) * 9 / 16 / m.aspect))
	if cols < 10 || rows > m.height-6 {
		return 0, 0
	}
	return cols, rows
}

func wrap(s string, w int) []string {
	return strings.Split(ansi.Wrap(s, max(w, 1), ""), "\n")
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, s := range parts {
		if s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, sep)
}

func counted(n, one, many string) string {
	if n == "1" {
		return n + " " + one
	}
	return n + " " + many
}

// detailLines lays the whole page out; the view shows a part of it.
func (m *model) detailLines(p *page) []string {
	const margin, readable, folded = 2, 110, 4
	v := p.video
	cols, rows := m.detailThumb()
	pad := strings.Repeat(" ", margin)
	width := max(min(m.width-2*margin, readable), 10)

	side := max(m.width-2*margin, 10)
	if cols > 0 {
		side = max(m.width-cols-3*margin, 10)
	}
	d := v.detail
	if d == nil {
		d = &Detail{Views: v.item.Meta}
	}
	title := d.Title
	if title == "" {
		title = v.item.Title
	}
	var info []string
	for _, s := range wrap(title, side) {
		info = append(info, bold.Render(s))
	}
	likes := ""
	if d.Likes != "" {
		likes = counted(d.Likes, "like", "likes")
	}
	length := v.item.Badge
	if v.item.Progress > 0 {
		length = joinNonEmpty(" · ", length, fmt.Sprintf("%d%% watched", v.item.Progress))
	}
	info = append(info, "",
		joinNonEmpty("  ", v.item.Channel, dim.Render(d.Subscribers)),
		dim.Render(joinNonEmpty(" · ", d.Views, d.Date, likes)),
		dim.Render(length), "",
		accent.Render("▶ enter plays")+dim.Render("  a queue  c channel  C comment  esc back"))

	var out []string
	if cols > 0 {
		var pic []string
		if t := m.images[thumbKey(v.item, cols, rows)]; t != nil {
			pic = t.lines
		}
		for i := range max(rows, len(info)) {
			left, right := strings.Repeat(" ", cols), ""
			if i < len(pic) {
				left = pic[i]
			}
			if i < len(info) {
				right = info[i]
			}
			out = append(out, pad+left+pad+right)
		}
	} else {
		for _, s := range info {
			out = append(out, pad+s)
		}
	}
	out = append(out, "")
	if p.err != nil {
		return append(out, pad+accent.Render(p.err.Error()+" (r reloads)"))
	}
	if v.detail == nil {
		return append(out, pad+dim.Render("Loading details…"))
	}

	if d.Description != "" {
		lines := wrap(d.Description, width)
		more := len(lines) - folded
		if more > 1 && !v.full {
			lines = lines[:folded]
		}
		for _, s := range lines {
			out = append(out, pad+s)
		}
		if more > 1 {
			out = append(out, pad+dim.Render(map[bool]string{
				false: fmt.Sprintf("d shows %d more lines", more), true: "d folds this"}[v.full]))
		}
		out = append(out, "")
	}

	switch {
	case d.CommentsToken == "":
		return append(out, pad+dim.Render("Comments are off"))
	case v.total != "":
		out = append(out, pad+bold.Render(v.total))
	default:
		out = append(out, pad+bold.Render("Comments"))
	}
	for _, c := range v.comments {
		head := bold.Render(c.Author)
		if c.Creator {
			head = accent.Render(c.Author + " (creator)")
		}
		tail := c.When
		if c.Likes != "" && c.Likes != "0" {
			tail += " · " + counted(c.Likes, "like", "likes")
		}
		if c.Replies != "" && c.Replies != "0" {
			tail += " · " + counted(c.Replies, "reply", "replies")
		}
		if c.Pinned {
			tail += " · pinned"
		}
		out = append(out, "", pad+head+"  "+dim.Render(tail))
		for _, s := range wrap(c.Text, width) {
			out = append(out, pad+s)
		}
	}
	switch {
	case v.err != nil:
		out = append(out, "", pad+accent.Render(v.err.Error()+" (r reloads)"))
	case v.loading:
		out = append(out, "", pad+dim.Render("Loading comments…"))
	case len(v.comments) == 0:
		out = append(out, "", pad+dim.Render("No comments yet"))
	}
	return out
}

func (m *model) scrollDetail(p *page, by int) {
	last := max(len(m.detailLines(p))-m.layout().body, 0)
	p.video.scroll = min(max(p.video.scroll+by, 0), last)
}

// moreComments loads the next part once the end is less than a screen away.
func (m *model) moreComments(p *page) tea.Cmd {
	v := p.video
	if v.detail == nil || p.err != nil {
		return nil
	}
	if body := m.layout().body; v.scroll+2*body < len(m.detailLines(p)) {
		return nil
	}
	return m.loadComments(p)
}

func (m *model) detailKey(p *page, s string) tea.Cmd {
	body := m.layout().body
	switch s {
	case "enter":
		return m.play([]Item{p.video.item}, false)
	case "C":
		return m.compose()
	case "d":
		p.video.full = !p.video.full
	case "j", "down", "ctrl+n":
		m.scrollDetail(p, 1)
	case "k", "up", "ctrl+p":
		m.scrollDetail(p, -1)
	case "ctrl+d", "ctrl+f", "pgdown", " ":
		m.scrollDetail(p, body-2)
	case "ctrl+u", "ctrl+b", "pgup":
		m.scrollDetail(p, 2-body)
	case "g", "home":
		p.video.scroll = 0
	case "G", "end":
		m.scrollDetail(p, 1<<20)
	default:
		return m.actOn(p.video.item, s)
	}
	return nil
}
