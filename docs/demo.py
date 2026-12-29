"""Draws docs/demo.gif and docs/panel.png: the real panel's output, with made-up data.

Run it in a throwaway container, because it listens on ports 5173, 8000 and 55262:
  apt-get install fonts-dejavu-core fonts-noto-color-emoji; pip install pillow pyte
  python3 docs/demo.py OUTPUT_FOLDER
"""

import fcntl
import http.server
import json
import os
import select
import struct
import subprocess
import sys
import tempfile
import termios
import threading
import time
from pathlib import Path

import pyte
from PIL import Image, ImageDraw, ImageFont

ROOT = Path(__file__).resolve().parent.parent
OUT = Path(sys.argv[1])
COLS, ROWS, LEFT = 36, 21, 60
SCALE = 2
CW, CH, PAD, HEAD, FOOT = 9 * SCALE, 19 * SCALE, 12 * SCALE, 34 * SCALE, 40 * SCALE
FONTS = "/usr/share/fonts/truetype"
FONT = ImageFont.truetype(f"{FONTS}/dejavu/DejaVuSansMono.ttf", 15 * SCALE)
BOLD = ImageFont.truetype(f"{FONTS}/dejavu/DejaVuSansMono-Bold.ttf", 15 * SCALE)
SANS = ImageFont.truetype(f"{FONTS}/dejavu/DejaVuSans.ttf", 14 * SCALE)
BG, LINE, FG, DIM = "#1b1b26", "#3a3b4d", "#c9d1f0", "#767a94"
COLOURS = {"default": FG, "blue": "#7aa2f7", "cyan": "#73daca", "magenta": "#bb9af7", "red": "#f7768e", "green": "#9ece6a"}

# The panel as shipped, except that it looks more often and has a made-up LAN address.
VIEW = f"""
import importlib.machinery, importlib.util, sys
sys.dont_write_bytecode = True
l = importlib.machinery.SourceFileLoader("portside", {str(ROOT / "bin/portside")!r})
p = importlib.util.module_from_spec(importlib.util.spec_from_loader("portside", l)); l.exec_module(p)
p.lan_ip, p.REFRESH, sys.argv = (lambda: "192.168.1.20"), 0.3, ["portside", "view"]
p.main()
"""


def serve(port, page, session=None):
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(200)
            self.end_headers()
            crit = session and self.path == "/api/session"
            self.wfile.write((json.dumps({"session_key": session}) if crit else f"<title>{page}</title>").encode())

        def log_message(self, *_):
            pass
    threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever,
                     daemon=True).start()


