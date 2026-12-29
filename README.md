# yt-tui

YouTube in the terminal: your recommendations, subscriptions, channels, history
and search, with thumbnails. Videos play in mpv, inside the same kitty window.

```sh
go build -o ~/.local/bin/yt-tui .
yt-tui                      # signed in through Firefox
yt-tui -browser chrome      # or any browser yt-dlp can read; also $YT_TUI_BROWSER
yt-tui -- --ytdl-format=bestaudio   # everything after -- goes to mpv
```

Needs `mpv` and `yt-dlp`.

## Keys

| Key | Does |
|---|---|
| `h` `j` `k` `l`, arrows, wheel | move, scroll |
| `ctrl+d` / `ctrl+u`, `g` / `G` | a screen down / up, first / last |
| `1`–`5`, `tab` / `shift+tab` | Home, Subscriptions, Channels, History, Search |
| `enter`, click | open a video's details and comments, a channel or a playlist; on a video's page, play |
| `shift+enter`, `alt+enter` | play straight away, on any page |
| `d` | on a video's page, unfold the description |
| `C` | on a video's page, write a comment |
| `a` | queue: plays after the current or next video |
| `w` | play in this window or a separate one |
| `P` | play everything from here on |
| `c` | the video's channel |
| `esc` | back |
| `/` | search |
| `A` | change account |
| `s` | show or hide Shorts (hidden at first) |
| `+` / `-` | bigger / smaller thumbnails |
| `o` / `y` | open in the browser / copy the link |
| `r` / `ctrl+l` | reload / redraw |
| `q` | quit; a separate mpv window keeps playing |

Terminals send `shift+enter` as plain `enter` unless told otherwise. In kitty.conf:

```
map shift+enter send_text all \e\r
```

## Comments

`C` opens a box: `enter` posts, `shift+enter` starts a new line, `esc` closes it
and keeps the draft until yt-tui quits. Before posting it asks once more, naming
the account, because comments are public. They cannot be edited or deleted here;
`o` opens the video in the browser for that. Posting is the only thing yt-tui
changes on YouTube.

## Playback

In kitty and Ghostty, mpv draws in the terminal itself; its usual keys work and
`q` returns to the list. `a` collects videos to play after the next one. `w`
switches to a separate mpv window, where the list stays usable and `a` adds to
what is playing. tmux and other terminals always use the separate window.

## Accounts

There is no login of its own: yt-tui uses the browser's YouTube session. `A`
lists every Google account signed in there and the channels they own. The choice
is remembered in `~/.local/state/yt-tui/state.json` and does not change the
browser's. To add an account, sign in to it in the browser, then press `A`, `r`.

Cookies are read through yt-dlp into a private temporary file, deleted at once,
and kept in memory. They are sent to youtube.com only.

mpv plays with the browser's default account, whichever one is chosen here, and
does not add what you watch to your YouTube history.

## Thumbnails

Real images in kitty and Ghostty, also inside tmux with
`set -g allow-passthrough on`. Elsewhere and over SSH, coloured half blocks.
`-images kitty|blocks|off` overrides the choice.

## When it breaks

yt-tui reads the same private API as youtube.com, which changes without notice.
`parse.go` finds items at any depth to survive most changes. If playback fails,
update yt-dlp first; mpv's log is `~/.local/state/yt-tui/mpv.log`.
