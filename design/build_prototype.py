#!/usr/bin/env python3
"""Rebuild design/prototype.html from design/source/*.dc.html.

Edit screens only in design/source/; this script copies each screen's
template and Component script into the prototype, so the two never drift.

The prototype keeps its own chrome and runtime (everything outside the
screen list, the SCREENS map and the COMPONENTS scripts). The screen list
comes from design/screens.json: groups of {name, label, phone}.

    python3 -I design/build_prototype.py          # rebuild
    python3 -I design/build_prototype.py --check  # exit 1 if out of date
"""
import html
import json
import re
import sys
from pathlib import Path

HERE = Path(__file__).resolve().parent
SOURCE = HERE / "source"
PROTO = HERE / "prototype.html"
MANIFEST = HERE / "screens.json"

SCRIPT_RE = re.compile(r'<script type="text/x-dc"([^>]*)>(.*?)</script>', re.S)
PROPS_RE = re.compile(r"data-props='([^']*)'")


def read_screen(name):
    src = (SOURCE / f"{name}.dc.html").read_text()
    body = src[src.index("<x-dc>") + len("<x-dc>"):src.index("</x-dc>")]
    body = body[body.index("</helmet>") + len("</helmet>"):]
    m = SCRIPT_RE.search(src)
    if m:
        pm = PROPS_RE.search(m.group(1))
        props_raw, script = (pm.group(1) if pm else None), m.group(2)
        cut = body.find("<script type=\"text/x-dc\"")
        tmpl = body[:cut] if cut >= 0 else body
    else:
        props_raw, script, tmpl = None, None, body
    # The prototype runtime reads loops and conditions from comments, so the
    # HTML parser can't move them out of tables.
    tmpl = re.sub(r"<sc-(for|if)\b([^>]*)>", lambda x: f"<!--SC{x.group(1).upper()}{x.group(2)}-->", tmpl)
    tmpl = re.sub(r"</sc-(for|if)>", lambda x: f"<!--/SC{x.group(1).upper()}-->", tmpl)
    props = {}
    if props_raw:
        for k, v in json.loads(html.unescape(props_raw)).items():
            if not k.startswith("$") and isinstance(v, dict) and "default" in v:
                props[k] = v["default"]
    # Each screen's own CSS (base, shell and screen-specific lines) is swapped
    # in on navigation, so the prototype looks the same as the source file.
    hm = re.search(r"<helmet>.*?<style>(.*?)</style>.*?</helmet>", src, re.S)
    css = hm.group(1).strip() if hm else ""
    return "\n" + tmpl, props, script, css


def build():
    manifest = json.loads(MANIFEST.read_text())
    p = PROTO.read_text()

    nav_start = p.index('<nav id="proto"')
    nav_end = p.index("</nav>", nav_start)
    total = sum(len(g["screens"]) for g in manifest)
    nav = [f'<nav id="proto" aria-label="Prototype screens">\n<div class="top"><div><b>Curator prototype</b>'
           f"<small>{total} screens · sample data</small></div></div>\n"]
    for g in manifest:
        links = "".join(f'<a href="#/{s["name"]}" data-n="{s["name"]}">{html.escape(s["label"], quote=False)}</a>' for s in g["screens"])
        nav.append(f'<div class="g"><div class="gh">{html.escape(g["group"], quote=False)}</div>{links}</div>')
    p = p[:nav_start] + "".join(nav) + p[nav_end:]

    screens, comps = {}, []
    for g in manifest:
        for s in g["screens"]:
            tmpl, props, script, css = read_screen(s["name"])
            screens[s["name"]] = {"html": tmpl, "props": props, "title": s["label"], "phone": bool(s.get("phone")), "css": css}
            if script is not None:
                comps.append(f'COMPONENTS["{s["name"]}"]=(function(DCLogic){{{script}\nreturn Component;}})(DCLogic);\n')

    a = p.index("const SCREENS = ") + len("const SCREENS = ")
    _, end = json.JSONDecoder().raw_decode(p, a)
    blob = json.dumps(screens, ensure_ascii=False).replace("</", "<\\/")
    p = p[:a] + blob + p[end:]

    c0 = p.index('COMPONENTS["', p.index("const COMPONENTS"))
    last = p.rindex('return Component;})(DCLogic);\n') + len('return Component;})(DCLogic);\n')
    p = p[:c0] + "".join(comps) + p[last:]
    return p


def main():
    out = build()
    if "--check" in sys.argv:
        if out != PROTO.read_text():
            print("design/prototype.html is out of date; run python3 -I design/build_prototype.py", file=sys.stderr)
            sys.exit(1)
        return
    PROTO.write_text(out)
    print(f"wrote {PROTO.relative_to(HERE.parent)}")


if __name__ == "__main__":
    main()
