#!/usr/bin/env python3
"""Stamp the shared app shell into every screen in design/source/.

The sidebar, the phone bottom tabs and the base CSS are defined once, here,
and written into each file, so the shell can't drift between screens
(DESIGN.md, "UI rules"). Each desktop screen names its active sidebar item
in ACTIVE below. Screen-specific CSS lines in a helmet are kept.

    python3 -I design/shell.py           # rewrite the shell in every screen
    python3 -I design/shell.py --check   # exit 1 if any screen differs
"""
import re
import sys
from pathlib import Path

SOURCE = Path(__file__).resolve().parent / "source"

FONTS = ('<link rel="preconnect" href="https://fonts.googleapis.com">\n'
         '<link href="https://fonts.googleapis.com/css2?family=Fraunces:opsz,wght@9..144,650'
         '&amp;family=Inter:wght@400;500;600&amp;family=JetBrains+Mono:wght@400&amp;display=swap" rel="stylesheet">')

# Base CSS for every screen. Links use the accent tint (teal is only for
# Active status); the focus ring passes 3:1 on every surface.
BASE_CSS = """body{margin:0;background:#16130E}
a{color:#D69974;text-decoration:none}a:hover,a:focus-visible{text-decoration:underline;text-underline-offset:2px}
button,a,input,select,textarea{transition:background-color .12s,border-color .12s,color .12s}
button{cursor:pointer}
input:focus-visible,select:focus-visible,textarea:focus-visible,button:focus-visible,a:focus-visible,[tabindex]:focus-visible{outline:2px solid #D69974;outline-offset:2px}
.fw:focus-within{outline:2px solid #D69974;outline-offset:2px}
h1,h2{font-family:'Fraunces',Georgia,serif;font-optical-sizing:auto}h1{letter-spacing:-0.015em!important}"""

SHELL_CSS = """.sb a:hover,.sb button:hover{background:#1F1B15;color:#EEEAE3;text-decoration:none}
.sb{position:sticky;top:0;align-self:flex-start;height:100vh;overflow-y:auto}.bt{display:none}@media (max-width:1023px){.sb{flex:0 0 64px!important;max-width:64px!important;padding:16px 8px!important;gap:16px!important}.sb a,.sb button{justify-content:center!important;padding:0!important;gap:0!important;position:relative}.sb a>span:not(:first-child),.sb button>span:not(:first-child),.sb>div>span{position:absolute!important;width:1px!important;height:1px!important;overflow:hidden!important;clip:rect(0 0 0 0)!important;white-space:nowrap!important}.sb a>span[data-dot]{position:absolute!important;top:8px;right:12px;width:7px!important;height:7px!important;clip:auto!important}}@media (max-width:639px){.sb{display:none!important}.bt{display:grid!important;flex:1 1 100%;position:sticky;bottom:0;align-self:flex-end;z-index:5}}"""

# Helmet lines this script owns, matched exactly: everything it writes now,
# plus the shared lines of the helmets it replaced (before 2026-12-15). Any
# other line is screen-specific and kept, even if it starts like a shell rule
# (a screen's own ".sb-note{...}" or ".sbar{...}" survives).
LEGACY_LINES = (
    '<link rel="preconnect" href="https://fonts.googleapis.com">',
    '<link href="https://fonts.googleapis.com/css2?family=Fraunces:opsz,wght@9..144,500;9..144,600;9..144,650&amp;family=Inter:wght@400;500;600;650;700&amp;family=JetBrains+Mono:wght@400;500&amp;display=swap" rel="stylesheet">',
    'body{margin:0;background:#16130E}',
    'a{color:#94C6B2;text-decoration:none}a:hover{color:#C6E0D5}',
    'button,a,input,select,textarea{transition:background-color .12s,border-color .12s,color .12s}',
    'button{cursor:pointer}',
    '.sb a:hover{background:#1F1B15;color:#EEEAE3}',
    'input:focus-visible,select:focus-visible,textarea:focus-visible,button:focus-visible,a:focus-visible{outline:2px solid rgba(196,118,69,.55);outline-offset:1px}',
    '.sb{position:sticky;top:0;align-self:flex-start;height:100vh;overflow-y:auto}.bt{display:none}@media (max-width:1023px){.sb{flex:0 0 64px!important;max-width:64px!important;padding:16px 8px!important;gap:16px!important}.sb a,.sb button{justify-content:center!important;padding:0!important;gap:0!important;position:relative}.sb a>span:not(:first-child),.sb button>span,.sb>div>span,.sb>div>div>span:not(:first-child){position:absolute!important;width:1px!important;height:1px!important;overflow:hidden!important;clip:rect(0 0 0 0)!important;white-space:nowrap!important}.sb a>span[aria-label]{position:absolute!important;top:8px;right:12px;width:7px!important;height:7px!important;clip:auto!important}.sb>div>div{justify-content:center;padding:10px 0 0!important}}@media (max-width:639px){.sb{display:none!important}.bt{display:grid!important;flex:1 1 100%;position:sticky;bottom:0;align-self:flex-end;z-index:5}}',
    "h1,h2{font-family:'Fraunces',Georgia,serif;font-optical-sizing:auto}h1{letter-spacing:-0.015em!important}",
)


