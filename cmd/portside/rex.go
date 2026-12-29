package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	panelLabel = "🌐 Portside" // "ports, at the side": the pane's label, and how show and hide find it
	todoShare  = 0.35         // the panel's share of the height under a Todo pane
)

// run returns a command's output, or nothing if it can't run or takes too long.
func run(name string, args ...string) []byte {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = time.Second
	out, _ := cmd.Output()
	if ctx.Err() != nil {
		return nil
	}
	return out
}

func runJSON(into any, name string, args ...string) error {
	return json.Unmarshal(run(name, args...), into)
}

func rexBin() string {
	if path, err := exec.LookPath("rex"); err == nil {
		return path
	}
	return filepath.Join(os.Getenv("HOME"), "Library/Application Support/com.superlogical.rex/RexServer/Versions/Current",
		"Rex Server.app/Contents/MacOS/rex")
}

// Pane is where a Rex pane is.
type Pane struct {
	BlockID   string `json:"block_id"`
	Label     string `json:"label"`
	WindowID  string `json:"window_id"`
	Tab       string `json:"tab"`
	SessionID string `json:"session_id"`
	Session   string `json:"session"`
}

type session struct {
	ID      string `json:"session_id"`
	Label   string `json:"label"`
	Windows []struct {
		ID     string `json:"window_id"`
		Label  string `json:"label"`
		Layers []struct {
			Blocks []struct {
				ID    string `json:"block_id"`
				Label string `json:"label"`
			} `json:"blocks"`
			Layout *node `json:"layout"`
		} `json:"layers"`
	} `json:"windows"`
}

func inspect(id string) (s session) {
	runJSON(&s, rexBin(), "session", "inspect", id, "--json")
	return s
}

type Panes []Pane

func (ps Panes) find(block string) *Pane {
	for i := range ps {
		if block != "" && ps[i].BlockID == block {
			return &ps[i]
		}
	}
	return nil
}

func (ps Panes) tabOf(block string) (tab Panes) {
	if here := ps.find(block); here != nil {
		for _, p := range ps {
			if p.WindowID == here.WindowID {
				tab = append(tab, p)
			}
		}
	}
	return tab
}

// rexPanes lists every pane in every Rex session.
func rexPanes() (panes Panes) {
	var ls struct {
		Sessions []session `json:"sessions"`
	}
	runJSON(&ls, rexBin(), "ls", "--json")
	var wg sync.WaitGroup
	for i := range ls.Sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ls.Sessions[i] = inspect(ls.Sessions[i].ID)
		}()
	}
	wg.Wait()
	name := func(s string) string {
		if s == "" {
			return "?"
		}
		return s
	}
	for _, s := range ls.Sessions {
		for _, w := range s.Windows {
			for _, l := range w.Layers {
				for _, b := range l.Blocks {
					panes = append(panes, Pane{b.ID, b.Label, w.ID, name(w.Label), s.ID, name(s.Label)})
				}
			}
		}
	}
	return panes
}

// panelOf returns the session, the tab's panel and the tab's Todo pane, "" for none.
func panelOf(block string) (session, panel, todo string, err error) {
	panes := rexPanes()
	here := panes.find(block)
	if here == nil {
		return "", "", "", errors.New("not in a Rex pane (pass --block)")
	}
	for _, p := range panes.tabOf(block) {
		switch {
		case p.Label == panelLabel && panel == "":
			panel = p.BlockID
		case p.Label == "Todo" && todo == "":
			todo = p.BlockID
		}
	}
	return here.SessionID, panel, todo, nil
}

// width is the panel's width in columns: 30 is enough for "python · localhost:12345".
func width() int {
	n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("PORTSIDE_WIDTH")))
	if err != nil {
		return 30
	}
	return min(max(n, 20), 80)
}

// settings are the variables that the panel's own process needs too.
func settings() (env [][2]string) {
	for _, name := range []string{"PORTSIDE_WIDTH", "PORTSIDE_OPEN"} {
		if v := os.Getenv(name); v != "" {
			env = append(env, [2]string{name, v})
		}
	}
	return env
}

