package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const origin = "https://www.youtube.com"

// cookies are the browser's youtube.com cookies, by name. They stay in memory.
type cookies map[string]string

// browserCookies reads them through yt-dlp, which knows how every browser
// stores and encrypts its cookies.
func browserCookies(ctx context.Context, browser string) (cookies, error) {
	dir, err := os.MkdirTemp("", "yt-tui-") // mode 0700
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "cookies.txt")
	// Without a URL yt-dlp writes the file, then exits with a usage error, so
	// the file decides whether this worked.
	out, runErr := exec.CommandContext(ctx, "yt-dlp", "--ignore-config",
		"--cookies-from-browser", browser, "--cookies", file).CombinedOutput()
	if errors.Is(runErr, exec.ErrNotFound) {
		return nil, errors.New("yt-dlp is not installed")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("read %s cookies: %s", browser, lastLine(out))
	}
	c := parseCookies(bytes.NewReader(data))
	if c["SAPISID"] == "" && c["__Secure-3PAPISID"] == "" {
		return nil, fmt.Errorf("not signed in to YouTube in %s: sign in there, then press r", browser)
	}
	return c, nil
}

// parseCookies reads the Netscape cookie format, keeping youtube.com only.
func parseCookies(r io.Reader) cookies {
	c := cookies{}
	sc := bufio.NewScanner(r)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := strings.TrimPrefix(sc.Text(), "#HttpOnly_")
		f := strings.Split(line, "\t")
		if strings.HasPrefix(line, "#") || len(f) != 7 {
			continue
		}
		if d := strings.TrimPrefix(f[0], "."); d == "youtube.com" || d == "www.youtube.com" {
			c[f[5]] = f[6]
		}
	}
	return c
}

func (c cookies) header() string {
	parts := make([]string, 0, len(c))
	for k, v := range c {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, "; ")
}

// authorization signs a request the way youtube.com's own pages do.
func (c cookies) authorization(now time.Time) string {
	var parts []string
	for _, s := range [][2]string{
		{"SAPISIDHASH", "SAPISID"},
		{"SAPISID1PHASH", "__Secure-1PAPISID"},
		{"SAPISID3PHASH", "__Secure-3PAPISID"},
	} {
		if v := c[s[1]]; v != "" {
			ts := now.Unix()
			parts = append(parts, fmt.Sprintf("%s %d_%x", s[0], ts, sha1.Sum(fmt.Appendf(nil, "%d %s %s", ts, v, origin))))
		}
	}
	return strings.Join(parts, " ")
}

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
