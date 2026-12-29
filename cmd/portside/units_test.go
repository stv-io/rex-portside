package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestShared(t *testing.T) {
	const web = `"Web": {"mac.example.ts.net:443": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:3000"}}}}`
	const funnel = `"AllowFunnel": {"mac.example.ts.net:443": true}`
	public := map[int][]Share{3000: {{"public", "https://mac.example.ts.net"}}}
	for name, c := range map[string]struct {
		config string
		want   map[int][]Share
	}{
		"nothing": {`{}`, map[int][]Share{}},
		"tcp uses the IP and the shared port": {`{"TCP": {"9000": {"TCPForward": "127.0.0.1:5173"}}}`,
			map[int][]Share{5173: {{"tailnet", "http://100.101.102.103:9000"}}}},
		"https with paths": {`{"TCP": {"443": {"HTTPS": true}}, "Web": {"mac.example.ts.net:443": {"Handlers": {
			"/": {"Proxy": "http://127.0.0.1:3000"}, "/api": {"Proxy": "http://localhost:4000"}, "/files": {"Path": "/tmp"}}}}}`,
			map[int][]Share{3000: {{"tailnet", "https://mac.example.ts.net"}}, 4000: {{"tailnet", "https://mac.example.ts.net/api"}}}},
		"http on another port": {`{"TCP": {"8080": {"HTTP": true}},
			"Web": {"mac.example.ts.net:8080": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:3000"}}}}}`,
			map[int][]Share{3000: {{"tailnet", "http://mac.example.ts.net:8080"}}}},
		"funnel":               {`{"TCP": {"443": {"HTTPS": true}}, ` + web + `, ` + funnel + `}`, public},
		"funnel in foreground": {`{"Foreground": {"abc": {"TCP": {"443": {"HTTPS": true}}, ` + web + `, ` + funnel + `}}}`, public},
		"funnel over tcp": {`{"TCP": {"443": {"TCPForward": "127.0.0.1:3000"}}, ` + funnel + `}`,
			map[int][]Share{3000: {{"public", "https://mac.example.ts.net:443"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			var config serveConfig
			if err := json.Unmarshal([]byte(c.config), &config); err != nil {
				t.Fatal(err)
			}
			equal(t, shared(config, "100.101.102.103", "mac.example.ts.net"), c.want)
		})
	}
}

func TestAlso(t *testing.T) {
	for _, ip := range []string{"192.168.1.20", "10.1.0.20"} { // the order must not depend on it
		t.Run(ip, func(t *testing.T) { testAlso(t, ip) })
	}
}

func testAlso(t *testing.T, ip string) {
	realLan := lanIP
	t.Cleanup(func() { lanIP = realLan; tailnet.due = time.Time{} })
	lanIP = func() string { return ip }
	tail, lan := Share{"tailnet", "http://100.101.102.103:3000"}, Share{"lan", "http://" + ip + ":3000"}
	for _, c := range []struct {
		on, ip string
		shares []Share
		want   []Share
	}{
		{"127.0.0.1", "100.101.102.103", nil, nil},
		{"127.0.0.2", "100.101.102.103", nil, nil},
		{"::1", "100.101.102.103", nil, nil},
		{"0.0.0.0 ::", "100.101.102.103", nil, []Share{tail, lan}},
		{"0.0.0.0", "100.101.102.103", []Share{tail}, []Share{tail, lan}}, // listed once
		{"*", "", nil, []Share{lan}},
		{ip, "100.101.102.103", nil, nil}, // it is the main address already
	} {
		tailnet.due, tailnet.ip, tailnet.shares = time.Now().Add(time.Minute), c.ip, map[int][]Share{3000: c.shares}
		equal(t, also(strings.Fields(c.on), 3000), c.want)
	}
}

func TestURLOf(t *testing.T) {
	for on, want := range map[string]string{
		"127.0.0.1": "http://localhost:80", "0.0.0.0 ::": "http://localhost:80", "127.0.0.2": "http://127.0.0.2:80",
		"192.168.1.20": "http://192.168.1.20:80", "fd7a:115c:a1e0::1": "http://[fd7a:115c:a1e0::1]:80",
	} {
		equal(t, urlOf(strings.Fields(on), 80), want)
	}
}

func TestPage(t *testing.T) {
	visited := false
	elsewhere := serve(t, "127.0.0.1", func(http.ResponseWriter, *http.Request) { visited = true })
	for _, c := range []struct {
		answer http.HandlerFunc
		title  string
	}{
		{site("Tom &amp;\n  Jerry"), "Tom & Jerry"},
		{func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "<title>No</title>", 404) }, ""},
		{func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/" {
				http.Redirect(w, r, "/home", 302)
			}
			fmt.Fprint(w, "<TITLE lang=en>Home</TITLE>")
		}, "Home"},
		{func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, fmt.Sprintf("http://127.0.0.1:%d/", elsewhere), 302)
		}, ""},
	} {
		p := page(serve(t, "127.0.0.1", c.answer), "127.0.0.1")
		equal(t, fmt.Sprint(p.ok, p.title), fmt.Sprint(true, c.title))
	}
	if visited {
		t.Error("followed a redirect to another server")
	}
	if page(1, "127.0.0.1").ok {
		t.Error("nothing listens on port 1")
	}
}

func TestRecordTitle(t *testing.T) {
	for want, r := range map[string]record{
		"plan.md":              {Args: []string{"docs/plan.md"}},
		"src +1":               {Args: []string{"src/", "b.md"}},
		"live http://x":        {Args: []string{"live", "http://x"}},
		"changes in api (fix)": {Cwd: "/x/api", Branch: "fix"},
		"changes in ?":         {},
	} {
		equal(t, r.title(), want)
	}
}

