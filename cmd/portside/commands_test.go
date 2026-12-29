package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestListsOnlyThisTab(t *testing.T) {
	t.Parallel()
	found := newFake(t).found()
	equal(t, titles(found.Tab), []string{"Docs python", "Shop node", "plan.md crit"})
	equal(t, titles(found.Others), []string{"spec.md crit"})
	equal(t, found.Others[0].Pane.Tab, "api")
	if !found.Tab[0].Waiting || found.Others[0].Waiting {
		t.Error("plan.md is waiting, spec.md is not")
	}
}

func TestListsAddresses(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	for _, r := range f.found().Tab {
		switch r.Title {
		case "Shop":
			equal(t, r.Also, []Share{{"tailnet", "http://100.101.102.103:9000"}})
		case "Docs":
			equal(t, r.Also[0], Share{"tailnet", fmt.Sprint("http://100.101.102.103:", f.docs)})
		}
	}
}

func TestJSON(t *testing.T) {
	t.Parallel()
	out, _, _ := newFake(t).run("--json")
	var found struct{ Tab []map[string]any }
	if err := json.Unmarshal([]byte(out), &found); err != nil {
		t.Fatal(err)
	}
	for _, r := range found.Tab {
		if _, ok := r["waiting"]; ok != (r["kind"] == "crit") {
			t.Errorf("only reviews have waiting: %v", r)
		}
		if _, ok := r["also"].([]any); !ok {
			t.Errorf("also must be a list: %v", r)
		}
	}
}

func TestListsAsText(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	out, _, _ := f.run()
	for _, want := range []string{fmt.Sprint("http://localhost:", f.shop), "waiting for you", "1 more in other tabs: portside --all"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "spec.md") {
		t.Error("spec.md is in another tab")
	}
	if out, _, _ = f.run("--all"); !strings.Contains(out, "work / api") {
		t.Errorf("no work / api in\n%s", out)
	}
}

func TestWithoutCrit(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	os.RemoveAll(filepath.Join(f.dir, ".crit"))
	f.write("pgrep", "")
	found := f.found()
	equal(t, titles(found.Tab), []string{"Docs python", "Shop node"})
	equal(t, len(found.Others), 0)
}

func TestLeavesOutADeadReview(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.review("ccc", 103, 1, "dead.md")
	f.write(".crit/sessions/half.json", `{"pid": 1`)
	if out, _, _ := f.run("--all"); strings.Contains(out, "dead.md") || !strings.Contains(out, "plan.md") {
		t.Error(out)
	}
}

func TestAReviewThatIsStartingIsNotTakenForAnother(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	// 202 has just started the daemon 104, which doesn't answer yet, and probes spec.md's.
	f.add("pgrep", "104\n202\n")
	f.add("ps", "  104   202 crit _serve REX_BLOCK=agent\n  202   200 crit new.md REX_BLOCK=agent\n")
	f.add("lsof", fmt.Sprintf("p202\nn127.0.0.1:50001->127.0.0.1:%d\n", f.spec))
	for _, record := range []bool{false, true} {
		if record {
			f.review("ddd", 104, 1, "new.md")
		}
		found := f.found()
		equal(t, titles(found.Others), []string{"spec.md crit"})
		if len(found.Others) == 1 && found.Others[0].Waiting {
			t.Error("nobody waits on spec.md")
		}
	}
}

func TestOpensOnTheRight(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.run("toggle")
	self, _ := os.Executable()
	equal(t, f.asked(), [][]string{{"split", "-s", "s1", "-b", "agent", "--split=right", "--ratio=25", // 31 of 124 columns
		"--focus=false", "--shell=none", "--label=🌐 Portside", "--", self, "view", "right"}})
}

func TestWidthReachesThePanel(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.env = append(f.env, "PORTSIDE_WIDTH=61")
	f.run("show", "--block", "agent")
	call := strings.Join(f.asked()[0], " ")
	if !strings.Contains(call, "--ratio=40 --env=PORTSIDE_WIDTH=61 ") { // never more than 40%
		t.Error(call)
	}
}

