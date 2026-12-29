package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests need no rex, crit or Tailscale: tests/fake stands in for those commands, and
// the web servers and crit daemons are small ones started here.
//
// Tests may only stop a process through the exec.Cmd that started it. Never by number,
// and never with pkill.

var fakes string

func TestMain(m *testing.M) {
	// This binary is also the portside that the tests start.
	if os.Getenv("PORTSIDE_TEST_AS_PORTSIDE") == "1" {
		main()
		return
	}
	// Without a stand-in, portside would find the real command and act on the real rex.
	fakes, _ = filepath.Abs("../../tests/fake")
	for _, name := range []string{"rex", "tailscale", "pgrep", "ps", "lsof", "open", "xdg-open", "launchctl"} {
		if info, err := os.Stat(filepath.Join(fakes, name)); err != nil || info.Mode()&0o111 == 0 {
			fmt.Fprintf(os.Stderr, "missing or not executable: %s/%s\n", fakes, name)
			os.Exit(1)
		}
	}
	home, err := os.MkdirTemp("", "portside")
	if err != nil {
		panic(err)
	}
	os.Setenv("PATH", fakes+":"+os.Getenv("PATH"))
	os.Setenv("HOME", home)
	for _, name := range []string{"REX_BLOCK", "XDG_STATE_HOME", "PORTSIDE_WIDTH", "PORTSIDE_OPEN"} {
		os.Unsetenv(name)
	}
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}

type obj = map[string]any

func serve(t *testing.T, host string, answer http.HandlerFunc) int {
	t.Helper()
	l, err := net.Listen("tcp4", host+":0")
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(answer)
	s.Listener.Close()
	s.Listener = l
	s.Start()
	t.Cleanup(s.Close)
	return l.Addr().(*net.TCPAddr).Port
}

func site(title string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, "<title>%s</title>", title) }
}

func critDaemon(id string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session" {
			json.NewEncoder(w).Encode(obj{"session_key": id})
		}
	}
}

// fake is a tab "web" with an agent pane, a server pane and maybe a Todo pane, and a tab "api".
type fake struct {
	*testing.T
	dir                    string
	env                    []string
	shop, docs, plan, spec int // ports
}

func newFake(t *testing.T) *fake {
	f := &fake{T: t, dir: t.TempDir()}
	f.shop, f.docs = serve(t, "127.0.0.1", site("Shop")), serve(t, "0.0.0.0", site("Docs"))
	f.plan, f.spec = serve(t, "127.0.0.1", critDaemon("aaa")), serve(t, "127.0.0.1", critDaemon("bbb"))
	f.panes()
	f.json("serve.json", obj{"TCP": obj{"9000": obj{"TCPForward": fmt.Sprint("127.0.0.1:", f.shop)}}})
	// 101 and 102 are the crit daemons, 201 a crit command still connected to the first.
	f.write("pgrep", "101\n102\n201\n")
	f.write("ps", "  101     1 crit _serve REX_BLOCK=agent\n  102     1 crit _serve REX_BLOCK=far\n"+
		"  201   200 crit plan.md REX_BLOCK=agent\n")
	f.write("lsof", fmt.Sprintf("p201\nn127.0.0.1:50000->127.0.0.1:%d\n", f.plan))
	f.review("aaa", 101, f.plan, "docs/plan.md")
	f.review("bbb", 102, f.spec, "spec.md")
	f.env = append(os.Environ(), "PORTSIDE_TEST_AS_PORTSIDE=1", "HOME="+f.dir, "FAKE="+f.dir, "REX_BLOCK=agent")
	return f
}

func (f *fake) write(name, text string) {
	f.Helper()
	path := filepath.Join(f.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.Fatal(err)
	}
	// In one step, so that a running portside never reads half a file.
	if err := os.WriteFile(path+".new", []byte(text), 0o644); err != nil {
		f.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		f.Fatal(err)
	}
}

func (f *fake) json(name string, v any) {
	data, _ := json.Marshal(v)
	f.write(name, string(data))
}

func (f *fake) add(name, text string) {
	old, _ := os.ReadFile(filepath.Join(f.dir, name))
	f.write(name, string(old)+text)
}

// panes describes the tabs to the stand-in for rex; extra are labels of more panes in "web".
func (f *fake) panes(extra ...string) {
	blocks := []obj{{"block_id": "agent", "label": "shell"}, {"block_id": "dev", "label": "shell"}}
	for _, label := range extra {
		blocks = append(blocks, obj{"block_id": strings.ToLower(lastPart(label, " ")), "label": label})
	}
	tab := func(id, label string, blocks []obj) obj {
		return obj{"window_id": id, "label": label, "layers": []obj{{"blocks": blocks}}}
	}
	f.json("rex.json", obj{
		"sessions": []obj{{"session_id": "s1", "label": "work", "windows": []obj{
			tab("w1", "web", blocks), tab("w2", "api", []obj{{"block_id": "far", "label": "shell"}})}}},
		"size": obj{"agent": obj{"columns": 124, "rows": 50, "owner": "client"}},
		"ports": obj{"dev": obj{
			"ports": []obj{{"port": f.shop, "address": "127.0.0.1", "pid": 301},
				{"port": f.docs, "address": "0.0.0.0", "pid": 302}, {"port": 1, "address": "127.0.0.1", "pid": 303}},
			"processes": []obj{{"pid": 301, "name": "node", "cwd": "/x/shop"},
				{"pid": 302, "name": "Python3.13", "cwd": "/x/docs"}, {"pid": 303, "name": "postgres", "cwd": "/x/db"}}}},
	})
}

func (f *fake) review(id string, pid, port int, file string) {
	f.json(".crit/sessions/"+id+".json", obj{"pid": pid, "port": port, "host": "127.0.0.1",
		"args": []string{file}, "started_at": "2026-01-01T00:00:00.123456Z"})
}

func (f *fake) command(args ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = f.env
	return cmd
}

func (f *fake) run(args ...string) (stdout, stderr string, code int) {
	f.Helper()
	cmd := f.command(args...)
	var out, errs strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errs
	cmd.Run()
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

func (f *fake) found() (found Found) {
	f.Helper()
	out, errs, _ := f.run("--json")
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		f.Fatalf("%v in %q, stderr %q", err, out, errs)
	}
	return found
}

// asked is what portside asked rex to change.
func (f *fake) asked() (calls [][]string) {
	data, _ := os.ReadFile(filepath.Join(f.dir, "log"))
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var call []string
		if json.Unmarshal([]byte(line), &call) == nil {
			calls = append(calls, call)
		}
	}
	return calls
}

func (f *fake) until(what string, ok func() bool) {
	f.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			f.Fatal("never happened: ", what)
		}
	}
}

func titles(rows []Row) (out []string) {
	for _, r := range rows {
		out = append(out, r.Title+" "+r.Kind)
	}
	slices.Sort(out)
	return out
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if g, w := fmt.Sprintf("%q", got), fmt.Sprintf("%q", want); g != w {
		t.Errorf("got  %s\nwant %s", g, w)
	}
}
