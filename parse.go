package main

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

type Kind int

const (
	Video Kind = iota
	Short
	Playlist
	Channel
)

type Item struct {
	Kind      Kind
	ID        string
	VideoID   string // first video of a playlist
	Title     string
	Channel   string
	ChannelID string
	Meta      string // views, date
	Badge     string // duration, LIVE, Mix
	Progress  int    // percent watched
	Thumb     string
	ThumbW    int
	Section   string // heading it stands under
}

func (it Item) URL() string {
	switch it.Kind {
	case Channel:
		return origin + "/channel/" + it.ID
	case Playlist:
		if it.VideoID != "" {
			return origin + "/watch?v=" + it.VideoID + "&list=" + it.ID
		}
		return origin + "/playlist?list=" + it.ID
	}
	return origin + "/watch?v=" + it.ID
}

type Result struct {
	Items   []Item
	Token   string // continuation, empty at the end
	Section string
}

// parsePage collects the items of a page. YouTube wraps them differently on
// every page and changes the wrapping often, so this looks for the items
// themselves at any depth.
func parsePage(res map[string]any, section string) Result {
	r := Result{Section: section}
	for _, root := range []string{"contents", "onResponseReceivedActions", "onResponseReceivedCommands", "onResponseReceivedEndpoints"} {
		r.walk(res[root])
	}
	return r
}

func (r *Result) add(it Item, ok bool) {
	if ok && it.ID != "" {
		it.Section = r.Section
		r.Items = append(r.Items, it)
	}
}

func (r *Result) walk(o any) {
	switch o := o.(type) {
	case []any:
		for _, x := range o {
			r.walk(x)
		}
	case map[string]any:
		keys := make([]string, 0, len(o))
		for k := range o {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			v, _ := o[k].(map[string]any)
			switch k {
			case "lockupViewModel":
				r.add(parseLockup(v))
			case "shortsLockupViewModel":
				r.add(parseShort(v))
			case "videoRenderer", "gridVideoRenderer", "compactVideoRenderer", "playlistVideoRenderer", "playlistPanelVideoRenderer":
				r.add(parseVideo(v), true)
			case "channelRenderer":
				r.add(parseChannel(v), true)
			case "continuationItemRenderer":
				if t := str(find(v, "token")); t != "" {
					r.Token = t
				}
			case "adSlotRenderer", "header":
			case "itemSectionRenderer":
				if h := text(dig(v, "header", "itemSectionHeaderRenderer", "title")); h != "" {
					r.Section = h
				}
				r.walk(v["contents"])
			default:
				r.walk(o[k])
			}
		}
	}
}

func parseLockup(v map[string]any) (Item, bool) {
	it := Item{ID: str(v["contentId"])}
	switch t := strings.TrimPrefix(str(v["contentType"]), "LOCKUP_CONTENT_TYPE_"); t {
	case "VIDEO":
	case "PLAYLIST", "PODCAST", "ALBUM":
		it.Kind = Playlist
		it.VideoID = str(find(v["rendererContext"], "videoId"))
		if it.VideoID == "" {
			it.VideoID = str(find(v["itemPlayback"], "videoId"))
		}
	default: // products and the like
		return it, false
	}
	meta := dig(v, "metadata", "lockupMetadataViewModel")
	it.Title = text(dig(meta, "title"))
	var parts []string
	rows, _ := dig(meta, "metadata", "contentMetadataViewModel", "metadataRows").([]any)
	for _, row := range rows {
		ps, _ := dig(row, "metadataParts").([]any)
		for _, p := range ps {
			if t := text(dig(p, "text")); t != "" {
				parts = append(parts, t)
			}
		}
	}
	if id := str(find(meta, "browseId")); strings.HasPrefix(id, "UC") {
		it.ChannelID = id
	}
	// A channel's own page leaves the channel out.
	if len(parts) > 0 && (it.ChannelID != "" || it.Kind == Playlist || len(rows) > 1) {
		it.Channel, parts = parts[0], parts[1:]
	}
	it.Meta = strings.Join(parts, " · ")
	it.Thumb, it.ThumbW = widest(find(v["contentImage"], "sources"))
	it.Badge = clean(str(dig(find(v["contentImage"], "thumbnailBadgeViewModel"), "text")))
	it.Progress = num(find(v["contentImage"], "startPercent"))
	return it, true
}

