package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Review is what a crit review has that a web server doesn't.
//
// How a review is tied to a pane: crit's daemon inherits $REX_BLOCK from the shell that
// started it, and keeps it after it detaches. An agent that reconnects later
// (`crit --session ID`) counts too, so a review can belong to more than one pane.
type Review struct {
	ID         string   `json:"id"`
	Host       string   `json:"host"`
	Cwd        string   `json:"cwd"`
	Args       []string `json:"args"`
	Scope      string   `json:"scope"`
	Pane       *Pane    `json:"pane"`
	Waiting    bool     `json:"waiting"`
	Unresolved int      `json:"unresolved"`
	Age        string   `json:"age"`
	StartedAt  string   `json:"started_at"`
}

var scopes = []string{"pane", "tab", "session", "other", "closed"}

func stateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("HOME"), ".local/state")
}

// sessionDirs: `crit migrate-xdg` moves ~/.crit to the XDG state folder; read both.
func sessionDirs() []string {
	return []string{filepath.Join(os.Getenv("HOME"), ".crit/sessions"), filepath.Join(stateDir(), "crit/sessions")}
}

// record is what crit wrote about a review when it started. The review may be over.
type record struct {
	id         string
	PID        int      `json:"pid"`
	Port       int      `json:"port"`
	Host       string   `json:"host"`
	Args       []string `json:"args"`
	Cwd        string   `json:"cwd"`
	Branch     string   `json:"branch"`
	ReviewPath string   `json:"review_path"`
	StartedAt  string   `json:"started_at"`
}

func records() map[string]record {
	found := map[string]record{}
	for _, dir := range sessionDirs() {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range files {
			var r record
			data, err := os.ReadFile(f)
			if err != nil || json.Unmarshal(data, &r) != nil || r.Port == 0 || r.PID == 0 {
				continue
			}
			r.id = strings.TrimSuffix(filepath.Base(f), ".json")
			found[r.id] = r
		}
	}
	return found
}

type process struct {
	ppid           int
	block, command string
}

