# rex-portside

Your ports, at the side. A narrow live panel for the
[Rex](https://www.superlogical.com/rex) terminal that lists the web servers
running in the current tab, and the [crit](https://crit.md) reviews waiting for
you. Click one to open it.

![Portside next to a terminal: a crit review and two dev servers, then a Tailscale address and a public address appear as they are shared](docs/demo.gif)

<sub>The real panel's output with made-up data, drawn by [docs/demo.py](docs/demo.py). Waiting time is cut.</sub>

- **Only this tab.** Servers started in the tab's panes, by page title. Databases
  and other ports that don't speak HTTP are left out.
- **Every address that works.** Under `localhost` you also see the address for your
  other Tailscale devices, for the local network, and, in red, any address that is
  open to the whole internet.
- **Crit reviews.** Which file, how long ago, how many comments are open, and
  whether an agent is blocked until you finish. Press `a` for other tabs' reviews.
- **Opens by itself** when a crit review starts, if you want that (macOS).

## Requirements

- Rex on macOS. The panel's tests also pass on Linux, but opening by itself needs macOS.
- Python 3.9 or later. There is nothing else to install.
- Optional: crit, and Tailscale.

## Install

### With [Amber](https://github.com/rawnly/amber)

```lua
-- ~/.config/rex/init.lua
amber.setup({
  plugins = {
    { "stv-io/rex-portside", opts = {} },
  },
})
```

```sh
amber install
```

### By hand

```sh
git clone https://github.com/stv-io/rex-portside ~/.config/rex/plugins/rex-portside
```

```lua
-- ~/.config/rex/init.lua
local dir = os.getenv("HOME") .. "/.config/rex/plugins/rex-portside"
package.path = dir .. "/lua/?/init.lua;" .. package.path
require("rex-portside").setup({})
```

```sh
rex config check && rex config reload
```

## Use

<img src="docs/panel.png" width="300" align="right" alt="The panel: a crit review waiting for 2 minutes, a node server with a Tailscale address, and a Python server with public, Tailscale and local network addresses">

| Key | Where | What it does |
| --- | --- | --- |
| `cmd+shift+o` | any pane | Open or close the panel |
| click | panel | Open that address |
| `1` to `9` | panel | Open that row's first address |
| `a` | panel | Show or hide reviews from other tabs |
| `q` | panel | Close it |

The panel opens on the right, or under the
[rexpad](https://github.com/almonk/rexpad) Todo pane if the tab has one.

| Label | Who can reach it | When it appears |
| --- | --- | --- |
| `tailnet`, or `ts` when space is tight | your Tailscale devices | `tailscale serve`, or the server listens on every address |
| `lan` | the local network | the server listens on every address |
| `public` | anyone on the internet | `tailscale funnel` |

A new share appears within about 15 seconds.

The command palette also has **Portside: Open When a Crit Review Starts** and
**Portside: Stop Opening by Itself**. The first installs a LaunchAgent,
`io.github.stv-io.portside`; the second removes it.

### In a shell

`bin/portside` is the whole program; the plugin only gives it a key. Link it into
your `PATH` to use it directly:

```sh
portside            # list what this tab serves
portside --all      # and the reviews of other tabs
portside --json
portside toggle
portside --help
```

## Options

```lua
require("rex-portside").setup({
  key   = "cmd+shift+o",  -- false for no key
  width = 30,             -- columns
  open  = "open",         -- the command that opens a URL
})
```

With Amber, put them in `opts`.

## What it does on your machine

- It asks rex, `ps`, `lsof` and `tailscale` what is running, every 3 seconds while
  the panel is open.
- It requests `/` from each server in the tab to read its title: every 5 minutes, or
  every 30 seconds for a port that didn't answer.
- It never starts, stops or changes a server or a review, and contacts nothing outside
  your machine.
- Closing the panel closes the pane labelled "🌐 Portside" in the current tab.

It finds reviews by reading crit's session files, which crit doesn't document. A crit
update can break that part.

## Uninstall

Run **Portside: Stop Opening by Itself** if you turned it on, then remove the plugin
from `init.lua`.

## Develop

```sh
python3 -m unittest tests/test_portside.py
lua tests/test_plugin.lua
```

The tests use stand-ins for rex, crit and Tailscale (`tests/fake`), and refuse to start
without them. Tests may only stop processes through the `Popen` that started them, never
with `os.kill` or `pkill`.

rex-portside is a community project. Superlogical does not maintain or endorse it.

## License

MIT
