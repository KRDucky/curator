"""Tests for design/shell.py.

    python3 -I -m unittest discover -s design -p 'test_*.py'
"""
import importlib.util
import unittest
from pathlib import Path

_spec = importlib.util.spec_from_file_location("shell", Path(__file__).resolve().parent / "shell.py")
shell = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(shell)


def style_lines(helmet):
    body = helmet.split("<style>\n", 1)[1].split("\n</style>", 1)[0]
    return body.splitlines()


class HelmetTest(unittest.TestCase):
    def test_keeps_screen_rules_that_look_like_shell_rules(self):
        own = [".sb-note{color:#ADA69B}", ".sbar{display:flex}", "body.modal{overflow:hidden}",
               "a{color:inherit}.x{y:z}", "h1,h2{margin:0}"]
        old = "\n<style>\n" + shell.BASE_CSS + "\n" + shell.SHELL_CSS + "\n" + "\n".join(own) + "\n</style>\n"
        lines = style_lines(shell.helmet(old, desktop=True))
        for rule in own:
            self.assertIn(rule, lines)

    def test_replaces_shell_lines_without_duplicating_them(self):
        old = "\n" + shell.FONTS + "\n<style>\n" + shell.BASE_CSS + "\n" + shell.SHELL_CSS + "\n.x{y:z}\n</style>\n"
        out = shell.helmet(old, desktop=True)
        self.assertEqual(out, shell.helmet(out[len("<helmet>"):-len("</helmet>")], desktop=True))
        self.assertEqual(style_lines(out).count(".x{y:z}"), 1)
        self.assertEqual(out.count(shell.SHELL_CSS), 1)

    def test_drops_pre_rework_shell_lines(self):
        old = "\n" + "\n".join(shell.LEGACY_LINES) + "\n<style>\n.x{y:z}\n</style>\n"
        lines = style_lines(shell.helmet(old, desktop=False))
        current = set(shell.BASE_CSS.splitlines())
        for legacy in shell.LEGACY_LINES:
            if legacy not in current:
                self.assertNotIn(legacy, lines)
        self.assertIn(".x{y:z}", lines)

    def test_non_desktop_screens_lose_the_sidebar_css(self):
        old = "\n<style>\n" + shell.BASE_CSS + "\n" + shell.SHELL_CSS + "\n</style>\n"
        out = shell.helmet(old, desktop=False)
        self.assertNotIn(".sb{position:sticky", out)


if __name__ == "__main__":
    unittest.main()
