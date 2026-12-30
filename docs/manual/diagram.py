"""Draws the architecture diagram: docs/architecture-light.svg and -dark.svg for the
README, and docs/manual/architecture.svg in the dashboard's palette for the manual."""

import pathlib

HERE = pathlib.Path(__file__).resolve().parent

THEMES = {
    "light": dict(bg="#ffffff", text="#1f2328", muted="#59636e", box="#f6f8fa", line="#d1d9e0",
                  group="#fbfcfd", arrow="#818b98", blue="#1f5fae", blue_soft="#e8f0fa",
                  orange="#d9770b", orange_soft="#fdf3e7", on_blue="#ffffff"),
    "dark": dict(bg="#0d1117", text="#e6edf3", muted="#9198a1", box="#151b23", line="#3d444d",
                 group="#10151c", arrow="#656c76", blue="#5598e7", blue_soft="#14243a",
                 orange="#f5a524", orange_soft="#2a1f0e", on_blue="#0d1117"),
    "manual": dict(bg="#fcfcfb", text="#0b0b0b", muted="#75736d", box="#f3f3f0", line="#dcdbd4",
                   group="#fcfcfb", arrow="#a3a19a", blue="#2a78d6", blue_soft="#e6eff9",
                   orange="#d9770b", orange_soft="#fdf3e7", on_blue="#ffffff"),
}

FONT = "'Inter Variable', Inter, -apple-system, BlinkMacSystemFont, 'Segoe UI', Helvetica, Arial, sans-serif"


def chip(x, y, w, label, c, accent=None):
    stroke = accent or c["line"]
    return (f'<rect x="{x}" y="{y}" width="{w}" height="32" rx="7" fill="{c["box"]}" stroke="{stroke}"/>'
            f'<text x="{x + 14}" y="{y + 21}" class="t">{label}</text>')


def build(c):
    s = []
    s.append(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1000 540" width="1000" height="540" '
             f'role="img" aria-label="Visionary architecture">')
    s.append(f'<style>text{{font-family:{FONT};fill:{c["text"]}}}'
             f'.t{{font-size:14px}}.h{{font-size:13px;font-weight:600;letter-spacing:.04em;fill:{c["muted"]}}}'
             f'.m{{font-size:12px;fill:{c["muted"]}}}.b{{font-size:15px;font-weight:600}}</style>')
    s.append('<defs>'
             f'<marker id="a" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="8" markerHeight="8" orient="auto-start-reverse">'
             f'<path d="M0 0L10 5L0 10z" fill="{c["arrow"]}"/></marker></defs>')
    s.append(f'<rect width="1000" height="540" rx="16" fill="{c["bg"]}"/>')

    # server SDKs
    s.append(f'<text x="40" y="44" class="h">YOUR SERVICES</text>')
    s.append(f'<rect x="40" y="56" width="300" height="78" rx="10" fill="{c["box"]}" stroke="{c["line"]}"/>')
    s.append(f'<text x="58" y="88" class="b">Server SDKs</text>')
    s.append(f'<text x="58" y="112" class="m">Go · Node · Python · Ruby · Java · .NET</text>')

    # database (cylinder)
    dx, dy, dw, dh = 700, 50, 250, 96
    s.append(f'<path d="M{dx} {dy + 14} v{dh - 28} a{dw / 2} 14 0 0 0 {dw} 0 v-{dh - 28}" '
             f'fill="{c["orange_soft"]}" stroke="{c["orange"]}" stroke-width="1.5"/>')
    s.append(f'<ellipse cx="{dx + dw / 2}" cy="{dy + 14}" rx="{dw / 2}" ry="14" fill="{c["orange_soft"]}" '
             f'stroke="{c["orange"]}" stroke-width="1.5"/>')
    s.append(f'<text x="{dx + dw / 2}" y="{dy + 56}" class="b" text-anchor="middle">Your SQL database</text>')
    s.append(f'<text x="{dx + dw / 2}" y="{dy + 78}" class="m" text-anchor="middle">PostgreSQL · MySQL · SQLite · D1</text>')

    # SDKs -> database
    s.append(f'<path d="M340 78 H694" stroke="{c["arrow"]}" stroke-width="1.6" fill="none" marker-end="url(#a)"/>')
    s.append(f'<text x="517" y="67" class="t" text-anchor="middle">straight, with the database URL</text>')

    # SDKs -> server
    s.append(f'<path d="M340 112 H490 V284" stroke="{c["arrow"]}" stroke-width="1.6" fill="none" marker-end="url(#a)"/>')
    s.append(f'<text x="504" y="150" class="t">or over HTTP</text>')
    s.append(f'<text x="504" y="170" class="m">with a visionary:// URL</text>')

    # everything else
    s.append(f'<rect x="30" y="176" width="320" height="336" rx="12" fill="{c["group"]}" stroke="{c["line"]}" stroke-dasharray="5 5"/>')
    s.append(f'<text x="48" y="204" class="h">EVERYTHING ELSE</text>')
    sources = ["Browser and mobile SDKs", "OpenTelemetry (OTLP)", "Prometheus remote_write",
               "Log shippers and syslog", "Host agent", "CI webhooks"]
    for i, label in enumerate(sources):
        s.append(chip(48, 220 + i * 46, 284, label, c))

    # server
    sx, sy, sw, sh = 450, 290, 180, 100
    s.append(f'<rect x="{sx}" y="{sy}" width="{sw}" height="{sh}" rx="12" fill="{c["blue"]}"/>')
    s.append(f'<text x="{sx + sw / 2}" y="{sy + 44}" class="b" text-anchor="middle" style="fill:{c["on_blue"]};font-size:17px">Visionary</text>')
    s.append(f'<text x="{sx + sw / 2}" y="{sy + 68}" class="t" text-anchor="middle" style="fill:{c["on_blue"]};opacity:.85">server :8090</text>')

    # sources -> server
    s.append(f'<path d="M350 340 H444" stroke="{c["arrow"]}" stroke-width="1.6" fill="none" marker-end="url(#a)"/>')
    s.append(f'<text x="398" y="328" class="t" text-anchor="middle">HTTP + key</text>')
    s.append(f'<text x="398" y="360" class="m" text-anchor="middle">no DB access</text>')

    # server <-> database
    s.append(f'<path d="M540 284 V226 H825 V152" stroke="{c["arrow"]}" stroke-width="1.6" fill="none" '
             f'marker-start="url(#a)" marker-end="url(#a)"/>')
    s.append(f'<text x="682" y="216" class="t" text-anchor="middle">reads and writes</text>')

    # outputs
    s.append(f'<rect x="690" y="260" width="280" height="252" rx="12" fill="{c["group"]}" stroke="{c["line"]}" stroke-dasharray="5 5"/>')
    s.append(f'<text x="708" y="288" class="h">WHAT YOU GET</text>')
    outputs = ["Dashboard", "Alerts: Slack, email and more", "Uptime checks", "Security detectors", "AI analyst"]
    for i, label in enumerate(outputs):
        s.append(chip(708, 302 + i * 40, 244, label, c))
    s.append(f'<path d="M630 340 H684" stroke="{c["arrow"]}" stroke-width="1.6" fill="none" marker-end="url(#a)"/>')

    s.append('</svg>')
    return "\n".join(s)


if __name__ == "__main__":
    for name, c in THEMES.items():
        target = HERE / "architecture.svg" if name == "manual" else HERE.parent / f"architecture-{name}.svg"
        target.write_text(build(c), encoding="utf-8")