def owned_lines():
    return set((FONTS + "\n" + BASE_CSS + "\n" + SHELL_CSS).splitlines()) | set(LEGACY_LINES)


ICON = {
    "tv": '<rect x="3" y="5" width="18" height="12" rx="2"></rect><path d="M8 21h8M12 17v4"></path>',
    "anime": '<path d="M12 3l2.4 5.6L20 11l-5.6 2.4L12 19l-2.4-5.6L4 11l5.6-2.4z"></path>',
    "movies": '<rect x="3" y="4" width="18" height="16" rx="2"></rect><path d="M7 4v16M17 4v16M3 9h4M3 15h4M17 9h4M17 15h4"></path>',
    "animemovies": '<path d="M4 10h16v9a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1z"></path><path d="M4 10l1.5-5h14L18 10M9 5l-1 5M14 5l-1 5"></path>',
    "collections": '<path d="M12 3l9 5-9 5-9-5z"></path><path d="M3 13l9 5 9-5"></path>',
    "upcoming": '<rect x="4" y="5" width="16" height="15" rx="2"></rect><path d="M4 10h16M9 3v4M15 3v4"></path>',
    "add": '<circle cx="12" cy="12" r="9"></circle><path d="M12 8v8M8 12h8"></path>',
    "xdcc": '<path d="M4 9h16M4 15h16M10 3L8 21M16 3l-2 18"></path>',
    "test": '<path d="M9 3h6M10 3v6L5 19a1 1 0 0 0 .9 1.5h12.2A1 1 0 0 0 19 19l-5-10V3"></path><path d="M7.5 14h9"></path>',
    "pipeline": '<path d="M4 7h11M4 12h16M4 17h7"></path><path d="M15 4l3 3-3 3"></path>',
    "unmatched": '<path d="M4 13l3-8h10l3 8v6H4z"></path><path d="M4 13h5l1 2h4l1-2h5"></path>',
    "log": '<circle cx="12" cy="12" r="9"></circle><path d="M12 7v5l3 2"></path>',
    "settings": '<path d="M4 7h9M17 7h3M4 17h3M11 17h9"></path><circle cx="15" cy="7" r="2"></circle><circle cx="9" cy="17" r="2"></circle>',
    "system": '<path d="M3 12h4l3-8 4 16 3-8h4"></path>',
    "more": '<path d="M5 12h.01M12 12h.01M19 12h.01"></path>',
}

# (section, [(key, label, href, icon, count)]). Counts are sample data.
NAV = [
    ("SHELF", [("tv", "TV", "Library.dc.html", "tv", "412"),
               ("anime", "Anime", "Library.dc.html", "anime", "186"),
               ("movies", "Movies", "Library.dc.html", "movies", "1,204"),
               ("animemovies", "Anime Movies", "Library.dc.html", "animemovies", "97"),
               ("collections", "Collections", "Collections.dc.html", "collections", "64"),
               ("upcoming", "Upcoming", "Upcoming.dc.html", "upcoming", "")]),
    ("FIND", [("add", "Add title", "AddTitle.dc.html", "add", ""),
              ("xdcc", "XDCC", "Xdcc.dc.html", "xdcc", ""),
              ("test", "Test a release", "TestRelease.dc.html", "test", "")]),
    ("PIPELINE", [("pipeline", "Pipeline", "Pipeline.dc.html", "pipeline", "NEEDS:3"),
                  ("unmatched", "Unmatched files", "Unmatched.dc.html", "unmatched", "2"),
                  ("log", "Log", "Log.dc.html", "log", "")]),
]

