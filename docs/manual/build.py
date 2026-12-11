"""Builds docs/Visionary-User-Manual-<version>.pdf from manual.html.

Usage: python docs/manual/build.py [version]
The version defaults to the latest git tag. Needs Microsoft Edge or Chrome and pypdf.
"""

import datetime
import html
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile

from pypdf import PdfReader

HERE = pathlib.Path(__file__).resolve().parent
DOCS = HERE.parent
ROOT = DOCS.parent

BROWSERS = [
    os.environ.get("VISIONARY_CHROME", ""),
    r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe",
    r"C:\Program Files\Google\Chrome\Application\chrome.exe",
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "google-chrome", "chromium", "chromium-browser", "microsoft-edge",
]


def browser():
    for b in BROWSERS:
        if b and (pathlib.Path(b).exists() or shutil.which(b)):
            return b
    sys.exit("no Chrome or Edge found; set VISIONARY_CHROME")


def version():
    if len(sys.argv) > 1:
        return sys.argv[1]
    out = subprocess.run(["git", "describe", "--tags", "--abbrev=0"], cwd=ROOT, capture_output=True, text=True)
    return out.stdout.strip() or "dev"


def slug(text):
    return re.sub(r"[^a-z0-9]+", "-", re.sub(r"<[^>]+>", "", text).lower()).strip("-")


def number_headings(body):
    toc, ch, sec = [], 0, 0

    def h1(m):
        nonlocal ch, sec
        ch, sec = ch + 1, 0
        title = m.group(2)
        hid = f"ch{ch}-{slug(title)}"
        toc.append((1, f"{ch}", title, hid))
        return f'<h1 id="{hid}"{m.group(1)}><span class="num">{ch}</span>{title}</h1>'

    def h2(m):
        nonlocal sec
        sec += 1
        title = m.group(2)
        hid = f"s{ch}-{sec}-{slug(title)}"
        toc.append((2, f"{ch}.{sec}", title, hid))
        return f'<h2 id="{hid}"{m.group(1)}><span class="num">{ch}.{sec}</span>{title}</h2>'

    def appendix(m):
        title = m.group(2)
        hid = f"app-{slug(title)}"
        toc.append((1, "", title, hid))
        return f'<h1 id="{hid}" class="appendix"{m.group(1)}>{title}</h1>'

    out = []
    for part in re.split(r"(<h1 class=\"appendix\"[^>]*>.*?</h1>|<h[12][^>]*>.*?</h[12]>)", body, flags=re.S):
        if part.startswith('<h1 class="appendix"'):
            part = re.sub(r'<h1 class="appendix"([^>]*)>(.*?)</h1>', appendix, part, flags=re.S)
        elif part.startswith("<h1"):
            part = re.sub(r"<h1([^>]*)>(.*?)</h1>", h1, part, flags=re.S)
        elif part.startswith("<h2"):
            part = re.sub(r"<h2([^>]*)>(.*?)</h2>", h2, part, flags=re.S)
        out.append(part)
    return "".join(out), toc


def toc_html(toc, pages):
    rows = []
    for level, num, title, hid in toc:
        page = pages.get(hid, "")
        cls = "toc1" if level == 1 else "toc2"
        rows.append(f'<a class="{cls}" href="#{hid}"><span class="tn">{num}</span>'
                    f'<span class="tt">{title}</span><span class="dots"></span><span class="tp">{page}</span></a>')
    return "\n".join(rows)


def render(src_html, pdf_path, chrome):
    with tempfile.TemporaryDirectory() as tmp:
        page = HERE / "_render.html"
        page.write_text(src_html, encoding="utf-8")
        try:
            subprocess.run([chrome, "--headless=new", "--disable-gpu", "--no-pdf-header-footer",
                            f"--user-data-dir={tmp}", f"--print-to-pdf={pdf_path}", page.as_uri()],
                           check=True, capture_output=True, timeout=180)
        finally:
            page.unlink(missing_ok=True)


def heading_pages(pdf_path, toc):
    squash = lambda t: re.sub(r"\s+", "", html.unescape(re.sub(r"<[^>]+>", "", t))).lower()
    texts = [squash(p.extract_text() or "") for p in PdfReader(str(pdf_path)).pages]
    pages, at = {}, 2
    for level, num, title, hid in toc:
        prefix = ("chapter" + num) if level == 1 and num else ("appendix" if not num else num)
        want = squash(prefix + title)
        for i in range(at, len(texts)):
            if want in texts[i]:
                pages[hid] = i + 1
                at = i
                break
    return pages


def main():
    subprocess.run([sys.executable, str(HERE / "diagram.py")], check=True)
    ver = version()
    chrome = browser()
    today = datetime.date.today().strftime("%d %B %Y").lstrip("0")
    template = (HERE / "manual.html").read_text(encoding="utf-8")
    body_start = template.index("<!--BODY-->")
    body_end = template.index("<!--/BODY-->")
    body, toc = number_headings(template[body_start:body_end])
    base = template[:body_start] + body + template[body_end:]
    base = base.replace("{{VERSION}}", html.escape(ver)).replace("{{DATE}}", today)

    out = DOCS / f"Visionary-User-Manual-{ver}.pdf"
    first = toc_html(toc, {hid: "000" for _, _, _, hid in toc})
    render(base.replace("<!--TOC-->", first), out, chrome)

    pages = heading_pages(out, toc)
    if len(pages) < len(toc):
        print(f"warning: found pages for {len(pages)} of {len(toc)} headings")
    render(base.replace("<!--TOC-->", toc_html(toc, pages)), out, chrome)
    print(f"{out} ({len(PdfReader(str(out)).pages)} pages)")


if __name__ == "__main__":
    main()
