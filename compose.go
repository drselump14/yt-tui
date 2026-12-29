package main

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// composer is the box a comment is written in, on a video's page.
type composer struct {
	page    *page
	area    textarea.Model
	confirm bool // asking whether to post
	sending bool
}

type postedMsg struct {
	page *page
	text string
	acct Account
	err  error
}

// PostComment publishes text under the video that params belongs to.
func (c *Client) PostComment(ctx context.Context, params, text string, acct Account) error {
	res, err := c.innertube(ctx, "comment/create_comment",
		map[string]any{"createCommentParams": params, "commentText": text}, acct)
	if err != nil {
		return err
	}
	return postResult(res)
}

func postResult(res map[string]any) error {
	if str(dig(find(res, "actionResult"), "status")) == "STATUS_SUCCEEDED" {
		return nil
	}
	return errors.New("YouTube did not confirm the comment; reload with r to see whether it is there before posting again")
}

func (m *model) compose() tea.Cmd {
	p := m.page()
	v := p.video
	switch {
	case v == nil || v.detail == nil || v.loading && v.total == "" && len(v.comments) == 0:
		m.say("Still loading")
		return nil
	case v.detail.CommentsToken == "":
		m.say("Comments are off")
		return nil
	case v.postParams == "":
		m.say("%s cannot comment here; an account needs a YouTube channel for that (A changes account)", m.acct.Name)
		return nil
	}
	a := textarea.New()
	a.Placeholder = "Write a comment"
	a.Prompt = ""
	a.ShowLineNumbers = false
	a.CharLimit = 10000
	a.KeyMap.InsertNewline.SetKeys("alt+enter", "ctrl+j")
	a.SetValue(v.draft)
	m.writing = &composer{page: p, area: a}
	m.sizeComposer()
	return m.writing.area.Focus()
}

func (m *model) sizeComposer() {
	if w := m.writing; w != nil {
		w.area.SetWidth(max(min(m.width-4, 110), 10))
		w.area.SetHeight(min(5, max(m.layout().body-4, 1)))
	}
}

func (m *model) composeKey(k tea.KeyMsg) tea.Cmd {
	w := m.writing
	v := w.page.video
	switch {
	case w.sending:
		return nil
	case w.confirm:
		switch k.String() {
		case "y", "Y":
			w.confirm, w.sending = false, true
			params, text, acct, p := v.postParams, strings.TrimSpace(w.area.Value()), m.acct, w.page
			return func() tea.Msg {
				return postedMsg{p, text, acct, m.client.PostComment(context.Background(), params, text, acct)}
			}
		case "n", "N", "esc":
			w.confirm = false
		}
		return nil
	}
	switch k.String() {
	case "esc":
		v.draft = w.area.Value()
		m.writing = nil
		if strings.TrimSpace(v.draft) != "" {
			m.say("Draft kept; C continues it")
		}
		return nil
	case "enter":
		if strings.TrimSpace(w.area.Value()) != "" {
			w.confirm = true
		}
		return nil
	}
	var cmd tea.Cmd
	w.area, cmd = w.area.Update(k)
	return cmd
}

func (m *model) posted(msg postedMsg) {
	v := msg.page.video
	if msg.err != nil {
		v.draft = msg.text
		if m.writing != nil {
			m.writing.sending = false
		}
		m.fail(msg.err)
		return
	}
	v.draft = ""
	m.writing = nil
	author := msg.acct.Handle
	if author == "" {
		author = msg.acct.Name
	}
	v.comments = append([]Comment{{Author: author, When: "just now", Text: cleanLines(msg.text)}}, v.comments...)
	m.say("Comment posted as %s", msg.acct.Name)
}

func (m *model) composerLines() []string {
	w := m.writing
	hint := dim.Render("enter post  ·  shift+enter new line  ·  esc close, keeps the draft")
	switch {
	case w.sending:
		hint = "Posting…"
	case w.confirm:
		hint = accent.Render(fmt.Sprintf("Post this publicly as %s?", joinNonEmpty(" ", m.acct.Name, m.acct.Handle))) + "  y post  ·  n keep editing"
	}
	box := lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(red).Padding(0, 1)
	return append(strings.Split(box.Render(w.area.View()), "\n"), " "+hint)
}