class Demo:
    def __init__(self, folder):
        self.dir, self.shell, self.frames, self.ports = Path(folder), [], [], []
        self.screen = pyte.Screen(COLS, ROWS)
        self.stream = pyte.ByteStream(self.screen)
        self.write("serve.json", {})
        for name in ("pgrep", "ps", "lsof"):
            (self.dir / name).write_text("")
        self.state()

    def write(self, name, data):
        tmp = self.dir / (name + ".new")
        tmp.write_text(json.dumps(data))
        tmp.replace(self.dir / name)

    def state(self):
        block = lambda i: {"block_id": i, "label": "shell"}
        self.write("rex.json", {"sessions": [{"session_id": "s", "label": "shop", "windows": [
            {"window_id": "w", "label": "web", "layers": [{"blocks": [block("agent"), block("dev")]}]}]}],
            "size": {}, "ports": {"dev": {
                "ports": [{"port": p, "address": a, "pid": p} for p, a, *_ in self.ports],
                "processes": [{"pid": p, "name": n, "cwd": "/shop"} for p, _, n in self.ports]}}})

    def add(self, port, address, name, page):
        serve(port, page)
        self.ports.append((port, address, name))
        self.state()

    def review(self):
        serve(55262, "", "r1")
        (self.dir / "pgrep").write_text("101\n201\n")
        (self.dir / "ps").write_text("  101 1 crit _serve REX_BLOCK=agent\n  201 1 crit plan.md REX_BLOCK=agent\n")
        (self.dir / "lsof").write_text("p201\nn127.0.0.1:50000->127.0.0.1:55262\n")
        folder = self.dir / ".crit/sessions"
        folder.mkdir(parents=True)
        now = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(time.time() - 130))
        (folder / "r1.json").write_text(json.dumps(
            {"pid": 101, "port": 55262, "host": "127.0.0.1", "args": ["checkout-plan.md"], "started_at": now}))

    def start(self):
        self.fd, tty = os.openpty()
        fcntl.ioctl(tty, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, COLS, 0, 0))
        env = {**os.environ, "HOME": str(self.dir), "FAKE": str(self.dir), "REX_BLOCK": "agent",
               "PATH": f"{ROOT}/tests/fake:{os.environ['PATH']}", "PORTSIDE_OPEN": "true"}
        self.viewer = subprocess.Popen([sys.executable, "-c", VIEW], env=env, stdin=tty, stdout=tty, stderr=tty)
        os.close(tty)

    def until(self, text):
        end = time.monotonic() + 20
        while not any(text in line for line in self.screen.display):
            if time.monotonic() > end:
                sys.exit(f"never saw {text!r}:\n" + "\n".join(self.screen.display))
            if select.select([self.fd], [], [], 0.2)[0]:
                self.stream.feed(os.read(self.fd, 65536))

    def type(self, command, caption):
        for n in range(0, len(command) + 1, 3):
            self.frame(60, caption, typing=command[:n])
        self.frame(350, caption, typing=command)
        self.shell.append(("$ ", command))

    def say(self, *lines):
        self.shell += [("", line) for line in lines]

    def frame(self, ms, caption="", typing=None, pointer=None, hot=None):
        width = PAD * 4 + (LEFT + COLS) * CW
        im = Image.new("RGB", (width, HEAD + ROWS * CH + PAD + FOOT), BG)
        d = ImageDraw.Draw(im)
        split = PAD * 2 + LEFT * CW
        d.line((split, 0, split, im.height - FOOT), fill=LINE, width=SCALE)
        d.line((0, im.height - FOOT, width, im.height - FOOT), fill=LINE, width=SCALE)
        d.text((PAD, 9 * SCALE), "shop", font=SANS, fill=DIM)
        globe = Image.new("RGBA", (136, 128))
        ImageDraw.Draw(globe).text((0, 0), "🌐", font=ImageFont.truetype(f"{FONTS}/noto/NotoColorEmoji.ttf", 109),
                                   embedded_color=True)
        globe = globe.resize((19 * SCALE, 18 * SCALE))
        im.paste(globe, (split + PAD, 8 * SCALE), globe)
        d.text((split + PAD + 25 * SCALE, 9 * SCALE), "Portside", font=SANS, fill=FG)
        lines = self.shell + ([("$ ", typing)] if typing is not None else [("$ ", "")])
        for row, (prompt, text) in enumerate(lines[-ROWS:]):
            y = HEAD + row * CH
            d.text((PAD, y), prompt, font=BOLD, fill=COLOURS["green"])
            d.text((PAD + len(prompt) * CW, y), text, font=FONT, fill=FG if prompt else DIM)
            if row == len(lines[-ROWS:]) - 1:
                x = PAD + (len(prompt) + len(text)) * CW
                d.rectangle((x, y, x + CW, y + CH - 3 * SCALE), fill=DIM)
        # Portside uses the faint attribute, which pyte drops: grey is put back by meaning.
        for row in range(ROWS):
            text = self.screen.display[row]
            faint = "waiting" in text or "other tabs" in text or "No URLs" in text
            y = HEAD + row * CH
            if hot == row:
                d.rectangle((split + SCALE, y - SCALE, width, y + CH - 3 * SCALE), fill="#2c2e42")
            for col in range(COLS):
                c = self.screen.buffer[row][col]
                if c.data.strip():
                    x = split + PAD + col * CW
                    fill = DIM if faint or c.data == "·" else COLOURS.get(c.fg, FG)
                    d.text((x, y), c.data, font=BOLD if c.bold else FONT, fill=fill)
                    if c.underscore:
                        d.line((x, y + 17 * SCALE, x + CW, y + 17 * SCALE), fill=fill, width=SCALE)
        if pointer:
            x, y = split + PAD + pointer[0] * CW, HEAD + pointer[1] * CH + CH // 2
            shape = [(0, 0), (0, 17), (4, 13), (7, 20), (10, 19), (7, 12), (12, 12)]
            d.polygon([(x + a * SCALE, y + b * SCALE) for a, b in shape], fill="white", outline="black")
        d.text((PAD, im.height - FOOT + 11 * SCALE), caption, font=SANS, fill=FG)
        self.frames.append((im, ms))

    def row(self, text):
        return next(i for i, line in enumerate(self.screen.display) if text in line)


