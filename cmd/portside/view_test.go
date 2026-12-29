package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/creack/pty"
)

// viewer is a running panel in a terminal of its own.
type viewer struct {
	*fake
	cmd *exec.Cmd
	tty *os.File
	mu  sync.Mutex
	all string
}

func startViewer(t *testing.T) *viewer {
	v := &viewer{fake: newFake(t)}
	v.write("opener", "#!/bin/sh\necho \"$1\" >> \"$FAKE/opened\"\n")
	opener := filepath.Join(v.dir, "opener")
	if err := os.Chmod(opener, 0o755); err != nil {
		t.Fatal(err)
	}
	v.env = append(v.env, "PORTSIDE_OPEN="+opener)
	v.cmd = v.command("view")
	tty, err := pty.StartWithSize(v.cmd, &pty.Winsize{Rows: 40, Cols: 44})
	if err != nil {
		t.Fatal(err)
	}
	v.tty = tty
	t.Cleanup(func() {
		tty.Close() // first: on macOS unread output can hold up the viewer's exit
		v.cmd.Process.Kill()
		v.cmd.Wait()
	})
	go func() {
		buf := make([]byte, 65536)
		for {
			n, err := tty.Read(buf)
			v.mu.Lock()
			v.all += string(buf[:n])
			v.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	v.sees("Shop", "Docs")
	return v
}

func (v *viewer) output() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.all
}

// screen is the last frame painted.
func (v *viewer) screen() string { return plain(lastPart(v.output(), "\x1b[2J")[3:]) }

func (v *viewer) sees(texts ...string) {
	v.Helper()
	v.until(fmt.Sprintf("%q on screen", texts), func() bool {
		if !strings.Contains(v.output(), "\x1b[2J") {
			return false
		}
		for _, text := range texts {
			if !strings.Contains(v.screen(), text) {
				return false
			}
		}
		return true
	})
}

func (v *viewer) click(text string) {
	v.Helper()
	for i, line := range strings.Split(v.screen(), "\r\n") {
		if strings.Contains(line, text) {
			fmt.Fprintf(v.tty, "\x1b[<0;8;%dM\x1b[<0;8;%dm", i+1, i+1)
			return
		}
	}
	v.Fatalf("no %q in\n%s", text, v.screen())
}

func (v *viewer) opened(urls ...string) {
	v.Helper()
	want := strings.Join(urls, "\n") + "\n"
	v.until("opening "+want, func() bool {
		got, _ := os.ReadFile(filepath.Join(v.dir, "opened"))
		return string(got) == want
	})
}

func TestViewOpensWhatIsClicked(t *testing.T) {
	t.Parallel()
	v := startViewer(t)
	share, docs := "http://100.101.102.103:9000", fmt.Sprint("http://localhost:", v.docs)
	v.click("100.101.102.103:9000")
	v.opened(share)
	v.click("Docs")
	v.opened(share, docs)
	fmt.Fprint(v.tty, "1")
	v.opened(share, docs, fmt.Sprint("http://localhost:", v.plan))
}

func TestViewShowsOtherTabsAndQuits(t *testing.T) {
	t.Parallel()
	v := startViewer(t)
	if strings.Contains(v.screen(), "spec.md") {
		t.Error("spec.md is in another tab")
	}
	fmt.Fprint(v.tty, "a")
	v.sees("spec.md", "work / api")
	fmt.Fprint(v.tty, "q")
	v.until("leaving the screen as it was", func() bool { return strings.Contains(v.output(), "\x1b[?1049l") })
	if err := v.cmd.Wait(); err != nil {
		t.Error(err)
	}
}

func TestViewFollowsTheSizeOfItsPane(t *testing.T) {
	t.Parallel()
	v := startViewer(t)
	before := strings.Count(v.output(), "\x1b[2J")
	if err := pty.Setsize(v.tty, &pty.Winsize{Rows: 40, Cols: 25}); err != nil {
		t.Fatal(err)
	}
	v.until("a new frame", func() bool { return strings.Count(v.output(), "\x1b[2J") > before })
	v.sees("   ts · 100.101.102.103…")
}

func TestViewDropsAShareThatEnds(t *testing.T) {
	t.Parallel()
	v := startViewer(t)
	v.json("serve.json", obj{})
	v.until(":9000 to go away", func() bool { return !strings.Contains(v.screen(), ":9000") })
	v.sees("Shop")
}
