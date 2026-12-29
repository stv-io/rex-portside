package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/term"
)

var refresh = 3 * time.Second // between panel updates

const more = "more" // the link that shows or hides other tabs

// printable drops control characters: titles come from web pages and must not reach the
// terminal as commands.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
}

func clip(s string, width int) string {
	r := []rune(printable(s))
	if len(r) <= width {
		return string(r)
	}
	return string(r[:max(width-1, 0)]) + "…"
}

// draw returns the panel as text, the URL behind each screen row, and the URLs by number.
func draw(found Found, expanded bool, cols, rows int) (string, map[int]string, []string) {
	const dim, off = "\x1b[2m", "\x1b[0m"
	var lines, urls []string
	links := map[int]string{}
	add := func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }

	listed := found.Tab
	if expanded {
		listed = slices.Concat(listed, found.Others)
	}
	if len(found.Tab) == 0 {
		add("%s %s%s", dim, clip("No URLs in this tab", cols-2), off)
		add("")
	}
	for i, r := range listed {
		other := i >= len(found.Tab)
		if i == len(found.Tab) {
			add("%s %s%s", dim, clip("── other tabs ──", cols-2), off)
			add("")
		}
		urls = append(urls, r.URL)
		top := len(lines) + 2 // the screen row of the title
		dot, number := "\x1b[34m●"+off, " "
		if !r.live() {
			dot = dim + "○" + off
		}
		if i < 9 {
			number = itoa(i + 1)
		}
		add(" %s \x1b[1m%s %s%s", dot, number, clip(r.Title, cols-6), off)
		address := func(colour, name, url string) {
			_, short, _ := strings.Cut(url, "://")
			if name == "tailnet" && len(short) > cols-4-10 { // 10: "tailnet · "
				name = "ts"
			}
			add("   \x1b[%sm%s%s%s · %s\x1b[4;34m%s%s", colour, name, off, dim, off,
				clip(short, cols-4-len([]rune(name))-3), off)
		}
		address("36", clip(r.Kind, 15), r.URL)
		for _, a := range r.Also {
			links[len(lines)+2] = a.url()
			colour := "35"
			if a.network() == "public" {
				colour = "1;31"
			}
			address(colour, a.network(), a.url())
		}
		if r.Review != nil {
			add("   %s%s%s", dim, clip(strings.Join(r.status("waiting"), " · "), cols-4), off)
			if other && r.Pane != nil {
				add("   %s%s%s", dim, clip(r.Pane.Session+" / "+r.Pane.Tab, cols-4), off)
			}
		}
		for row := top; row < len(lines)+2; row++ {
			if links[row] == "" {
				links[row] = r.URL
			}
		}
		add("")
	}
	body := lines[:min(len(lines), max(rows-3, 1))]
	for row := range links {
		if row > len(body)+1 {
			delete(links, row)
		}
	}
	if len(found.Others) > 0 {
		text := fmt.Sprintf("a: %d in other tabs", len(found.Others))
		if expanded {
			text = "a: hide other tabs"
		}
		for len(body) < rows-2 {
			body = append(body, "")
		}
		body = append(body, dim+" "+clip(text, cols-2)+off)
		links[len(body)+1] = more
	}
	// One write inside a synchronized update, so the panel never flickers.
	return "\x1b[?2026h\x1b[H\x1b[2J\r\n" + strings.Join(body, "\r\n") + "\x1b[?2026l", links, urls
}

var click = regexp.MustCompile(`\x1b\[<0;\d+;(\d+)M`)

// view runs the panel in this terminal until q, or until its pane closes.
func view(block, side string) error {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(in) || !term.IsTerminal(out) {
		return errors.New("view needs a terminal")
	}
	resize, stop := make(chan os.Signal, 1), make(chan os.Signal, 1)
	signal.Notify(resize, syscall.SIGWINCH)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	old, err := term.MakeRaw(in)
	if err != nil {
		return err
	}
	defer term.Restore(in, old)
	os.Stdout.WriteString("\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h")
	defer os.Stdout.WriteString("\x1b[?1000l\x1b[?1006l\x1b[?25h\x1b[?1049l")

	keys := make(chan string)
	go func() {
		defer close(keys)
		buf := make([]byte, 1024)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || n == 0 {
				return
			}
			keys <- string(buf[:n])
		}
	}()

	// Looking takes a moment, so it happens aside: keys and clicks always work.
	type result struct {
		found Found
		fit   fitting
	}
	results := make(chan result, 1)
	// Fit until it has been right twice, then never again: from there on the size is
	// the user's.
	unfit := 0
	if side == "right" || side == "below" {
		unfit = 2
	}
	look := func(checkFit bool) {
		r := result{found: snapshot(block)}
		if checkFit {
			r.fit = fit(block, side)
		}
		results <- r
	}
	go look(unfit > 0)
	next := time.NewTimer(time.Hour)

	var (
		found         Found
		known, expand bool
		shown         string
		links         map[int]string
		urls          []string
	)
	for {
		if known {
			cols, rows, err := term.GetSize(out)
			if err != nil {
				return err
			}
			data, _ := json.Marshal(found)
			if state := fmt.Sprint(cols, rows, expand, string(data)); state != shown {
				var frame string
				frame, links, urls = draw(found, expand, cols, rows)
				if _, err := os.Stdout.WriteString(frame); err != nil {
					return err
				}
				shown = state
			}
		}
		select {
		case <-stop:
			return nil
		case <-resize:
		case <-next.C:
			go look(unfit > 0)
		case r := <-results:
			found, known = r.found, true
			wait := refresh
			if unfit > 0 && r.fit != tooEarly {
				wait = min(wait, 500*time.Millisecond)
				if r.fit == fits {
					unfit--
				}
			}
			next.Reset(wait)
		case data, ok := <-keys:
			url := ""
			if m := click.FindStringSubmatch(data); m != nil {
				row, _ := strconv.Atoi(m[1])
				url = links[row]
			} else if n, err := strconv.Atoi(data); err == nil && n >= 1 && n <= min(len(urls), 9) {
				url = urls[n-1]
			}
			switch {
			case !ok || data == "q" || data == "\x03":
				return nil
			case data == "a" || url == more:
				expand = !expand
			case url != "":
				open(url)
			}
		}
	}
}

func open(url string) {
	opener := os.Getenv("PORTSIDE_OPEN")
	if opener == "" {
		opener = "xdg-open"
		if runtime.GOOS == "darwin" {
			opener = "open"
		}
	}
	cmd := exec.Command(opener, url)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}