func parseShort(v map[string]any) (Item, bool) {
	id := str(dig(v, "onTap", "innertubeCommand", "reelWatchEndpoint", "videoId"))
	views := text(dig(v, "overlayMetadata", "secondaryText"))
	if views == "" {
		views = text(find(dig(v, "overlayMetadata", "secondRow"), "text"))
	}
	return Item{
		Kind:  Short,
		ID:    id,
		Title: text(dig(v, "overlayMetadata", "primaryText")),
		Meta:  views,
		Badge: "Short",
		Thumb: "https://i.ytimg.com/vi/" + id + "/hqdefault.jpg", ThumbW: 480,
	}, id != ""
}

func parseVideo(v map[string]any) Item {
	it := Item{ID: str(v["videoId"]), Title: text(v["title"]), Badge: text(v["lengthText"])}
	for _, k := range []string{"ownerText", "longBylineText", "shortBylineText"} {
		if it.Channel == "" {
			it.Channel = text(v[k])
			it.ChannelID = str(find(v[k], "browseId"))
		}
	}
	var parts []string
	for _, k := range []string{"shortViewCountText", "publishedTimeText"} {
		if t := text(v[k]); t != "" {
			parts = append(parts, t)
		}
	}
	it.Meta = strings.Join(parts, " · ")
	if it.Badge == "" {
		it.Badge = text(dig(find(v["thumbnailOverlays"], "thumbnailOverlayTimeStatusRenderer"), "text"))
	}
	it.Progress = num(find(v["thumbnailOverlays"], "percentDurationWatched"))
	it.Thumb, it.ThumbW = widest(dig(v, "thumbnail", "thumbnails"))
	if dig(v, "navigationEndpoint", "reelWatchEndpoint") != nil {
		it.Kind = Short
	}
	return it
}

func parseChannel(v map[string]any) Item {
	it := Item{Kind: Channel, ID: str(v["channelId"]), Title: text(v["title"])}
	it.ChannelID = it.ID
	// YouTube puts the handle in the subscriber field, and the subscribers in
	// the video field.
	it.Channel, it.Meta = text(v["subscriberCountText"]), text(v["videoCountText"])
	it.Thumb, it.ThumbW = widest(dig(v, "thumbnail", "thumbnails"))
	return it
}

func parseAccounts(res any) []Account {
	var out []Account
	for _, x := range findAll(res, "accountItem") {
		a := Account{
			Key:    str(find(x, "obfuscatedGaiaId")),
			Name:   text(dig(x, "accountName")),
			Handle: text(dig(x, "channelHandle")),
			PageID: str(find(x, "pageId")),
		}
		a.Active, _ = dig(x, "isSelected").(bool)
		if u, err := url.Parse(str(find(x, "signinUrl"))); err == nil {
			a.AuthUser, _ = strconv.Atoi(u.Query().Get("authuser"))
		}
		if a.Key != "" {
			out = append(out, a)
		}
	}
	return out
}

// Helpers for untyped JSON: each returns a zero value when something is missing.

func dig(o any, path ...string) any {
	for _, k := range path {
		m, _ := o.(map[string]any)
		o = m[k]
	}
	return o
}

// find returns the first value stored under key, at any depth.
func find(o any, key string) any {
	if all := findAll(o, key); len(all) > 0 {
		return all[0]
	}
	return nil
}

func findAll(o any, key string) []any {
	var out []any
	switch o := o.(type) {
	case []any:
		for _, x := range o {
			out = append(out, findAll(x, key)...)
		}
	case map[string]any:
		if v, ok := o[key]; ok {
			out = append(out, v)
		}
		keys := make([]string, 0, len(o))
		for k := range o {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if k != key {
				out = append(out, findAll(o[k], key)...)
			}
		}
	}
	return out
}

func str(o any) string { s, _ := o.(string); return s }
func num(o any) int    { f, _ := o.(float64); return int(f) }

// text reads any of YouTube's three text shapes.
func text(o any) string {
	if s := str(dig(o, "content")); s != "" {
		return clean(s)
	}
	if s := str(dig(o, "simpleText")); s != "" {
		return clean(s)
	}
	runs, _ := dig(o, "runs").([]any)
	var b strings.Builder
	for _, r := range runs {
		b.WriteString(str(dig(r, "text")))
	}
	return clean(b.String())
}

// clean makes text from the network safe to print: no control sequences, and
// none of the invisible characters terminals disagree on the width of.
func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return ' '
		case unicode.Is(unicode.Cc, r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r),
			unicode.Is(unicode.Variation_Selector, r), r == unicode.ReplacementChar:
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func widest(o any) (string, int) {
	list, _ := o.([]any)
	best, w := "", -1
	for _, x := range list {
		if n := num(dig(x, "width")); n > w {
			best, w = str(dig(x, "url")), n
		}
	}
	if strings.HasPrefix(best, "//") {
		best = "https:" + best
	}
	return best, max(w, 0)
}
