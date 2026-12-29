package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const agentName = "io.github.stv-io.portside"

func seenFile() string { return filepath.Join(stateDir(), "portside/seen.json") }

// auto opens the panel by itself when a crit review starts.
func auto(what string, out io.Writer) error {
	if what == "run" {
		return autoRun()
	}
	if what != "on" && what != "off" {
		return errors.New("use auto on or auto off")
	}
	if runtime.GOOS != "darwin" {
		return errors.New("auto needs macOS")
	}
	plist := filepath.Join(os.Getenv("HOME"), "Library/LaunchAgents", agentName+".plist")
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	exec.Command("launchctl", "bootout", domain+"/"+agentName).Run() // it may not be loaded
	os.Remove(plist)
	if what == "off" {
		os.Remove(seenFile())
		fmt.Fprintln(out, "The panel no longer opens by itself.")
		return nil
	}

	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := remember(started()); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(plist, launchAgent(self), 0o644); err != nil {
		return err
	}
	// The old agent can take a moment to go away, and until then launchctl refuses.
	var message []byte
	for range 10 {
		if message, err = exec.Command("launchctl", "bootstrap", domain, plist).CombinedOutput(); err == nil {
			fmt.Fprintf(out, "The panel opens by itself when a review starts (%s).\n", plist)
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("launchctl: %s", bytes.TrimSpace(message))
}

func launchAgent(self string) []byte {
	text := func(s string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(s))
		return "<string>" + b.String() + "</string>"
	}
	env := ""
	for _, s := range settings() {
		env += "<key>" + s[0] + "</key>" + text(s[1])
	}
	return []byte(xml.Header + `<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key>` + text(agentName) + `
<key>ProgramArguments</key><array>` + text(self) + text("auto") + text("run") + `</array>
<key>EnvironmentVariables</key><dict>` + env + `</dict>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ProcessType</key><string>Background</string>
<key>StandardErrorPath</key>` + text(filepath.Join(filepath.Dir(seenFile()), "auto.log")) + `
</dict></plist>
`)
}

// started gives each review that crit has on record, and when it started.
func started() map[string]string {
	out := map[string]string{}
	for id, r := range records() {
		out[id] = r.StartedAt
	}
	return out
}

func remember(seen map[string]string) error {
	data, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(seenFile()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(seenFile(), data, 0o644)
}

// autoRun opens the panel in the tab of every review that starts, until stopped.
func autoRun() error {
	seen := map[string]string{}
	if data, err := os.ReadFile(seenFile()); err != nil || json.Unmarshal(data, &seen) != nil {
		seen = started()
		if err := remember(seen); err != nil {
			return err
		}
	}
	waiting := map[string]time.Time{} // new reviews that don't answer yet
	for last := ""; ; time.Sleep(time.Second) {
		state := sessionsState()
		if state == last && len(waiting) == 0 {
			continue
		}
		last = state
		now, fresh := started(), map[string]bool{}
		for id, t := range now {
			if old, ok := seen[id]; !ok || old != t {
				fresh[id] = true
			}
		}
		if len(fresh) > 0 {
			rows, _ := look("")
			tabs := map[string]bool{}
			for _, r := range rows {
				if !fresh[r.ID] {
					continue
				}
				delete(fresh, r.ID)
				delete(waiting, r.ID)
				if r.Pane == nil || tabs[r.Pane.WindowID] {
					continue
				}
				tabs[r.Pane.WindowID] = true
				session, panel, todo, err := panelOf(r.Pane.BlockID)
				if err == nil && panel == "" {
					err = show(r.Pane.BlockID, session, todo)
				}
				if err != nil { // the pane went away meanwhile
					fmt.Fprintln(os.Stderr, "portside:", err)
				}
			}
		}
		// One that doesn't answer yet may still be starting: give it 15 seconds.
		for id := range waiting {
			if !fresh[id] {
				delete(waiting, id)
			}
		}
		for id := range fresh {
			if since, ok := waiting[id]; !ok {
				waiting[id] = time.Now()
			} else if time.Since(since) >= 15*time.Second {
				delete(waiting, id)
				continue
			}
			delete(now, id)
		}
		if fmt.Sprint(now) != fmt.Sprint(seen) {
			if err := remember(now); err != nil {
				return err
			}
			seen = now
		}
	}
}

// sessionsState changes when a file in crit's sessions folders does.
func sessionsState() string {
	var b strings.Builder
	for _, dir := range sessionDirs() {
		files, _ := os.ReadDir(dir)
		for _, f := range files {
			if info, err := f.Info(); err == nil {
				fmt.Fprintln(&b, f.Name(), info.ModTime().UnixNano())
			}
		}
	}
	return b.String()
}
