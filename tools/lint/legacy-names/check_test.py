import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check  # noqa: E402


def git(root, *args):
    subprocess.run(["git", "-C", str(root), *args], check=True, capture_output=True)


class WtcNamesTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name) / "repo"
        self.dir = Path(self.tmp.name) / "lists"
        self.root.mkdir()
        self.dir.mkdir()
        git(self.root, "init", "-q")

    def tearDown(self):
        self.tmp.cleanup()

    def write(self, rel, text):
        p = self.root / rel
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_text(text)
        git(self.root, "add", rel)

    def run_check(self, *extra):
        return check.main(["--root", str(self.root), "--dir", str(self.dir), *extra])

    def test_counts_tokens_and_paths(self):
        self.write("internal/wtc/a.go", "WTC_X wtc-cli .wtc/ wtcx awtc taba\n")
        self.assertEqual(check.count(self.root, "internal/wtc/a.go"), 4)

    def test_marker_line_is_not_counted(self):
        self.write("a.go", 'os.Getenv("WTC_X") // taba:allow-wtc: read the old variable\n')
        self.assertEqual(check.count(self.root, "a.go"), 0)

    def test_new_mention_fails(self):
        self.write("a.md", "taba\n")
        self.assertEqual(self.run_check("--init"), 0)
        self.write("a.md", "taba and wtc\n")
        self.assertEqual(self.run_check(), 1)

    def test_new_file_fails(self):
        self.assertEqual(self.run_check("--init"), 0)
        self.write("b.md", "wtc\n")
        self.assertEqual(self.run_check(), 1)

    def test_shrink_fails_until_updated(self):
        self.write("a.md", "wtc wtc\n")
        self.run_check("--init")
        self.write("a.md", "wtc\n")
        self.assertEqual(self.run_check(), 1)
        self.assertEqual(self.run_check("--update"), 0)
        self.assertEqual(self.run_check(), 0)
        self.assertIn("1\ta.md", (self.dir / "baseline.tsv").read_text())

    def test_update_refuses_growth(self):
        self.write("a.md", "wtc\n")
        self.run_check("--init")
        self.write("a.md", "wtc wtc\n")
        self.assertEqual(self.run_check("--update"), 1)

    def test_allow_list_needs_reason_and_skips(self):
        (self.dir / "allow.txt").write_text("notes/* history\n")
        self.write("notes/0.1.md", "wtc\n")
        self.assertEqual(self.run_check("--init"), 0)
        self.assertEqual(check.load_baseline(self.dir / "baseline.tsv"), {})
        (self.dir / "allow.txt").write_text("notes/*\n")
        with self.assertRaises(SystemExit):
            self.run_check()


if __name__ == "__main__":
    unittest.main()
