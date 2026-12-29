// portside lists the local web servers and crit reviews of a Rex tab, in a narrow live panel.
package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
)

const usage = `portside - the local web servers and crit reviews of a Rex tab, in a narrow live panel.

  portside                 list what this tab serves
  portside --all           and the crit reviews of every other tab
  portside --json          the same as JSON
  portside --block BLOCK   look from another pane than $REX_BLOCK
  portside --version

  portside toggle          open or close the panel: under the rexpad Todo pane if the
                           tab has one, else on the right
  portside show | hide     one or the other
  portside view            run the panel in this terminal. Click an address to open it, or
                           press a row's number. a shows other tabs' reviews, q quits.

  portside auto on | off   open the panel by itself when a crit review starts (macOS).
                           A panel you close stays closed until the next review starts
                           in that tab. A LaunchAgent keeps "portside auto run" waiting.

Under a server's own address the panel lists the others that reach it:
  tailnet (ts)  your Tailscale devices, through "tailscale serve" or an open port
  public        the whole internet, through "tailscale funnel"
  lan           the local network, for a server that listens on every address

Environment:
  PORTSIDE_WIDTH   the panel's width in columns (default 30)
  PORTSIDE_OPEN    the command that opens a URL (default: open, or xdg-open on Linux)

"waiting" means a crit command is still connected to the review, so an agent is blocked
until you finish it. "idle" means the page is open but nobody is listening.

It never starts, stops or changes a server or a review.
`

//go:embed VERSION
var version string

func main() {
	// Rex runs this with a thin PATH.
	os.Setenv("PATH", os.Getenv("PATH")+":/opt/homebrew/bin:/usr/local/bin:/usr/sbin:/usr/bin:/bin")
	err := command(os.Args[1:], os.Stdout)
	if errors.Is(err, errUsage) {
		fmt.Fprintf(os.Stderr, "%v\nTry portside --help.\n", err)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "portside:", err)
		os.Exit(1)
	}
}

var errUsage = errors.New("portside: wrong usage")

func command(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("portside", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	block := flags.String("block", os.Getenv("REX_BLOCK"), "")
	all := flags.Bool("all", false, "")
	asJSON := flags.Bool("json", false, "")
	showVersion := flags.Bool("version", false, "")

	// Options may come before or after the command.
	var words []string
	for {
		if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(out, usage)
			return nil
		} else if err != nil {
			return fmt.Errorf("%w: %v", errUsage, err)
		}
		if flags.NArg() == 0 {
			break
		}
		words = append(words, flags.Arg(0))
		args = flags.Args()[1:]
	}
	if *showVersion {
		fmt.Fprintln(out, "portside", strings.TrimSpace(version))
		return nil
	}
	name, what := "list", ""
	if len(words) > 0 {
		name = words[0]
	}
	if len(words) > 1 {
		what = words[1]
	}
	if len(words) > 2 || what != "" && name != "auto" && name != "view" {
		return fmt.Errorf("%w: too many words", errUsage)
	}

	switch name {
	case "list":
		return list(out, *block, *all, *asJSON)
	case "view":
		return view(*block, what)
	case "auto":
		return auto(what, out)
	case "show", "hide", "toggle":
		session, panel, todo, err := panelOf(*block)
		if err != nil {
			return err
		}
		if panel != "" && name != "show" {
			return hide(session, panel)
		}
		if panel == "" && name != "hide" {
			return show(*block, session, todo)
		}
		return nil
	}
	return fmt.Errorf("%w: no command %q", errUsage, name)
}

func list(out io.Writer, block string, all, asJSON bool) error {
	found := snapshot(block)
	if asJSON {
		e := json.NewEncoder(out)
		e.SetEscapeHTML(false)
		e.SetIndent("", "  ")
		return e.Encode(found)
	}
	all = all || block == ""
	if len(found.Tab) == 0 && !(all && len(found.Others) > 0) {
		where := ""
		if block != "" {
			where = " in this tab"
		}
		fmt.Fprintf(out, "Nothing is being served%s.\n", where)
	}
	rows := found.Tab
	if all {
		rows = slices.Concat(rows, found.Others)
	}
	for i, r := range rows {
		dot := "●"
		if !r.live() {
			dot = "○"
		}
		fmt.Fprintf(out, "%s %s\n  %-8s %s\n", dot, printable(r.Title), printable(r.Kind), r.URL)
		for _, a := range r.Also {
			fmt.Fprintf(out, "  %-8s %s\n", a.network(), a.url())
		}
		if r.Review != nil {
			bits := r.status("waiting for you")
			if i >= len(found.Tab) && r.Pane != nil {
				bits = append(bits, printable(r.Pane.Session+" / "+r.Pane.Tab))
			}
			fmt.Fprintf(out, "  %s\n", strings.Join(bits, " · "))
		}
	}
	if n := len(found.Others); n > 0 && !all {
		fmt.Fprintf(out, "%d more in other tabs: portside --all\n", n)
	}
	return nil
}
