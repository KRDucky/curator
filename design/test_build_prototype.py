"""Tests for design/build_prototype.py.

    python3 -I -m unittest discover -s design -p 'test_*.py'
"""
import importlib.util
import json
import tempfile
import unittest
from pathlib import Path

_spec = importlib.util.spec_from_file_location("build_prototype", Path(__file__).resolve().parent / "build_prototype.py")
bp = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(bp)

SCREEN = """<x-dc><helmet><style>
.x{y:z}
</style></helmet>
<sc-if value="{{count > 0}}"><p>Has items</p></sc-if>
<sc-for list="{{rows}}" as='r' data-note="a>b"><span>{{r.name}}</span></sc-for>
</x-dc>
"""


class ToCommentsTest(unittest.TestCase):
    def test_gt_inside_quoted_attribute_stays_in_the_comment(self):
        out = bp.to_comments('<sc-if value="{{count > 0}}"><p>x</p></sc-if>')
        self.assertEqual(out, '<!--SCIF value="{{count > 0}}"--><p>x</p><!--/SCIF-->')

    def test_single_quoted_attribute_with_gt(self):
        out = bp.to_comments("<sc-for list=\"{{rows}}\" as='a>b'><i></i></sc-for>")
        self.assertEqual(out, "<!--SCFOR list=\"{{rows}}\" as='a>b'--><i></i><!--/SCFOR-->")

    def test_plain_tags_unchanged_behaviour(self):
        out = bp.to_comments('<sc-for list="{{rows}}" as="r"><b>{{r}}</b></sc-for>')
        self.assertEqual(out, '<!--SCFOR list="{{rows}}" as="r"--><b>{{r}}</b><!--/SCFOR-->')

    def test_double_dash_in_attribute_is_refused(self):
        with self.assertRaises(ValueError):
            bp.to_comments('<sc-if value="{{a--}}"></sc-if>')


class ReadScreenTest(unittest.TestCase):
    def test_template_with_gt_in_attributes_is_not_corrupted(self):
        with tempfile.TemporaryDirectory() as d:
            Path(d, "T.dc.html").write_text(SCREEN)
            saved = bp.SOURCE
            bp.SOURCE = Path(d)
            try:
                tmpl = bp.read_screen("T")[0]
            finally:
                bp.SOURCE = saved
        self.assertIn('<!--SCIF value="{{count > 0}}"--><p>Has items</p><!--/SCIF-->', tmpl)
        self.assertIn('<!--SCFOR list="{{rows}}" as=\'r\' data-note="a>b"--><span>{{r.name}}</span><!--/SCFOR-->', tmpl)
        self.assertNotIn("<sc-", tmpl)


MINI_PROTO = """<nav id="proto"></nav>
<script>
const SCREENS = {};
const COMPONENTS = {};
COMPONENTS["Old"]=(function(DCLogic){class Component {}
return Component;})(DCLogic);
</script>
"""

MINI_SCREEN = """<x-dc><helmet><style>
.x{y:z}
</style></helmet><p>{{msg}}</p>
<script type="text/x-dc" data-dc-script data-props='{"msg":{"default":"hi"}}'>class Component extends DCLogic {}</script>
</x-dc>
"""


class ManifestTest(unittest.TestCase):
    def build_with(self, manifest):
        with tempfile.TemporaryDirectory() as d:
            d = Path(d)
            for n in ("A", "B", "C"):
                (d / f"{n}.dc.html").write_text(MINI_SCREEN)
            (d / "prototype.html").write_text(MINI_PROTO)
            (d / "screens.json").write_text(json.dumps(manifest))
            saved = bp.SOURCE, bp.PROTO, bp.MANIFEST
            bp.SOURCE, bp.PROTO, bp.MANIFEST = d, d / "prototype.html", d / "screens.json"
            try:
                return bp.build()
            finally:
                bp.SOURCE, bp.PROTO, bp.MANIFEST = saved

    def screens(self, out):
        a = out.index("const SCREENS = ") + len("const SCREENS = ")
        return json.JSONDecoder().raw_decode(out, a)[0]

    def test_documented_flat_entries_build(self):
        out = self.build_with([{"name": "A", "label": "Screen A"}, {"name": "B", "label": "Phone B", "phone": True}])
        sc = self.screens(out)
        self.assertEqual(sorted(sc), ["A", "B"])
        self.assertEqual(sc["A"]["title"], "Screen A")
        self.assertTrue(sc["B"]["phone"])
        self.assertFalse(sc["A"]["phone"])
        self.assertIn('<div class="g"><a href="#/A" data-n="A">Screen A</a><a href="#/B" data-n="B">Phone B</a></div>', out)
        self.assertIn("2 screens", out)

    def test_groups_and_flat_entries_mix(self):
        out = self.build_with([{"group": "Shelf", "screens": [{"name": "A", "label": "A"}]}, {"name": "B"}, {"name": "C"}])
        self.assertIn('<div class="g"><div class="gh">Shelf</div><a href="#/A" data-n="A">A</a></div>', out)
        self.assertIn('<div class="g"><a href="#/B" data-n="B">B</a><a href="#/C" data-n="C">C</a></div>', out)
        self.assertEqual(sorted(self.screens(out)), ["A", "B", "C"])

    def test_bad_entries_name_the_problem(self):
        with self.assertRaisesRegex(ValueError, "entry 2"):
            bp.load_manifest([{"name": "A"}, {"label": "no name"}])
        with self.assertRaisesRegex(ValueError, "A twice"):
            bp.load_manifest([{"name": "A"}, {"group": "G", "screens": [{"name": "A"}]}])

    def test_real_manifest_loads(self):
        groups = bp.load_manifest(json.loads(bp.MANIFEST.read_text()))
        self.assertTrue(all(heading for heading, _ in groups))


if __name__ == "__main__":
    unittest.main()