# Active sidebar item per desktop screen. Screens not listed have no sidebar.
ACTIVE = {
    "Library": "anime", "Main": "anime", "TitleDecisions": "anime", "EditSelected": "anime", "ChangeSource": "anime",
    "ChooseRelease": "anime", "Nav": "anime", "States": "anime", "Dialogs": "anime",
    "Movie": "movies", "Film": "animemovies", "Collections": "collections", "Collection": "collections",
    "Upcoming": "upcoming", "AddTitle": "add", "Xdcc": "xdcc", "TestRelease": "test",
    "Pipeline": "pipeline", "Unmatched": "unmatched", "Log": "log",
    "System": "system", "Migrate": "system",
    **{n: "settings" for n in ("Settings", "General", "Files", "Naming", "Categories", "Profiles", "Trash", "CfGuide",
                               "Providers", "Indexers", "Clients", "Irc", "Lists", "ListAdd", "Processing",
                               "Connections", "Api", "Security", "RemoteAccess", "Users", "Tags")},
}

ITEM = 'display: flex; align-items: center; gap: 10px; min-height: 34px; padding: 0 10px; border-radius: 8px; font-size: 13px; '


def svg(icon, active, size=16):
    stroke = "#C47645" if active else "#948C7D"
    return (f'<svg width="{size}" height="{size}" viewBox="0 0 24 24" fill="none" stroke="{stroke}" stroke-width="1.8" '
            f'stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">{ICON[icon]}</svg>')


def item(key, label, href, icon, count, active):
    on = key == active
    style = ITEM + ("background: #28231B; color: #EEEAE3; font-weight: 600" if on else "color: #DAD1C1")
    cur = ' aria-current="page"' if on else ""
    tail = ""
    if count.startswith("NEEDS:"):
        n = count[6:]
        tail = (f'<span data-dot aria-label="{n} need you" style="font-size: 11px; font-weight: 600; padding: 1px 7px; '
                f'border-radius: 999px; background: #2B2816; color: #D8C97E; font-variant-numeric: tabular-nums">{n}</span>')
    elif count:
        tail = f'<span style="font-size: 12px; color: #978E7F; font-weight: 400; font-variant-numeric: tabular-nums">{count}</span>'
    return f'<a href="{href}"{cur} style="{style}">{svg(icon, on)}<span style="flex: 1">{label}</span>{tail}</a>'


def sidebar(active):
    out = ['<nav class="sb" aria-label="Main" style="flex: 0 0 232px; max-width: 232px; background: #100E0B; '
           'border-right: 1px solid #27221A; padding: 16px 12px; display: flex; flex-direction: column; gap: 20px; box-sizing: border-box">',
           '<a href="Library.dc.html" aria-label="Curator, go to the shelf" style="display: flex; align-items: center; gap: 10px; padding: 2px 6px; color: #EEEAE3; text-decoration: none">'
           '<span style="width: 28px; height: 28px; border-radius: 8px; background: #C47645; display: flex; align-items: center; justify-content: center">'
           '<svg width="18" height="18" viewBox="0 0 24 24" fill="none" aria-hidden="true"><path d="M16.5 7.2a6.6 6.6 0 1 0 0 9.6" stroke="#1A1206" stroke-width="2.6" stroke-linecap="round"></path>'
           '<circle cx="16.9" cy="12" r="1.8" fill="#1A1206"></circle></svg></span>'
           '<span style="font-family: \'Fraunces\', Georgia, serif; font-weight: 650; font-size: 18px; letter-spacing: -0.01em">Curator</span></a>',
           '<a href="Nav.dc.html" aria-keyshortcuts="Control+K Meta+K" style="display: flex; align-items: center; gap: 8px; height: 36px; padding: 0 10px; '
           'border-radius: 8px; border: 1px solid #2C271E; background: #1C1812; color: #ADA69B; font-size: 13px; text-decoration: none">'
           '<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="11" cy="11" r="7"></circle><path d="m20 20-3.5-3.5"></path></svg>'
           '<span style="flex: 1">Find anything</span><span style="font-family: \'JetBrains Mono\', monospace; font-size: 11px; padding: 1px 5px; '
           'border-radius: 4px; border: 1px solid #3D3528; color: #ADA69B">Ctrl K</span></a>']
    for section, items in NAV:
        out.append('<div style="display: flex; flex-direction: column; gap: 1px"><span style="font-size: 11px; font-weight: 600; '
                   f'letter-spacing: 0.08em; color: #948C7D; padding: 0 10px 6px">{section}</span>'
                   + "".join(item(*i, active) for i in items) + "</div>")
    out.append('<div style="margin-top: auto; display: flex; flex-direction: column; gap: 1px; padding-top: 12px; border-top: 1px solid #27221A">'
               + item("settings", "Settings", "Settings.dc.html", "settings", "", active)
               + item("system", "System", "System.dc.html", "system", "", active).replace(
                   "</span></a>", '</span><span data-dot aria-label="2 warnings" style="width: 7px; height: 7px; border-radius: 50%; background: #D8C97E"></span></a>', 1)
               + '<button type="button" aria-haspopup="menu" aria-label="Account: Owner, Admin. Open menu" style="display: flex; align-items: center; gap: 10px; '
               'margin-top: 8px; min-height: 44px; padding: 0 10px; border-radius: 8px; border: 0; background: transparent; color: #EEEAE3; font: inherit; text-align: left">'
               '<span style="width: 28px; height: 28px; flex: none; border-radius: 50%; background: #251B15; color: #F1D3BE; display: flex; align-items: center; '
               'justify-content: center; font-size: 12px; font-weight: 600">O</span><span style="flex: 1; display: flex; flex-direction: column">'
               '<span style="font-size: 13px; font-weight: 600">Owner</span><span style="font-size: 11px; color: #978E7F">Admin · via Tailscale</span></span>'
               '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="#978E7F" stroke-width="2" aria-hidden="true"><path d="m7 15 5 5 5-5M7 9l5-5 5 5"></path></svg></button>'
               "</div>")
    out.append("</nav>")
    return "\n".join(out)