func TestAge(t *testing.T) {
	for want, ago := range map[string]time.Duration{"0m": -time.Minute, "5m": 5 * time.Minute, "3h": 200 * time.Minute, "2d": 50 * time.Hour} {
		equal(t, age(time.Now().Add(-ago).UTC().Format(time.RFC3339Nano)), want)
	}
	equal(t, age(""), "?")
}

func TestUnresolved(t *testing.T) {
	f := &fake{T: t, dir: t.TempDir()}
	for _, files := range []string{`{"a.go": {"comments": [{"resolved": true}, {}]}}`, `[{"comments": [{"resolved": true}, {}]}]`} {
		f.write("review.json", `{"review_comments": [{"resolved": false}], "files": `+files+`}`)
		equal(t, record{ReviewPath: f.dir}.unresolved(), 2)
	}
	f.write("review.json", `{}`)
	equal(t, record{ReviewPath: f.dir}.unresolved(), 0)
}

func TestATabThatIsNotOnScreenHasNoRealWidth(t *testing.T) {
	for reply, want := range map[string]string{ // what rex 1.0.1 answers
		`{"columns":80,"rows":24,"owner":null,"desired":[]}`:         "0.155", // 31 of 200
		`{"columns":124,"rows":50,"owner":"client","desired":[]}`:    "0.250",
		`{"columns":124,"rows":50,"owner":null,"desired":[{"c":1}]}`: "0.250",
		`{}`: "0.155",
	} {
		var s size
		if err := json.Unmarshal([]byte(reply), &s); err != nil {
			t.Fatal(err)
		}
		equal(t, fmt.Sprintf("%.3f", widthShare(s)), want)
	}
}

func TestFitLeavesAHandMadeLayoutAlone(t *testing.T) {
	me := &node{BlockID: "me", Rect: [4]float64{0.75, 0, 0.25, 1}}
	left := &node{BlockID: "left", Rect: [4]float64{0, 0, 0.75, 1}}
	screen := size{Columns: 31, Owner: json.RawMessage(`"client"`)} // 31 of 124 columns: right as it is
	equal(t, fitIn([]*node{left, me}, me, "right", screen, "s"), fits)
	left.Rect[2] = 0.5 // no longer its neighbour
	equal(t, fitIn([]*node{left, me}, me, "right", screen, "s"), fits)
}

var escape = regexp.MustCompile("\x1b\\[[?<>\\d;]*[A-Za-z]")

func plain(s string) string { return escape.ReplaceAllString(s, "") }

var drawn = Found{
	Tab: []Row{
		{Title: "A page with a title that is much too long", Kind: "python", URL: "http://localhost:18770",
			Also: []Share{{"tailnet", "http://100.127.255.255:18770"}, {"lan", "http://192.168.100.100:18770"},
				{"public", "https://mac.example.ts.net:8443"}}},
		{Title: "plan.md", Kind: "crit", URL: "http://localhost:55262", Review: &Review{Waiting: true, Age: "8h", Unresolved: 2}}},
	Others: []Row{{Title: "other.md", Kind: "crit", URL: "http://localhost:60000",
		Review: &Review{Age: "1d", Pane: &Pane{Session: "work", Tab: "api"}}}},
}

func drawPlain(expanded bool, cols, rows int) ([]string, map[int]string, []string) {
	screen, links, urls := draw(drawn, expanded, cols, rows)
	return strings.Split(plain(screen), "\r\n"), links, urls
}

func TestDrawFitsThePanel(t *testing.T) {
	for _, cols := range []int{22, 31, 40, 80} {
		screen, _, _ := drawPlain(true, cols, 40)
		for _, line := range screen {
			if utf8.RuneCountInString(line) > cols {
				t.Errorf("wider than %d: %q", cols, line)
			}
		}
	}
}

func TestDrawLinksEveryAddress(t *testing.T) {
	screen, links, _ := drawPlain(false, 60, 40)
	n := 0
	for i, line := range screen {
		if address := regexp.MustCompile(`\S+:\d+$`).FindString(line); address != "" {
			n++
			equal(t, strings.SplitN(links[i+1], "://", 2)[1], address)
		}
	}
	equal(t, n, 5)
}

func TestDrawShortensTailnet(t *testing.T) {
	for cols, want := range map[int]string{31: "   ts · 100.127.255.255:18770", 40: "   tailnet · 100.127.255.255:18770"} {
		if screen, _, _ := drawPlain(false, cols, 40); !slices.Contains(screen, want) {
			t.Errorf("no %q in %q", want, screen)
		}
	}
}

func TestDrawOtherTabs(t *testing.T) {
	screen, links, urls := drawPlain(false, 31, 40)
	equal(t, screen[len(screen)-1], " a: 1 in other tabs")
	equal(t, links[len(screen)], more)
	equal(t, len(urls), 2)
	screen, _, urls = drawPlain(true, 31, 40)
	if !slices.Contains(screen, "   work / api") {
		t.Errorf("%q", screen)
	}
	equal(t, len(urls), 3)
}

func TestDrawHasNoLinksOffScreen(t *testing.T) {
	screen, links, _ := drawPlain(false, 31, 6)
	for row := range links {
		if row > 6 || len(screen) > 6 {
			t.Errorf("row %d of %d", row, len(screen))
		}
	}
}

func TestTitlesCannotSendCommandsToTheTerminal(t *testing.T) {
	equal(t, clip("a\x1b]0;x\x07b\u202ec\n", 80), "a]0;xbc")
}
