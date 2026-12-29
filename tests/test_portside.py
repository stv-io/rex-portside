"""Tests for bin/portside. They need no rex, crit or Tailscale: tests/fake stands in for
those commands, and the web servers and crit daemon are small ones started here."""

import contextlib
import fcntl
import http.server
import importlib.machinery
import importlib.util
import io
import json
import os
import re
import select
import shutil
import struct
import subprocess
import sys
import tempfile
import termios
import threading
import time
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
BIN = ROOT / "bin/portside"
FAKES = ROOT / "tests/fake"
sys.dont_write_bytecode = True


def setUpModule():
    """Without a stand-in, portside would find the real command and act on the real rex."""
    missing = [n for n in ("rex", "tailscale", "pgrep", "ps", "lsof") if not shutil.which(n, path=str(FAKES))]
    if missing:
        raise RuntimeError(f"missing or not executable in {FAKES}: {', '.join(missing)}")


def module():
    loader = importlib.machinery.SourceFileLoader("portside", str(BIN))
    m = importlib.util.module_from_spec(importlib.util.spec_from_loader("portside", loader))
    loader.exec_module(m)
    return m


def serve(page, host="127.0.0.1", session=None):
    """A web server on a free port; with session it answers like that crit daemon."""
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            crit = session and self.path == "/api/session"
            body = json.dumps({"session_key": session}) if crit else f"<title>{page}</title>"
            self.send_response(200)
            self.end_headers()
            self.wfile.write(body.encode())

        def log_message(self, *_):
            pass
    server = http.server.ThreadingHTTPServer((host, 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server


def plain(text):
    return re.sub(r"\x1b\[[?<>\d;]*[A-Za-z]", "", text)


class Addresses(unittest.TestCase):
    """What reaches a server besides localhost."""

    @classmethod
    def setUpClass(cls):
        cls.p = module()

    def shared(self, config):
        return self.p.shared(config, "100.101.102.103", "mac.example.ts.net")

    def test_tcp_share_uses_the_ip_and_the_shared_port(self):
        self.assertEqual(self.shared({"TCP": {"9000": {"TCPForward": "127.0.0.1:5173"}}}),
                         {5173: [("tailnet", "http://100.101.102.103:9000")]})

    def test_https_share_with_paths(self):
        web = {"mac.example.ts.net:443": {"Handlers": {
            "/": {"Proxy": "http://127.0.0.1:3000"}, "/api": {"Proxy": "http://localhost:4000"},
            "/files": {"Path": "/tmp"}}}}
        self.assertEqual(self.shared({"TCP": {"443": {"HTTPS": True}}, "Web": web}), {
            3000: [("tailnet", "https://mac.example.ts.net")],
            4000: [("tailnet", "https://mac.example.ts.net/api")]})

    def test_http_share_on_another_port(self):
        web = {"mac.example.ts.net:8080": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:3000"}}}}
        self.assertEqual(self.shared({"TCP": {"8080": {"HTTP": True}}, "Web": web}),
                         {3000: [("tailnet", "http://mac.example.ts.net:8080")]})

    def test_funnel_is_public(self):
        on = {"mac.example.ts.net:443": True}
        web = {"mac.example.ts.net:443": {"Handlers": {"/": {"Proxy": "http://127.0.0.1:3000"}}}}
        public = {3000: [("public", "https://mac.example.ts.net")]}
        config = {"TCP": {"443": {"HTTPS": True}}, "Web": web, "AllowFunnel": on}
        self.assertEqual(self.shared(config), public)
        self.assertEqual(self.shared({"Foreground": {"abc": config}}), public)
        self.assertEqual(self.shared({"TCP": {"443": {"TCPForward": "127.0.0.1:3000"}}, "AllowFunnel": on}),
                         {3000: [("public", "https://mac.example.ts.net:443")]})

    def also(self, addresses, ip="100.101.102.103", shares=None):
        self.p.TAILNET.update(due=time.monotonic() + 60, ip=ip, shared=shares or {})
        self.p.lan_ip = lambda: "192.168.1.20"
        return self.p.also(addresses, 3000)

    def test_loopback_only(self):
        self.assertEqual(self.also({"127.0.0.1"}), [])
        self.assertEqual(self.also({"::1"}), [])

    def test_every_address(self):
        lan = ("lan", "http://192.168.1.20:3000")
        self.assertEqual(self.also({"0.0.0.0", "::"}), [("tailnet", "http://100.101.102.103:3000"), lan])
        self.assertEqual(self.also({"*"}, ip=None), [lan])

    def test_a_share_is_listed_once(self):
        share = ("tailnet", "http://100.101.102.103:3000")
        self.assertEqual(self.also({"0.0.0.0"}, shares={3000: [share]}).count(share), 1)

    def test_a_server_on_one_other_address(self):
        self.assertEqual(self.p.url_of({"192.168.1.20"}, 3000), "http://192.168.1.20:3000")
        self.assertEqual(self.also({"192.168.1.20"}), [])
        self.assertEqual(self.p.url_of({"fd7a:115c:a1e0::1"}, 80), "http://[fd7a:115c:a1e0::1]:80")


class Drawing(unittest.TestCase):
    ROWS = [
        {"title": "A page with a title that is much too long", "kind": "python", "url": "http://localhost:18770",
         "also": [("tailnet", "http://100.127.255.255:18770"), ("lan", "http://192.168.100.100:18770"),
                  ("public", "https://mac.example.ts.net:8443")]},
        {"title": "plan.md", "kind": "crit", "url": "http://localhost:55262", "also": [],
         "waiting": True, "age": "8h", "unresolved": 2, "pane": None}]
    OTHER = [{"title": "other.md", "kind": "crit", "url": "http://localhost:60000", "also": [], "waiting": False,
              "age": "1d", "unresolved": 0, "pane": {"session": "work", "tab": "api"}}]

    def draw(self, cols, rows=40, expanded=False):
        p = module()
        p.os.get_terminal_size, real = (lambda *_: os.terminal_size((cols, rows))), os.get_terminal_size
        out = io.StringIO()
        try:
            with contextlib.redirect_stdout(out):
                links, urls = p.draw((self.ROWS, self.OTHER), expanded)
        finally:
            p.os.get_terminal_size = real
        return plain(out.getvalue()).split("\r\n"), links, urls

    def test_nothing_is_wider_than_the_panel(self):
        for cols in (22, 31, 40, 80):
            for line in self.draw(cols, expanded=True)[0]:
                self.assertLessEqual(len(line), cols, line)

    def test_every_line_opens_the_address_it_shows(self):
        screen, links, _ = self.draw(60)
        for row, line in enumerate(screen, 1):
            for address in re.findall(r"\S+:\d+$", line):
                self.assertEqual(links[row].split("://")[1], address)
        self.assertEqual(sum("·" in line for line in screen), 6)

    def test_tailnet_gets_short_when_it_must(self):
        self.assertIn("   ts · 100.127.255.255:18770", self.draw(31)[0])
        self.assertIn("   tailnet · 100.127.255.255:18770", self.draw(40)[0])

    def test_other_tabs(self):
        screen, links, urls = self.draw(31)
        self.assertIn("a: 1 in other tabs", screen[-1])
        self.assertEqual(links[len(screen)], "more")
        self.assertEqual(len(urls), 2)
        screen, _, urls = self.draw(31, expanded=True)
        self.assertIn("   work / api", screen)
        self.assertEqual(len(urls), 3)

    def test_a_short_panel_has_no_links_off_screen(self):
        screen, links, _ = self.draw(31, rows=6)
        self.assertLessEqual(len(screen), 6)
        self.assertLessEqual(max(links), 6)


class Fake(unittest.TestCase):
    """A tab "web" with an agent pane, a server pane and maybe a Todo pane, and a tab "api"."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.dir = Path(tmp.name)
        self.site, self.crit, self.far = serve("Shop"), serve("", session="aaa"), serve("", session="bbb")
        self.wild = serve("Docs", host="0.0.0.0")
        for s in (self.site, self.crit, self.far, self.wild):
            self.addCleanup(s.server_close)
            self.addCleanup(s.shutdown)
        self.port = {n: getattr(self, n).server_port for n in ("site", "crit", "far", "wild")}
        self.state(todo=False)
        (self.dir / "serve.json").write_text(json.dumps(
            {"TCP": {"9000": {"TCPForward": f"127.0.0.1:{self.port['site']}"}}}))
        # 101 and 102 are the crit daemons, 201 a crit command still connected to the first.
        (self.dir / "pgrep").write_text("101\n102\n201\n")
        (self.dir / "ps").write_text("  101     1 crit _serve REX_BLOCK=agent\n  102     1 crit _serve REX_BLOCK=far\n"
                                     "  201   200 crit plan.md REX_BLOCK=agent\n")
        (self.dir / "lsof").write_text(f"p201\nn127.0.0.1:50000->127.0.0.1:{self.port['crit']}\n")
        self.review("aaa", 101, self.port["crit"], "docs/plan.md")
        self.review("bbb", 102, self.port["far"], "spec.md")
        self.env = {**os.environ, "HOME": str(self.dir), "FAKE": str(self.dir), "REX_BLOCK": "agent",
                    "PATH": f"{FAKES}:{os.environ['PATH']}", "PORTSIDE_OPEN": str(self.dir / "opener")}
        for name in ("XDG_STATE_HOME", "PORTSIDE_WIDTH"):
            self.env.pop(name, None)
        (self.dir / "opener").write_text('#!/bin/sh\necho "$1" >> "$FAKE/opened"\n')
        (self.dir / "opener").chmod(0o755)

    def state(self, todo=False, panel=False):
        labels = {"agent": "shell", "dev": "shell", **({"todo": "Todo"} if todo else {}),
                  **({"panel": "🌐 Portside"} if panel else {})}
        tab = {"window_id": "w1", "label": "web", "layers": [
            {"blocks": [{"block_id": b, "label": n} for b, n in labels.items()]}]}
        far = {"window_id": "w2", "label": "api", "layers": [{"blocks": [{"block_id": "far", "label": "shell"}]}]}
        ports = [{"port": self.port["site"], "address": "127.0.0.1", "pid": 301},
                 {"port": self.port["wild"], "address": "0.0.0.0", "pid": 302},
                 {"port": 1, "address": "127.0.0.1", "pid": 303}]
        (self.dir / "rex.json").write_text(json.dumps({
            "sessions": [{"session_id": "s1", "label": "work", "windows": [tab, far]}],
            "size": {"agent": {"columns": 124, "rows": 50, "owner": "client"}},
            "ports": {"dev": {"ports": ports, "processes": [
                {"pid": 301, "name": "node", "cwd": "/x/shop"}, {"pid": 302, "name": "Python3.13", "cwd": "/x/docs"},
                {"pid": 303, "name": "postgres", "cwd": "/x/db"}]}}}))

    def review(self, key, pid, port, file):
        folder = self.dir / ".crit/sessions"
        folder.mkdir(parents=True, exist_ok=True)
        (folder / f"{key}.json").write_text(json.dumps(
            {"pid": pid, "port": port, "host": "127.0.0.1", "args": [file], "started_at": "2026-01-01T00:00:00Z"}))

    def run_(self, *argv, **env):
        return subprocess.run([sys.executable, str(BIN), *argv], env={**self.env, **env},
                              capture_output=True, text=True, timeout=20)

    def log(self):
        log = self.dir / "log"
        return [json.loads(line) for line in log.read_text().splitlines()] if log.exists() else []


class Listing(Fake):
    def test_only_this_tab(self):
        found = json.loads(self.run_("--json").stdout)
        self.assertEqual({(r["title"], r["kind"]) for r in found["tab"]},
                         {("plan.md", "crit"), ("Shop", "node"), ("Docs", "python")})
        self.assertEqual([(r["title"], r["pane"]["tab"]) for r in found["others"]], [("spec.md", "api")])

    def test_waiting(self):
        found = json.loads(self.run_("--json").stdout)
        self.assertTrue(next(r for r in found["tab"] if r["kind"] == "crit")["waiting"])
        self.assertFalse(found["others"][0]["waiting"])

    def test_addresses(self):
        rows = {r["title"]: r for r in json.loads(self.run_("--json").stdout)["tab"]}
        self.assertEqual(rows["Shop"]["also"], [["tailnet", "http://100.101.102.103:9000"]])
        self.assertIn(["tailnet", f"http://100.101.102.103:{self.port['wild']}"], rows["Docs"]["also"])

    def test_text(self):
        out = self.run_().stdout
        self.assertIn(f"http://localhost:{self.port['site']}", out)
        self.assertIn("1 more in other tabs: portside --all", out)
        self.assertNotIn("spec.md", out)
        self.assertIn("work / api", self.run_("--all").stdout)

    def test_without_crit(self):
        for f in (self.dir / ".crit/sessions").iterdir():
            f.unlink()
        (self.dir / "pgrep").write_text("")
        found = json.loads(self.run_("--json").stdout)
        self.assertEqual(({r["title"] for r in found["tab"]}, found["others"]), ({"Shop", "Docs"}, []))

    def test_a_dead_review_is_left_out(self):
        self.review("ccc", 103, 1, "dead.md")
        self.assertNotIn("dead.md", self.run_("--all").stdout)


class Panel(Fake):
    def test_opens_on_the_right_at_its_width(self):
        self.run_("toggle")
        split, = self.log()
        self.assertEqual(split[:6], ["split", "-s", "s1", "-b", "agent", "--split=right"])
        self.assertIn("--ratio=25", split)  # 31 of 124 columns
        self.assertIn("--focus=false", split)

    def test_width_setting_reaches_the_panel(self):
        self.run_("show", PORTSIDE_WIDTH="61")
        split, = self.log()
        self.assertIn("--ratio=40", split)  # never more than 40%
        self.assertIn("--env=PORTSIDE_WIDTH=61", split)

    def test_opens_under_todo(self):
        self.state(todo=True)
        self.run_("toggle")
        self.assertEqual(self.log()[0][3:6], ["-b", "todo", "--split=below"])

    def test_toggle_closes_and_show_does_nothing_when_open(self):
        self.state(panel=True)
        self.run_("show")
        self.assertEqual(self.log(), [])
        self.run_("toggle")
        self.assertEqual(self.log(), [["block", "close", "-s", "s1", "panel"]])

    def test_outside_rex(self):
        r = self.run_("toggle", REX_BLOCK="nope")
        self.assertEqual((r.returncode, "not in a Rex pane" in r.stderr), (1, True))


class Viewer(Fake):
    def setUp(self):
        super().setUp()
        self.fd, tty = os.openpty()
        try:
            fcntl.ioctl(tty, termios.TIOCSWINSZ, struct.pack("HHHH", 40, 44, 0, 0))
            # Popen, not a raw fork and os.kill: it never signals a process that it knows has ended.
            self.viewer = subprocess.Popen([sys.executable, str(BIN), "view"], env=self.env,
                                           stdin=tty, stdout=tty, stderr=tty)
        except BaseException:
            os.close(self.fd)
            raise
        finally:
            os.close(tty)
        self.addCleanup(self.stop)
        self.seen = ""
        self.screen = self.until(lambda s: "Docs" in s and "Shop" in s)

    def stop(self):
        os.close(self.fd)  # first: on macOS unread output can hold up the viewer's exit
        self.viewer.kill()
        self.viewer.wait(timeout=5)

    def until(self, ok, seconds=10):
        """The last frame painted, once it passes."""
        end, last, ended = time.monotonic() + seconds, "", False
        while time.monotonic() < end and not ended:
            if select.select([self.fd], [], [], 0.1)[0]:
                try:
                    data = os.read(self.fd, 65536)
                except OSError:
                    data = b""
                ended = not data
                self.seen += data.decode(errors="replace")
            last = plain(self.seen.rsplit("\x1b[2J", 1)[-1])
            if ok(last):
                return last
        self.fail(f"never appeared; last frame:\n{last}")

    def opened(self, count):
        end, file = time.monotonic() + 5, self.dir / "opened"
        while time.monotonic() < end:
            got = file.read_text().split() if file.exists() else []
            if len(got) >= count:
                return got
            time.sleep(0.05)
        self.fail(f"opened {got}, wanted {count}")

    def row(self, text):
        return next(i for i, line in enumerate(self.screen.split("\r\n"), 1) if text in line)

    def test_click_and_key_open_addresses(self):
        os.write(self.fd, b"\x1b[<0;8;%dM" % self.row("100.101.102.103:9000"))
        self.assertEqual(self.opened(1), ["http://100.101.102.103:9000"])
        os.write(self.fd, b"\x1b[<0;8;%dM" % self.row("Docs"))
        self.assertEqual(self.opened(2)[1], f"http://localhost:{self.port['wild']}")
        os.write(self.fd, b"1")
        self.assertEqual(self.opened(3)[2], f"http://localhost:{self.port['crit']}")

    def test_other_tabs_and_quit(self):
        self.assertNotIn("spec.md", self.screen)
        os.write(self.fd, b"a")
        self.until(lambda s: "spec.md" in s and "work / api" in s)
        os.write(self.fd, b"q")
        self.until(lambda s: "\x1b[?1049l" in self.seen)
        self.assertEqual(self.viewer.wait(timeout=5), 0)

    def test_a_share_that_ends_goes_away(self):
        (self.dir / "serve.json").write_text("{}")
        self.until(lambda s: "Shop" in s and ":9000" not in s, 20)


@unittest.skipUnless(sys.platform == "darwin", "auto needs macOS")
class Auto(Fake):
    def setUp(self):
        super().setUp()
        self.agent = subprocess.Popen([sys.executable, str(BIN), "auto", "run"], env=self.env)
        self.addCleanup(self.agent.wait)
        self.addCleanup(self.agent.kill)
        self.wait(lambda: (self.dir / ".local/state/portside/seen.json").exists())

    def wait(self, ok, seconds=10):
        end = time.monotonic() + seconds
        while not ok():
            self.assertLess(time.monotonic(), end, "timed out")
            time.sleep(0.05)

    def test_a_new_review_opens_one_panel_in_its_tab(self):
        time.sleep(0.5)
        self.assertEqual(self.log(), [])  # reviews that were already open don't count
        new = serve("", session="ccc")
        self.addCleanup(new.server_close)
        self.addCleanup(new.shutdown)
        with open(self.dir / "pgrep", "a") as f:
            f.write("103\n")
        with open(self.dir / "ps", "a") as f:
            f.write("  103     1 crit _serve REX_BLOCK=far\n")
        self.review("ccc", 103, new.server_port, "new.md")
        self.wait(lambda: self.log())
        time.sleep(1)
        split, = self.log()
        self.assertEqual(split[3:5], ["-b", "far"])


if __name__ == "__main__":
    unittest.main()