TABS = [("shelf", "Shelf", "Library.dc.html", '<path d="M4 5h16v14H4zM9 5v14"></path>'),
        ("add", "Add", "AddTitle.dc.html", '<circle cx="12" cy="12" r="9"></circle><path d="M12 8v8M8 12h8"></path>'),
        ("pipeline", "Pipeline", "Pipeline.dc.html", ICON["pipeline"]),
        ("upcoming", "Upcoming", "Upcoming.dc.html", ICON["upcoming"]),
        ("more", "More", "PhoneMore.dc.html", ICON["more"])]
TAB_FOR = {"anime": "shelf", "tv": "shelf", "movies": "shelf", "animemovies": "shelf", "collections": "shelf",
           "add": "add", "pipeline": "pipeline", "unmatched": "pipeline", "log": "pipeline", "upcoming": "upcoming"}


def bottom_tabs(active):
    cur_tab = TAB_FOR.get(active, "more")
    links = []
    for key, label, href, icon in TABS:
        on = key == cur_tab
        links.append(f'<a href="{href}"{" aria-current=\"page\"" if on else ""} style="display: flex; flex-direction: column; align-items: center; gap: 3px; '
                     f'min-height: 48px; justify-content: center; font-size: 11px; text-decoration: none; color: {"#F1D3BE" if on else "#ADA69B"}; '
                     f'font-weight: {600 if on else 400}"><svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" '
                     f'stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">{icon}</svg>{label}</a>')
    return ('<nav class="bt" aria-label="Main (narrow screens)" style="grid-template-columns: repeat(5, minmax(0, 1fr)); '
            'border-top: 1px solid #2C271E; background: #1C1812; padding: 6px 4px 10px">' + "".join(links) + "</nav>")


def helmet(old, desktop):
    owned = owned_lines()
    keep = [l for l in old.strip().splitlines() if l.strip() and l not in owned
            and l.strip() not in ("<style>", "</style>")]
    css = BASE_CSS + ("\n" + SHELL_CSS if desktop else "")
    extra = ("\n" + "\n".join(keep)) if keep else ""
    return f"<helmet>\n{FONTS}\n<style>\n{css}{extra}\n</style>\n</helmet>"


def stamp(path):
    name = path.name.removesuffix(".dc.html")
    s = path.read_text()
    desktop = name in ACTIVE
    m = re.search(r"<helmet>(.*?)</helmet>", s, re.S)
    s = s[:m.start()] + helmet(m.group(1), desktop) + s[m.end():]
    if desktop:
        active = ACTIVE[name]
        for cls, block in (("sb", sidebar(active)), ("bt", bottom_tabs(active))):
            a = s.find(f'<nav class="{cls}"')
            if a < 0:
                raise SystemExit(f"{path.name}: no <nav class=\"{cls}\"> to replace")
            b = s.index("</nav>", a) + len("</nav>")
            s = s[:a] + block + s[b:]
    return s


def main():
    check = "--check" in sys.argv
    bad = []
    for path in sorted(SOURCE.glob("*.dc.html")):
        out = stamp(path)
        if out != path.read_text():
            if check:
                bad.append(path.name)
            else:
                path.write_text(out)
    if check and bad:
        print("shell differs in: " + ", ".join(bad) + "; run python3 -I design/shell.py", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