func show(block, session, todo string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	anchor, side, share := todo, "below", todoShare
	if todo == "" {
		anchor, side = block, "right"
		share = widthShare(sizeOf(session, block))
	}
	args := []string{"split", "-s", session, "-b", anchor, "--split=" + side,
		fmt.Sprintf("--ratio=%.0f", share*100)}
	for _, s := range settings() {
		args = append(args, "--env="+s[0]+"="+s[1])
	}
	args = append(args, "--focus=false", "--shell=none", "--label="+panelLabel, "--", self, "view", side)
	return rexDo("open the panel", args...)
}

func hide(session, panel string) error {
	return rexDo("close the panel", "block", "close", "-s", session, panel)
}

func rexDo(what string, args ...string) error {
	cmd := exec.Command(rexBin(), args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if s := strings.TrimSpace(stderr.String()); s != "" {
			err = errors.New(s)
		}
		return fmt.Errorf("could not %s: %w", what, err)
	}
	return nil
}

type size struct {
	Columns float64         `json:"columns"`
	Owner   json.RawMessage `json:"owner"`
	Desired json.RawMessage `json:"desired"`
}

func sizeOf(session, block string) (s size) {
	runJSON(&s, rexBin(), "block", "call", "-s", session, "-b", block, "size")
	return s
}

// onScreen: until an app shows a tab, its panes report a made-up 80 columns.
func (s size) onScreen() bool {
	set := func(v json.RawMessage) bool {
		return !slices.Contains([]string{"", "null", `""`, "[]", "{}", "false"}, string(v))
	}
	return set(s.Owner) || set(s.Desired)
}

func widthShare(s size) float64 {
	cols := 200.0
	if s.onScreen() {
		cols = s.Columns
	}
	return shareOf(cols)
}

func shareOf(cols float64) float64 {
	return min(max(float64(width()+1)/max(cols, 1), 0.08), 0.4)
}

type node struct {
	BlockID string     `json:"block_id"`
	Rect    [4]float64 `json:"rect"` // x, y, width, height
	Split   *struct {
		Before *node `json:"before"`
		After  *node `json:"after"`
	} `json:"split"`
}

func (n *node) leaves() (out []*node) {
	if n == nil {
		return nil
	}
	if n.BlockID != "" {
		out = append(out, n)
	}
	if n.Split != nil {
		out = append(out, n.Split.Before.leaves()...)
		out = append(out, n.Split.After.leaves()...)
	}
	return out
}

type fitting int

const (
	tooEarly fitting = iota
	resized
	fits
)

// fit gives the panel its intended share of the split it was opened in. Rex sometimes
// makes it half whatever --ratio said, and a tab that hasn't been on screen has no real
// width to go by.
func fit(me, side string) fitting {
	p := rexPanes().find(me)
	if p == nil {
		return tooEarly
	}
	size := sizeOf(p.SessionID, me)
	if !size.onScreen() {
		return tooEarly
	}
	for _, w := range inspect(p.SessionID).Windows {
		for _, l := range w.Layers {
			leaves := l.Layout.leaves()
			for _, n := range leaves {
				if n.BlockID == me {
					return fitIn(leaves, n, side, size, p.SessionID)
				}
			}
		}
	}
	return tooEarly
}

func fitIn(leaves []*node, me *node, side string, size size, session string) fitting {
	along, across, direction := 0, 1, "horizontal"
	if side == "below" {
		along, across, direction = 1, 0, "vertical"
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.001 }
	for _, n := range leaves {
		if !near(n.Rect[along]+n.Rect[along+2], me.Rect[along]) || !near(n.Rect[across], me.Rect[across]) {
			continue
		}
		both := me.Rect[along+2] + n.Rect[along+2]
		share := todoShare
		if side != "below" {
			share = shareOf(size.Columns / me.Rect[2] * both)
		}
		if math.Abs(me.Rect[along+2]/both-share) < 0.01 {
			return fits
		}
		args, _ := json.Marshal(map[string]any{"direction": direction, "before_block_id": n.BlockID,
			"after_block_id": me.BlockID, "ratio": math.Round((1-share)*1e4) / 1e4})
		run(rexBin(), "api", "call", "-s", session, "session.resize_pane", string(args))
		return resized
	}
	return fits // rearranged by hand: leave it
}
