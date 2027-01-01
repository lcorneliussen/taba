import importlib.util
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest import mock

SCRIPT = Path(__file__).with_name("internal_tooling.py")
ALLOWLIST = "tools/ci/internal-tooling-paths.txt"
POLICY = Path(__file__).with_name("internal-tooling-paths.txt").read_text()
LABEL = "internal-tooling"
REPO = "example/widget"
FAKE_GH = """#!{python}
import json, os, sys
state = json.load(open(os.environ["FIXTURE_FORGE"]))
args = dict(a.split("=", 1) for a in sys.argv[1:] if "=" in a)
assert sys.argv[1:3] == ["api", "graphql"] and args["query"].startswith("query(")
kind = "pulls" if "pullRequest(number" in args["query"] else "items"
if state.get("fail") == kind or args["number"] not in state[kind]:
    sys.exit("synthetic failure")
if "raw" in state:
    sys.exit(print(state["raw"]))
value = state[kind][args["number"]]
name = "pullRequest" if kind == "pulls" else "issueOrPullRequest"
print(json.dumps({{"data": {{"repository": {{"nameWithOwner": "example/widget", name: value}}}}}}))
"""


def connection(nodes, more=False):
    return {"pageInfo": {"hasNextPage": more}, "nodes": nodes}


def labels(*names, more=False):
    return connection([{"name": name} for name in names], more)


def issue(*names, more=False):
    return {"__typename": "Issue", "labels": labels(*names, more=more)}


def link(number, text=None, repo=REPO):
    url = f"https://github.com/{repo}/issues/{number}"
    return f'<a class="issue-link js-issue-link" data-url="{url}" href="{url}">{text or f"#{number}"}</a>'


def pull(*names, title="Synthetic change", body="", closes=(), base="main", more_labels=False, more_closes=False):
    return {"title": title, "bodyHTML": body, "baseRefName": base, "labels": labels(*names, more=more_labels),
            "closingIssuesReferences": connection(
                [{"number": number, "repository": {"nameWithOwner": repo}} for number, repo in closes], more_closes)}


