package main

import (
	"cmp"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// onAny: what a server that listens on every address reports.
func onAny(address string) bool { return address == "0.0.0.0" || address == "::" || address == "*" }

func onLocal(address string) bool {
	return onAny(address) || address == "" || address == "localhost" || address == "::1" ||
		address == "127.0.0.1"
}

// urlOf is where this machine opens a server that listens on these addresses.
func urlOf(addresses []string, port int) string {
	host := slices.Min(addresses)
	if slices.ContainsFunc(addresses, onLocal) {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, itoa(port))
}

// network says who shares an address: Tailscale uses 100.64.0.0/10 and fd7a:115c:a1e0::/48.
func network(address string) string {
	if parts := strings.Split(address, "."); len(parts) == 4 && parts[0] == "100" {
		if n, err := strconv.Atoi(parts[1]); err == nil && n >= 64 && n < 128 {
			return "tailnet"
		}
	}
	if strings.HasPrefix(address, "fd7a:115c:a1e0:") {
		return "tailnet"
	}
	return "lan"
}

// lanIP is this machine's address on the local network. Connecting UDP sends nothing.
var lanIP = func() string {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	ip := c.LocalAddr().(*net.UDPAddr).IP.String()
	if network(ip) != "lan" {
		return ""
	}
	return ip
}

// serveConfig is the output of `tailscale serve status --json`.
type serveConfig struct {
	TCP map[string]struct {
		HTTPS        bool
		TCPForward   string
		TerminateTLS string
	}
	Web map[string]struct {
		Handlers map[string]struct{ Proxy string }
	}
	AllowFunnel map[string]bool
	Foreground  map[string]serveConfig // shares that last as long as the command that made them
}

var localTarget = regexp.MustCompile(`(?:^|//)(?:127\.0\.0\.1|localhost|\[::1\]):(\d+)`)

// shared gives, for each local port, the addresses that Tailscale serves it on.
func shared(config serveConfig, ip, name string) map[int][]Share {
	out := map[int][]Share{}
	add := func(target string, public bool, url string) {
		if m := localTarget.FindStringSubmatch(target); m != nil {
			port, _ := strconv.Atoi(m[1])
			where := "tailnet"
			if public {
				where = "public"
			}
			out[port] = append(out[port], Share{where, url})
		}
	}
	configs := []serveConfig{config}
	for _, id := range sortedKeys(config.Foreground) {
		configs = append(configs, config.Foreground[id])
	}
	for _, c := range configs {
		funnel := map[string]bool{}
		for hostport, on := range c.AllowFunnel {
			if on {
				funnel[lastPart(hostport, ":")] = true
			}
		}
		for _, port := range sortedKeys(c.TCP) {
			// The IP works even where the tailnet has device names switched off; TLS needs the name.
			h, base := c.TCP[port], "http://"+ip
			if h.TerminateTLS != "" {
				base = "https://" + h.TerminateTLS
			} else if funnel[port] && name != "" {
				base = "https://" + name
			}
			add(h.TCPForward, funnel[port], base+":"+port)
		}
		for _, hostport := range sortedKeys(c.Web) {
			port := lastPart(hostport, ":")
			host := strings.TrimSuffix(hostport, ":"+port)
			scheme, usual := "http", "80"
			if c.TCP[port].HTTPS {
				scheme, usual = "https", "443"
			}
			if port != usual {
				host += ":" + port
			}
			for _, path := range sortedKeys(c.Web[hostport].Handlers) {
				add(c.Web[hostport].Handlers[path].Proxy, funnel[port],
					scheme+"://"+host+strings.TrimRight(path, "/"))
			}
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// tailnet is this machine's Tailscale IP and what it shares there.
var tailnet struct {
	due    time.Time
	ip     string
	shares map[int][]Share
}

// askTailscale brings tailnet up to date, at most every 10 seconds.
func askTailscale() {
	if time.Now().Before(tailnet.due) {
		return
	}
	tailnet.due, tailnet.ip, tailnet.shares = time.Now().Add(10*time.Second), "", nil
	os.Setenv("TAILSCALE_BE_CLI", "1") // never start the app
	cli, err := exec.LookPath("tailscale")
	if err != nil {
		cli = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
	}
	var status struct {
		BackendState string
		Self         struct {
			TailscaleIPs []string
			DNSName      string
		}
	}
	runJSON(&status, cli, "status", "--json", "--peers=false")
	if status.BackendState != "Running" || len(status.Self.TailscaleIPs) == 0 {
		return
	}
	var config serveConfig
	runJSON(&config, cli, "serve", "status", "--json")
	tailnet.ip = status.Self.TailscaleIPs[0]
	tailnet.shares = shared(config, tailnet.ip, strings.TrimSuffix(status.Self.DNSName, "."))
}

// also lists every other address that reaches a server.
func also(addresses []string, port int) []Share {
	askTailscale()
	var direct []string
	for _, a := range addresses {
		if !onLocal(a) && !strings.HasPrefix(a, "127.") {
			direct = append(direct, a)
		}
	}
	if slices.ContainsFunc(addresses, onAny) {
		for _, a := range []string{tailnet.ip, lanIP()} {
			if a != "" {
				direct = append(direct, a)
			}
		}
	}
	slices.SortFunc(direct, func(a, b string) int { // tailnet before lan
		return cmp.Or(cmp.Compare(network(b), network(a)), cmp.Compare(a, b))
	})
	all := slices.Clone(tailnet.shares[port])
	for _, a := range direct {
		all = append(all, Share{network(a), urlOf([]string{a}, port)})
	}
	out, main := []Share{}, urlOf(addresses, port)
	for _, s := range all {
		if s.url() != main && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

type webPage struct {
	ok    bool // it answers HTTP
	title string
	due   time.Time
}

var (
	pages   = map[int]webPage{} // so that a server isn't asked every few seconds
	titleIn = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	browser = &http.Client{
		Transport: local.Transport,
		Timeout:   time.Second,
		// Stay on this server: a login page elsewhere is not ours to visit.
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.Host != via[0].URL.Host {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
)

func page(port int, address string) webPage {
	if p, ok := pages[port]; ok && time.Now().Before(p.due) {
		return p
	}
	switch address {
	case "0.0.0.0", "*":
		address = "127.0.0.1"
	case "::":
		address = "::1"
	}
	p := webPage{due: time.Now().Add(30 * time.Second)} // not HTTP (a database, say), or not up yet
	u := url.URL{Scheme: "http", Host: net.JoinHostPort(address, itoa(port)), Path: "/"}
	if resp, err := browser.Get(u.String()); err == nil {
		defer resp.Body.Close()
		p.ok, p.due = true, time.Now().Add(5*time.Minute)
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 32768))
		if m := titleIn.FindSubmatch(body); m != nil && resp.StatusCode < 300 {
			text := html.UnescapeString(strings.ToValidUTF8(string(m[1]), "\uFFFD"))
			p.title = strings.Join(strings.Fields(text), " ")
		}
	}
	pages[port] = p
	return p
}

var trailingVersion = regexp.MustCompile(`[\d.]+$`)

// servers lists the web servers started in this tab's panes. Rex knows each pane's ports.
func servers(panes Panes, here string, skip map[int]bool) []Row {
	found := map[int]Row{}
	for _, p := range panes.tabOf(here) {
		if p.Label == panelLabel {
			continue
		}
		var r struct {
			Ports []struct {
				Port    int    `json:"port"`
				Address string `json:"address"`
				PID     int    `json:"pid"`
			} `json:"ports"`
			Processes []struct {
				PID  int    `json:"pid"`
				Name string `json:"name"`
				Cwd  string `json:"cwd"`
			} `json:"processes"`
		}
		runJSON(&r, rexBin(), "block", "call", "-s", p.SessionID, "-b", p.BlockID, "ports")
		listens := map[int][]string{}
		for _, l := range r.Ports {
			listens[l.Port] = append(listens[l.Port], l.Address)
		}
		for _, l := range r.Ports {
			kind, cwd := "", ""
			for _, proc := range r.Processes {
				if proc.PID == l.PID {
					kind, cwd = trailingVersion.ReplaceAllString(strings.ToLower(proc.Name), ""), proc.Cwd
				}
			}
			if kind == "" {
				kind = "?"
			}
			_, seen := found[l.Port]
			// Claude Code's own port is not something to open.
			if skip[l.Port] || seen || kind == "claude" || kind == "crit" {
				continue
			}
			on := listens[l.Port]
			ask := slices.Min(on)
			if slices.ContainsFunc(on, func(a string) bool { return a == "127.0.0.1" || a == "0.0.0.0" || a == "*" }) {
				ask = "127.0.0.1"
			}
			answer := page(l.Port, ask)
			if !answer.ok {
				continue
			}
			title := answer.title
			if title == "" && cwd != "" {
				title = filepath.Base(cwd)
			}
			if title == "" {
				title = kind
			}
			found[l.Port] = Row{Kind: kind, Title: title, URL: urlOf(on, l.Port), Also: also(on, l.Port), port: l.Port}
		}
	}
	rows := make([]Row, 0, len(found))
	for _, r := range found {
		rows = append(rows, r)
	}
	slices.SortFunc(rows, func(a, b Row) int { return a.port - b.port })
	return rows
}