var (
	known     = map[int]process{} // seen before: the panel asks ps (slow) only about new ones
	psLine    = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s+(.*)`)
	blockVar  = regexp.MustCompile(`(?:^|\s)REX_BLOCK=(\S+)`)
	sessionID = regexp.MustCompile(`\s--session[ =](\S+)`)
)

// processes lists this user's crit processes, with parent and $REX_BLOCK.
func processes() map[int]process {
	procs, fresh := map[int]process{}, []string{}
	for _, field := range strings.Fields(string(run("pgrep", "-x", "crit"))) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			continue
		}
		if p, ok := known[pid]; ok {
			procs[pid] = p
		} else {
			fresh = append(fresh, field)
		}
	}
	if len(fresh) > 0 {
		for _, line := range strings.Split(string(run("ps", "eww", "-o", "pid=,ppid=,command=",
			"-p", strings.Join(fresh, ","))), "\n") {
			if m := psLine.FindStringSubmatch(line); m != nil {
				pid, _ := strconv.Atoi(m[1])
				ppid, _ := strconv.Atoi(m[2])
				p := process{ppid: ppid, command: m[3]}
				if b := blockVar.FindStringSubmatch(m[3]); b != nil {
					p.block = b[1]
				}
				procs[pid] = p
			}
		}
	}
	known = procs
	return procs
}

// connections gives the ports each process is connected to.
func connections(pids []int) map[int]map[int]bool {
	out := map[int]map[int]bool{}
	if len(pids) == 0 {
		return out
	}
	var list []string
	for _, p := range pids {
		list = append(list, itoa(p))
	}
	pid := 0
	// -l -b -w skip user lookups and blocking kernel calls: 0.02s, not 1.6s.
	for _, line := range strings.Split(string(run("lsof", "-nPlbw", "-a", "-iTCP", "-sTCP:ESTABLISHED", "-Fpn",
		"-p", strings.Join(list, ","))), "\n") {
		if rest, ok := strings.CutPrefix(line, "p"); ok {
			pid, _ = strconv.Atoi(rest)
			out[pid] = map[int]bool{}
		} else if strings.HasPrefix(line, "n") && strings.Contains(line, "->") && out[pid] != nil {
			if port, err := strconv.Atoi(lastPart(line, ":")); err == nil {
				out[pid][port] = true
			}
		}
	}
	return out
}

// local asks servers on this machine directly, whatever $http_proxy says.
var local = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 1500 * time.Millisecond}

func (r record) answers() bool {
	host := r.Host
	if host == "" {
		host = "127.0.0.1"
	}
	resp, err := local.Get("http://" + net.JoinHostPort(host, itoa(r.Port)) + "/api/session")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var s struct {
		Key string `json:"session_key"`
	}
	return resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&s) == nil && s.Key == r.id
}

func (r record) unresolved() (n int) {
	type comments []struct {
		Resolved bool `json:"resolved"`
	}
	type file struct {
		Comments comments `json:"comments"`
	}
	var review struct {
		Comments comments        `json:"review_comments"`
		Files    json.RawMessage `json:"files"`
	}
	data, err := os.ReadFile(filepath.Join(r.ReviewPath, "review.json"))
	if r.ReviewPath == "" || err != nil || json.Unmarshal(data, &review) != nil {
		return 0
	}
	all := review.Comments
	var byName map[string]file
	var files []file
	if json.Unmarshal(review.Files, &byName) != nil {
		json.Unmarshal(review.Files, &files)
	}
	for _, f := range byName {
		files = append(files, f)
	}
	for _, f := range files {
		all = append(all, f.Comments...)
	}
	for _, c := range all {
		if !c.Resolved {
			n++
		}
	}
	return n
}

func (r record) title() string {
	if len(r.Args) > 0 && r.Args[0] == "live" {
		return "live " + strings.Join(r.Args[1:], " ")
	}
	if len(r.Args) > 0 {
		name := filepath.Base(r.Args[0])
		if n := len(r.Args) - 1; n > 0 {
			name += fmt.Sprintf(" +%d", n)
		}
		return name
	}
	where := "?"
	if r.Cwd != "" {
		where = filepath.Base(r.Cwd)
	}
	if r.Branch != "" {
		where += " (" + r.Branch + ")"
	}
	return "changes in " + where
}

func age(started string) string {
	t, err := time.Parse(time.RFC3339, started)
	if err != nil {
		return "?"
	}
	switch s := int(time.Since(t).Seconds()); {
	case s >= 86400:
		return fmt.Sprintf("%dd", s/86400)
	case s >= 3600:
		return fmt.Sprintf("%dh", s/3600)
	default:
		return fmt.Sprintf("%dm", max(s, 0)/60)
	}
}

// look finds every open review, and every Rex pane.
func look(here string) ([]Row, Panes) {
	var recs []record
	for _, r := range records() {
		recs = append(recs, r)
	}
	var (
		wg      sync.WaitGroup
		panes   Panes
		conns   map[int]map[int]bool
		answers = make([]bool, len(recs))
	)
	do := func(f func()) {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	do(func() { panes = rexPanes() })
	for i, r := range recs {
		do(func() { answers[i] = r.answers() })
	}
	procs := processes()
	daemons := map[int]string{}
	for _, r := range recs {
		daemons[r.PID] = r.id
	}
	// The review that each crit command started: "" while it has no record yet.
	launched := map[int]string{}
	var clients []int
	for pid, p := range procs {
		if id, ok := daemons[pid]; ok || strings.Contains(p.command+" ", " _serve ") {
			launched[p.ppid] = id
		} else {
			clients = append(clients, pid)
		}
	}
	slices.Sort(clients)
	do(func() { conns = connections(clients) })
	wg.Wait()

	var open []record
	ports := map[int]bool{}
	for i, r := range recs {
		if answers[i] {
			open = append(open, r)
			ports[r.Port] = true
		}
	}

	// Is r the one review that client pid waits on? A starting crit also probes every
	// other daemon, and those connections linger for a while.
	waitsOn := func(pid int, r record) bool {
		if !conns[pid][r.Port] {
			return false
		}
		if id, ok := launched[pid]; ok {
			return id == r.id
		}
		command := procs[pid].command
		if m := sessionID.FindStringSubmatch(command); m != nil {
			return m[1] == r.id
		}
		n := 0
		for port := range conns[pid] {
			if ports[port] {
				n++
			}
		}
		args := strings.Join(r.Args, " ")
		return n == 1 || args != "" && strings.Contains(command+" ", " "+args+" ")
	}

	mine := panes.find(here)
	scope := func(p *Pane) string {
		switch {
		case p.BlockID == here:
			return "pane"
		case mine != nil && p.WindowID == mine.WindowID:
			return "tab"
		case mine != nil && p.SessionID == mine.SessionID:
			return "session"
		}
		return "other"
	}
	var rows []Row
	for _, r := range open {
		review := &Review{ID: r.id, Host: r.Host, Cwd: r.Cwd, Args: append([]string{}, r.Args...), Scope: "closed",
			Unresolved: r.unresolved(), Age: age(r.StartedAt), StartedAt: r.StartedAt}
		var blocks []string
		for _, pid := range clients {
			if waitsOn(pid, r) {
				review.Waiting = true
				blocks = append(blocks, procs[pid].block)
			}
		}
		for _, b := range append(blocks, procs[r.PID].block) {
			if p := panes.find(b); p != nil {
				if s := scope(p); slices.Index(scopes, s) < slices.Index(scopes, review.Scope) {
					review.Scope, review.Pane = s, p
				}
			}
		}
		rows = append(rows, Row{Kind: "crit", Title: r.title(), URL: urlOf([]string{r.Host}, r.Port),
			Review: review, port: r.Port})
	}
	slices.SortFunc(rows, func(a, b Row) int {
		later := func(r Row) int {
			if r.Waiting {
				return 0
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(slices.Index(scopes, a.Scope), slices.Index(scopes, b.Scope)),
			cmp.Compare(later(a), later(b)),
			cmp.Compare(b.StartedAt, a.StartedAt),
			cmp.Compare(a.ID, b.ID))
	})
	return rows, panes
}