class InternalToolingTest(unittest.TestCase):
    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.tmp)
        self.repo = self.tmp / "repo"
        self.repo.mkdir()
        gh = self.tmp / "bin" / "gh"
        gh.parent.mkdir()
        gh.write_text(FAKE_GH.format(python=sys.executable))
        gh.chmod(0o755)
        self.env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
        self.env.update(PATH=f"{gh.parent}{os.pathsep}{os.environ['PATH']}", FIXTURE_FORGE=str(self.tmp / "forge.json"),
                        GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1",
                        GIT_AUTHOR_NAME="Fixture", GIT_AUTHOR_EMAIL="fixture@example.invalid",
                        GIT_COMMITTER_NAME="Fixture", GIT_COMMITTER_EMAIL="fixture@example.invalid")
        self.git("init", "-q", "-b", "main")
        self.write({ALLOWLIST: POLICY, "cmd/widget/main.go": "package main\n" * 20, "tools/old.py": "print('old')\n" * 20,
                    "docs/development.md": "fixture\n", "README.md": "fixture\n"})
        self.commit()
        self.publish("main")
        self.git("switch", "-q", "-c", "work")
        self.forge()

    def git(self, *args):
        return subprocess.run(["git", *args], cwd=self.repo, env=self.env, check=True,
                              capture_output=True, text=True).stdout.strip()

    def write(self, files):
        for name, content in files.items():
            path = self.repo / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content)

    def commit(self):
        self.git("add", "-A")
        self.git("commit", "-q", "-m", "fixture")

    def publish(self, branch):
        self.git("update-ref", f"refs/remotes/origin/{branch}", "HEAD")

    def change(self, *names):
        self.write({name: "changed\n" for name in names})
        self.commit()

    def forge(self, number=7, pr=None, items=None, **extra):
        pulls = {str(number): pr} if pr else {}
        state = dict(pulls=pulls, items={str(key): value for key, value in (items or {}).items()}, **extra)
        Path(self.env["FIXTURE_FORGE"]).write_text(json.dumps(state))

    def check(self, *args, cwd=None):
        result = subprocess.run([sys.executable, "-I", "-B", str(SCRIPT), *args], cwd=cwd or self.repo,
                                env=self.env, capture_output=True, text=True)
        self.assertEqual(result.stderr, "")
        return result.returncode, result.stdout

    def assertUnverifiable(self, reason, *args, **kwargs):
        code, output = self.check(*args, **kwargs)
        self.assertEqual(code, 2, output)
        self.assertIn("error: cannot verify: ", output)
        self.assertIn(reason, output)

    def test_tooling_only_with_label_passes(self):
        self.change("tools/new.py", ".githooks/pre-push", ".github/workflows/new.yml", "docs/development.md")
        self.assertEqual(self.check("--labelled"),
                         (0, f"{LABEL}: 4 changed path(s), label present\nlinked issues: none found\nok\n"))

    def test_product_paths_with_label_fail_and_are_named(self):
        self.change("tools/new.py", "cmd/widget/main.go", "internal/widget/a.go", "docs/other.md", "toolsmith/a.py")
        code, output = self.check("--labelled")
        self.assertEqual(code, 1)
        self.assertIn("error: 4 changed path(s) outside the tooling allowlist\n- cmd/widget/main.go\n"
                      "- docs/other.md\n- internal/widget/a.go\n- toolsmith/a.py\n"
                      "fix: Move these changes to a separate PR, or remove the internal-tooling label "
                      "and give the PR a milestone.\n", output)
        self.assertNotIn("tools/new.py", output)

    def test_tooling_only_without_label_warns(self):
        self.change("tools/new.py")
        code, output = self.check()
        self.assertEqual(code, 0)
        self.assertIn("\nwarning: only tooling paths changed, but the internal-tooling label is missing\n", output)

    def test_other_changes_without_label_pass(self):
        self.change("tools/new.py", "cmd/widget/main.go")
        self.assertEqual(self.check(), (0, f"{LABEL}: 2 changed path(s), label absent\nok\n"))

    def test_allowlist_edit_cannot_carry_the_label_or_approve_itself(self):
        self.write({ALLOWLIST: POLICY + "cmd/**\n"})
        self.change("cmd/widget/main.go")
        code, output = self.check("--labelled")
        self.assertEqual(code, 1)
        self.assertIn("2 changed path(s) outside the tooling allowlist; the allowlist itself can never change "
                      f"under the internal-tooling label\n- cmd/widget/main.go\n- {ALLOWLIST}\n", output)
        self.assertEqual(self.check(), (0, f"{LABEL}: 2 changed path(s), label absent\nok\n"))

    def test_allowlist_edit_alone_is_not_tooling_only(self):
        self.write({ALLOWLIST: POLICY + "examples/**\n"})
        self.commit()
        self.assertEqual(self.check("--labelled")[0], 1)
        self.assertNotIn("warning", self.check()[1])

    def test_moving_or_deleting_the_allowlist_counts_as_an_edit(self):
        self.git("mv", ALLOWLIST, "tools/ci/other.txt")
        self.commit()
        code, output = self.check("--labelled")
        self.assertEqual(code, 1)
        self.assertIn(f"- {ALLOWLIST}\n", output)

    def test_both_sides_of_a_rename_count(self):
        for source, target, named in (("cmd/widget/main.go", "tools/main.go", "cmd/widget/main.go"),
                                      ("tools/old.py", "internal/old.py", "internal/old.py")):
            with self.subTest(source=source):
                self.git("switch", "-q", "--detach", "origin/main")
                self.git("config", "diff.renames", "copies")
                (self.repo / target).parent.mkdir(parents=True, exist_ok=True)
                self.git("mv", source, target)
                self.commit()
                code, output = self.check("--labelled")
                self.assertEqual(code, 1)
                self.assertIn(f"1 changed path(s) outside the tooling allowlist\n- {named}\n", output)

    def test_deletion_and_mode_change_count(self):
        self.git("rm", "-q", "README.md")
        self.git("update-index", "--chmod=+x", "cmd/widget/main.go")
        self.git("commit", "-q", "-m", "fixture")
        self.assertIn("- README.md\n- cmd/widget/main.go\n", self.check("--labelled")[1])

    def test_hostile_path_stays_on_one_inert_line(self):
        self.change("cmd/a\n::error::b", "cmd/##[error]c`", "cmd/\u00e9")
        output = self.check("--labelled")[1]
        self.assertIn("- cmd/\\x23\\x23[error]c\\x60\n- cmd/a\\x0a::error::b\n- cmd/\\xc3\\xa9\n", output)

    def test_base_changes_merged_into_the_head_do_not_count(self):
        self.change("tools/new.py")
        self.git("switch", "-q", "main")
        self.change("cmd/widget/main.go")
        self.publish("main")
        self.assertEqual(self.check("--labelled", "--head", "work")[0], 0)
        self.git("switch", "-q", "work")
        self.git("merge", "-q", "--no-edit", "main")
        self.assertEqual(self.check("--labelled")[0], 0)

    def test_label_added_or_removed_after_the_push_changes_the_result(self):
        self.change("cmd/widget/main.go")
        self.forge(pr=pull())
        self.assertEqual(self.check("--pr", "7")[0], 0)
        self.forge(pr=pull(LABEL))
        self.assertEqual(self.check("--pr", "7")[0], 1)
        self.forge(pr=pull("enhancement"))
        self.assertEqual(self.check("--pr", "7")[0], 0)

    def test_linked_issue_without_the_label_fails(self):
        self.change("tools/new.py")
        items = {12: issue(LABEL), 13: issue("enhancement"), 14: {"__typename": "PullRequest"}}
        a, b = link(12), link(13)
        bodies = (
            f"<p>Refs {b}</p>", f"<p>Part of {a}, {b}.</p>", f"<p>Delivers {a} and {b}</p>", "<p>Refs: example/widget#13</p>",
            f"<p>Implements {a} {b}</p>", f"<p>Relates to {a} &amp; {b}</p>", f"<p>FIXES {a},<br>\n{b}</p>",
            f"<p><strong>Refs</strong> {b}</p>", f"<p><em>Refs:</em> {b}</p>", f"<p>Refs {link(13, 'the issue')}</p>",
            f"<p>Refs {a} (rule 4), {b}</p>", f"<p>Refs {a} (part of {b})</p>",
            f"<h2>Fixes</h2>\n<ul>\n<li>Wrong path in the report. Refs {b}</li>\n</ul>",
            f"<h2>Fixes</h2>\n<p>{b}</p>",
            f"<p>Refs:</p>\n<ul>\n<li>{a} with text</li>\n<li><strong>{b}</strong> text</li>\n</ul>",
            f"<p>Refs</p>\n<ol>\n<li>\n<p>{a}</p>\n</li>\n<li>\n<p>{b}</p>\n</li>\n</ol>",
            f"<p>Refs:</p>\n<ul>\n<li>{a},<br>\n{b}</li>\n</ul>",
            f'<p>Refs:</p>\n<ul>\n<li><input type="checkbox" disabled=""> {a}</li>\n<li><input type="checkbox"> {b}</li>\n</ul>',
            f"<p>Refs:</p>\n<ul>\n<li>{a}\n<ul>\n<li>{b}</li>\n</ul>\n</li>\n</ul>",
            f"<p>Refs:</p>\n<ul>\n<li>\n<pre><code>Refs #12\n</code></pre>\n</li>\n<li>{b}</li>\n</ul>",
            f"<blockquote>\n<p>quoted</p>\n</blockquote>\n<p>Refs {b}</p>",
            f"<p>Fixes <code>widget</code> {b}</p>", f"<p>Refs {a} <code>widget</code>, {b}</p>",
            f"<p>{link(13, 'Fixes #13')}</p>", f"<p>{link(13, 'Fixes #13 (synthetic).')}</p>",
            f"<p>Refs {link(13, '<code>#13</code>')}</p>")
        for form in (dict(closes=[(13, REPO)]), dict(title="13: Synthetic"), dict(title="#13 Synthetic"),
                     dict(title="Synthetic (#13)"), *(dict(body=body) for body in bodies)):
            with self.subTest(form=form):
                self.forge(pr=pull(LABEL, **form), items=items)
                code, output = self.check("--pr", "7")
                self.assertEqual(code, 1, output)
                self.assertIn("error: 1 linked issue(s) without the internal-tooling label\n- issue 13\n", output)

    def test_links_that_do_not_count(self):
        self.change("tools/new.py")
        items = {12: issue(LABEL), 13: issue(), 14: {"__typename": "PullRequest"}}
        a, b = link(12), link(13)
        body = (f"<p>Part of {a} (stacked on #14, see {b}).</p>\n<p>Closes {a}<br>\n{b} stays open.</p>\n"
                f"<p>Closes {a}</p>\n<ul>\n<li>{b} stays open</li>\n</ul>\n"
                f"<p>Refs:</p>\n<ul>\n<li>{a}, see {b}</li>\n</ul>\n<ul>\n<li>{b}</li>\n</ul>\n"
                f"<p>Refs:</p>\n<ol>\n<li>{a}</li>\n</ol>\n<p>Another paragraph.</p>\n<ol>\n<li>{b}</li>\n</ol>\n"
                f"<p>Refs #14</p>\n<p>Refs {link(13, repo='other/project')}</p>\n<p>Refs <code>#13</code></p>\n"
                "<pre><code>Refs #13\n</code></pre>\n"
                f"<blockquote>\n<p>Refs {b}</p>\n<pre><code>- #13\n</code></pre>\n</blockquote>\n"
                f"<p>Refs</p>\n<blockquote>\n<p>quoted</p>\n</blockquote>\n<p>{b} is separate</p>\n"
                f"<ul>\n<li>Refs:\n<ul>\n<li>{a}</li>\n</ul>\n</li>\n<li>{b} is a sibling</li>\n</ul>\n"
                f"<p>See {link(13, 'Fix the synthetic crash')}, {link(13, 'the fix')}, "
                f"{link(13, 'Fix <code>widget</code>')} and {link(13, 'does not close')}</p>\n"
                f"<p>{link(13, 'Refs #13', repo='other/project')}</p>\n"
                f"<ul>\n<li>\n<blockquote>\n<p>Refs {b}</p>\n</blockquote>\n</li>\n</ul>")
        self.forge(pr=pull(LABEL, title="Synthetic (#7)", body=body, closes=[(13, "other/project")]), items=items)
        self.assertEqual(self.check("--pr", "7"),
                         (0, f"{LABEL}: 1 changed path(s), label present\nlinked issues: 12\nok\n"))

    def test_unlabelled_pull_request_does_not_depend_on_linked_issues(self):
        self.change("cmd/widget/main.go")
        self.forge(pr=pull(body="<p>Refs #99</p>"), fail="items")
        self.assertEqual(self.check("--pr", "7")[0], 0)

    def test_described_change_gives_the_same_output_as_the_pull_request(self):
        self.change("tools/new.py", "cmd/widget/main.go")
        self.forge(pr=pull(LABEL, body="<p>Refs #12, #13</p>"), items={12: issue(LABEL), 13: issue()})
        hosted = self.check("--pr", "7", "--head", self.git("rev-parse", "HEAD"))
        self.assertEqual(hosted[0], 1)
        self.assertEqual(self.check("--labelled", "--issue", "12", "--issue", "13"), hosted)

    def test_stacked_pull_request_is_compared_with_its_own_base(self):
        self.change("cmd/widget/main.go")
        self.publish("parent")
        self.change("tools/new.py")
        self.forge(pr=pull(LABEL, base="parent"))
        self.assertEqual(self.check("--pr", "7")[0], 0)
        self.forge(pr=pull(LABEL, base="main"))
        self.assertEqual(self.check("--pr", "7")[0], 1)

    def test_json_findings(self):
        self.change("cmd/widget/main.go")
        code, output = self.check("--labelled", "--json")
        report = json.loads(output)
        self.assertEqual((code, report["label"], report["tooling_only"]), (1, True, False))
        self.assertEqual([(f["check"], f["severity"], f["items"]) for f in report["findings"]],
                         [("paths", "error", ["cmd/widget/main.go"])])

    def test_incomplete_forge_evidence_fails(self):
        self.change("tools/new.py")
        linked = pull(LABEL, body="<p>Refs #12</p>")
        repository = {"nameWithOwner": REPO, "pullRequest": pull()}
        partial = json.dumps({"data": {"repository": repository}, "errors": [{"message": "synthetic"}]})
        missing = json.dumps({"data": {"repository": dict(repository, pullRequest=None)}})
        for state, reason in ((dict(), "could not read PR 7"),
                              (dict(pr=pull(more_labels=True)), "PR 7 has more than 100 labels"),
                              (dict(pr=pull(LABEL, more_closes=True)), "PR 7 has more than 100 closing issues"),
                              (dict(pr=linked), "could not read linked item 12"),
                              (dict(pr=linked, items={12: None}), "incomplete answer for linked item 12"),
                              (dict(pr=linked, items={12: {"__typename": "Other"}}), "incomplete answer"),
                              (dict(pr=linked, items={12: issue(more=True)}), "linked item 12 has more than 100 labels"),
                              (dict(pr=linked, raw="not json"), "incomplete answer for PR 7"),
                              (dict(pr=linked, raw=partial), "incomplete answer for PR 7"),
                              (dict(pr=linked, raw=missing), "incomplete answer for PR 7")):
            with self.subTest(reason=reason):
                self.forge(**state)
                self.assertUnverifiable(reason, "--pr", "7")

    def test_missing_or_hanging_tool_fails(self):
        spec = importlib.util.spec_from_file_location("internal_tooling", SCRIPT)
        module = importlib.util.module_from_spec(spec)
        with mock.patch.object(sys, "dont_write_bytecode", True):
            spec.loader.exec_module(module)
        for error, reason in ((FileNotFoundError(), "gh is not installed"),
                              (subprocess.TimeoutExpired("gh", 60), "gh did not answer within 60 seconds")):
            with self.subTest(reason=reason), mock.patch.object(module.subprocess, "run", side_effect=error):
                with self.assertRaisesRegex(module.Unverifiable, reason):
                    module.read_pull(7)

    def test_incomplete_git_evidence_fails(self):
        self.change("tools/new.py")
        self.assertUnverifiable("base revision is not available", "--base", "missing")
        self.assertUnverifiable("head revision is not available", "--head", "missing")
        self.assertUnverifiable("policy revision is not available", "--policy", "missing")
        shallow = self.tmp / "shallow"
        self.git("clone", "-q", "--depth=1", "--no-single-branch", self.repo.as_uri(), str(shallow))
        self.assertUnverifiable("history is shallow", "--policy", "origin/main", cwd=shallow)
        self.git("switch", "-q", "--orphan", "unrelated")
        self.git("commit", "-q", "--allow-empty", "-m", "fixture")
        self.assertUnverifiable("share no history")

    def test_several_merge_bases_fail(self):
        self.change("tools/new.py")
        self.git("switch", "-q", "main")
        self.change("README.md")
        self.git("branch", "other")
        self.git("merge", "-q", "--no-edit", "work")
        self.publish("main")
        self.git("switch", "-q", "work")
        self.git("merge", "-q", "--no-edit", "--no-ff", "other")
        self.assertUnverifiable("several merge bases", "--labelled")

    def test_invalid_policy_fails(self):
        for policy in ("", "tools/*\n", "tools/**\n\n", "/tools/**\n", "tools/../cmd/**\n", "**\n", "a b \n"):
            with self.subTest(policy=policy):
                self.git("switch", "-q", "--detach", "origin/main")
                self.write({ALLOWLIST: policy})
                self.commit()
                self.assertUnverifiable(ALLOWLIST, "--policy", "HEAD", "--labelled")
        self.git("rm", "-q", ALLOWLIST)
        self.git("commit", "-q", "-m", "fixture")
        self.assertUnverifiable("no readable", "--policy", "HEAD")

    def test_blobless_clone_needs_no_blobs_from_the_head(self):
        self.change("cmd/widget/main.go")
        self.git("config", "uploadpack.allowFilter", "true")
        clone = self.tmp / "clone"
        self.git("branch", "-f", "main", "origin/main")
        self.git("clone", "-q", "--filter=blob:none", "-b", "main", self.repo.as_uri(), str(clone))
        code, output = self.check("--labelled", "--head", "origin/work", cwd=clone)
        self.assertEqual(code, 1, output)
        self.assertIn("- cmd/widget/main.go\n", output)


if __name__ == "__main__":
    unittest.main()