func TestOpensUnderTodo(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.panes("Todo")
	f.run("toggle")
	equal(t, f.asked()[0][3:7], []string{"-b", "todo", "--split=below", "--ratio=35"})
}

func TestTogglesAnOpenPanel(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	f.panes(panelLabel)
	f.run("show")
	equal(t, len(f.asked()), 0)
	f.run("toggle")
	equal(t, f.asked(), [][]string{{"block", "close", "-s", "s1", "portside"}})
}

func TestMistakes(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	for _, c := range []struct {
		args, stderr string
		code         int
	}{
		{"toggle --block nope", "not in a Rex pane", 1},
		{"view", "view needs a terminal", 1},
		{"auto", "use auto on or auto off", 1},
		{"tpyo", `no command "tpyo"`, 2},
		{"--tpyo", "-tpyo", 2},
		{"toggle now", "too many words", 2},
	} {
		_, errs, code := f.run(strings.Fields(c.args)...)
		if !strings.Contains(errs, c.stderr) || code != c.code {
			t.Errorf("%s: exit %d, %q", c.args, code, errs)
		}
	}
	equal(t, len(f.asked()), 0)
}

func TestHelpAndVersion(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	for _, arg := range []string{"--help", "-h"} {
		if out, _, code := f.run(arg); code != 0 || !strings.HasPrefix(out, "portside - ") {
			t.Errorf("%s: exit %d, %q", arg, code, out)
		}
	}
	out, _, _ := f.run("--version")
	equal(t, out, "portside "+strings.TrimSpace(version)+"\n")
}

func TestAutoOpensOnePanelInTheTabOfANewReview(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	agent := f.command("auto", "run")
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agent.Process.Kill(); agent.Wait() })
	seen := filepath.Join(f.dir, ".local/state/portside/seen.json")
	f.until("seen.json", func() bool { _, err := os.Stat(seen); return err == nil })
	time.Sleep(1500 * time.Millisecond)
	equal(t, len(f.asked()), 0) // reviews that were already open don't count

	f.add("pgrep", "103\n")
	f.add("ps", "  103     1 crit _serve REX_BLOCK=far\n")
	f.review("ccc", 103, serve(t, "127.0.0.1", critDaemon("ccc")), "new.md")
	f.until("a panel", func() bool { return len(f.asked()) > 0 })
	f.until("remembering it", func() bool { data, _ := os.ReadFile(seen); return strings.Contains(string(data), "ccc") })
	time.Sleep(1500 * time.Millisecond)
	equal(t, len(f.asked()), 1)
	equal(t, f.asked()[0][3:5], []string{"-b", "far"})
}

func TestAutoOnAndOff(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs macOS")
	}
	t.Parallel()
	f := newFake(t)
	plist := filepath.Join(f.dir, "Library/LaunchAgents", agentName+".plist")
	if _, errs, code := f.run("auto", "on"); code != 0 {
		t.Fatal(errs)
	}
	if _, err := os.Stat(plist); err != nil {
		t.Error(err)
	}
	f.run("auto", "off")
	if _, err := os.Stat(plist); err == nil {
		t.Error("the LaunchAgent is still there")
	}
	log, _ := os.ReadFile(filepath.Join(f.dir, "commands"))
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	equal(t, string(log), fmt.Sprintf("launchctl bootout %s/%s\nlaunchctl bootstrap %s %s\nlaunchctl bootout %s/%s\n",
		domain, agentName, domain, plist, domain, agentName))
}

func TestLaunchAgent(t *testing.T) {
	t.Setenv("PORTSIDE_OPEN", "a&b")
	plist := string(launchAgent("/x/<portside>"))
	for d := xml.NewDecoder(strings.NewReader(plist)); ; {
		if _, err := d.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"<string>/x/&lt;portside&gt;</string><string>auto</string><string>run</string>",
		"<key>PORTSIDE_OPEN</key><string>a&amp;b</string>"} {
		if !strings.Contains(plist, want) {
			t.Errorf("no %s in\n%s", want, plist)
		}
	}
}
