#!/usr/bin/env python3
"""Rebuild design/prototype.html from design/source/*.dc.html.

Edit screens only in design/source/; this script copies each screen's
template and Component script into the prototype, so the two never drift.

The prototype keeps its own chrome and runtime (everything outside the
screen list, the SCREENS map and the COMPONENTS scripts). The screen list
comes from design/screens.json, a JSON list whose entries are either
  - a screen: {"name": "Pipeline", "label": "Pipeline", "phone": false}
    ("label" defaults to the name, "phone" to false), or
  - a group: {"group": "Shelf", "screens": [screen, ...]}.
Consecutive screens outside a group are listed together with no heading.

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


# An <sc-for>/<sc-if> opening tag. Quoted attribute values may contain '>'
# (value="{{a > b}}"), so the tag ends at the first '>' outside quotes.
SC_OPEN_RE = re.compile(r"""<sc-(for|if)\b((?:"[^"]*"|'[^']*'|[^"'>])*)>""")
SC_CLOSE_RE = re.compile(r"</sc-(for|if)>")


def to_comments(tmpl, name="?"):
    """Turn loops and conditions into the comments the prototype runtime reads,
    so the HTML parser can't move them out of tables."""
    def opening(m):
        attrs = m.group(2)
        if "--" in attrs:
            raise ValueError(f"{name}: <sc-{m.group(1)}> attributes can't contain '--' (it would end the comment): {attrs.strip()}")
        return f"<!--SC{m.group(1).upper()}{attrs}-->"
    tmpl = SC_OPEN_RE.sub(opening, tmpl)
    return SC_CLOSE_RE.sub(lambda m: f"<!--/SC{m.group(1).upper()}-->", tmpl)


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
    tmpl = to_comments(tmpl, name)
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


def load_manifest(data):
    """Return [(heading or None, [screen, ...]), ...] for the manifest's
    documented forms; raise ValueError naming the bad entry otherwise."""
    if not isinstance(data, list):
        raise ValueError("screens.json must be a list of screens and groups")

    def screen(s, where):
        if not isinstance(s, dict) or not isinstance(s.get("name"), str) or not s["name"]:
            raise ValueError(f"screens.json {where}: a screen needs a \"name\": {s!r}")
        return {"name": s["name"], "label": s.get("label") or s["name"], "phone": bool(s.get("phone"))}

    groups, seen, loose = [], set(), None  # loose: the open run of ungrouped screens
    for i, e in enumerate(data):
        where = f"entry {i + 1}"
        if isinstance(e, dict) and "screens" in e:
            if not isinstance(e["screens"], list):
                raise ValueError(f"screens.json {where}: \"screens\" must be a list")
            groups.append((e.get("group"), [screen(s, f"{where}, screen {j + 1}") for j, s in enumerate(e["screens"])]))
            loose = None
        else:
            if loose is None:
                loose = []
                groups.append((None, loose))
            loose.append(screen(e, where))
    for _, items in groups:
        for it in items:
            if it["name"] in seen:
                raise ValueError(f"screens.json lists {it['name']} twice")
            seen.add(it["name"])
    return groups


def build():
    manifest = load_manifest(json.loads(MANIFEST.read_text()))
    p = PROTO.read_text()

    nav_start = p.index('<nav id="proto"')
    nav_end = p.index("</nav>", nav_start)
    total = sum(len(items) for _, items in manifest)
    nav = [f'<nav id="proto" aria-label="Prototype screens">\n<div class="top"><div><b>Curator prototype</b>'
           f"<small>{total} screens · sample data</small></div></div>\n"]
    for heading, items in manifest:
        links = "".join(f'<a href="#/{s["name"]}" data-n="{s["name"]}">{html.escape(s["label"], quote=False)}</a>' for s in items)
        head = f'<div class="gh">{html.escape(heading, quote=False)}</div>' if heading else ""
        nav.append(f'<div class="g">{head}{links}</div>')
    p = p[:nav_start] + "".join(nav) + p[nav_end:]

    screens, comps = {}, []
    for _, items in manifest:
        for s in items:
            tmpl, props, script, css = read_screen(s["name"])
            screens[s["name"]] = {"html": tmpl, "props": props, "title": s["label"], "phone": s["phone"], "css": css}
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