with tempfile.TemporaryDirectory() as folder:
    demo = Demo(folder)
    demo.start()
    demo.until("No URLs")
    caption = "Start a server: it shows up by its page title"
    demo.type("npm run dev", caption)
    demo.say("  ready on http://localhost:5173", "")
    demo.add(5173, "127.0.0.1", "node", "Shop")
    demo.until("5173")
    demo.frame(1600, caption)
    caption = "Listening on every address? You see the ones others can use"
    demo.type("python3 -m http.server 8000", caption)
    demo.say("  Serving HTTP on 0.0.0.0 port 8000", "")
    demo.add(8000, "0.0.0.0", "python3.13", "Shop docs")
    demo.until("192.168.1.20")
    demo.frame(2400, caption)
    caption = "An agent opens a crit review and waits for you"
    demo.type("crit checkout-plan.md", caption)
    demo.say("  Waiting for your review…", "")
    demo.review()
    demo.until("waiting")
    demo.frame(2200, caption)
    caption = "Share a server with your Tailscale devices"
    demo.type("tailscale serve --bg --tcp 5173 tcp://localhost:5173", caption)
    demo.say("")
    tcp = {"TCP": {"5173": {"TCPForward": "127.0.0.1:5173"}}}
    demo.write("serve.json", tcp)
    demo.until("100.101.102.103:5173")
    demo.frame(2400, caption)
    caption = "Open to the whole internet? It says so in red"
    demo.type("tailscale funnel --bg 8000", caption)
    demo.say("")
    name = "mac.example.ts.net:443"
    demo.write("serve.json", {"TCP": {**tcp["TCP"], "443": {"HTTPS": True}}, "AllowFunnel": {name: True},
                              "Web": {name: {"Handlers": {"/": {"Proxy": "http://127.0.0.1:8000"}}}}})
    demo.until("public")
    demo.frame(2800, caption)
    still = len(demo.frames) - 1
    caption, row = "Click an address, or press a row's number, to open it", demo.row("100.101.102.103:5173")
    for step in range(8):
        demo.frame(50, caption, pointer=(30 - step * 1.5, ROWS - 2 - (ROWS - 2 - row) * step / 7))
    demo.frame(1800, caption, pointer=(19.5, row), hot=row)
    demo.viewer.kill()
    demo.viewer.wait(timeout=5)

    OUT.mkdir(parents=True, exist_ok=True)
    split = PAD * 2 + LEFT * CW
    image = demo.frames[still][0]
    image.crop((split + SCALE, 0, image.width, image.height - FOOT)).save(OUT / "panel.png", optimize=True)
    palette = image.quantize(128)
    small = [f.resize((f.width * 5 // 8, f.height * 5 // 8), Image.LANCZOS).quantize(palette=palette, dither=0)
             for f, _ in demo.frames]
    small[0].save(OUT / "demo.gif", save_all=True, append_images=small[1:], loop=0, optimize=True,
                  duration=[ms for _, ms in demo.frames])
