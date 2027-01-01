import argparse
import json
import os
import re
import subprocess
import sys
from html.parser import HTMLParser

LABEL = "internal-tooling"
ALLOWLIST = "tools/ci/internal-tooling-paths.txt"
POLICY = "origin/main"
SPLIT = (f"Move these changes to a separate PR, or remove the {LABEL} label "
         "and give the PR a milestone.")

LABELS = "labels(first:100){pageInfo{hasNextPage} nodes{name}}"
PULL_QUERY = ("query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){"
              "nameWithOwner pullRequest(number:$number){title bodyHTML baseRefName " + LABELS +
              " closingIssuesReferences(first:100){pageInfo{hasNextPage} "
              "nodes{number repository{nameWithOwner}}}}}}")
ITEM_QUERY = ("query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){"
              "issueOrPullRequest(number:$number){__typename ... on Issue{" + LABELS + "}}}}")

REFERENCE = r"(?:[\w.-]+/[\w.-]+)?#[1-9]\d*\b"
PARTS = re.compile(r"(?P<repo>[\w.-]+/[\w.-]+)?#(?P<number>[1-9]\d*)\b")
ISSUE_URL = re.compile(r"https://github\.com/([\w.-]+/[\w.-]+)/issues/([1-9]\d*)\b")
REMARK = r"\([^()\n]*\)"
SEQUENCE = (REFERENCE + r"(?:[ ]*" + REMARK + r")?(?:(?:\s*,\s*(?:and\s+)?|\s+and\s+|\s*&\s*|[ ]+)" + REFERENCE +
            r"(?:[ ]*" + REMARK + ")?)*")
LINK_WORD = re.compile(
    r"\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?|refs?|references?|part\s+of|implements?|delivers?|"
    r"relate[sd]\s+to)\b", re.I)
ITEM, LIST_START, LIST_END, GAP = "\x01", "\x02", "\x03", "\x04"
INLINE = re.compile(r":?\s+(" + SEQUENCE + ")")
LIST = re.compile(r":?\s*" + LIST_START)
LEADING = re.compile(r"\s*(" + SEQUENCE + ")")
TITLE_NUMBER = re.compile(r"\s*([1-9]\d*):")


class Unverifiable(Exception):
    pass


class Prose(HTMLParser):
    IGNORED = {"blockquote": GAP, "code": " ", "pre": GAP}
    LISTS = ("ol", "ul")
    INLINE = ("a", "b", "del", "em", "i", "img", "input", "ins", "s", "span", "strong", "sub", "sup")

    def __init__(self):
        super().__init__()
        self.parts, self.ignored, self.issue, self.label = [], 0, None, []

    def handle_starttag(self, tag, attrs):
        if tag in self.IGNORED:
            if not self.ignored:
                self.emit(self.IGNORED[tag])
            self.ignored += 1
        elif self.ignored:
            return
        elif tag in self.LISTS:
            self.emit(LIST_START)
        elif tag == "li":
            self.emit(ITEM)
        elif tag == "a":
            self.issue, self.label = ISSUE_URL.match(dict(attrs).get("href") or ""), []
        elif tag not in self.INLINE:
            self.emit("\n")

    def handle_endtag(self, tag):
        if tag in self.IGNORED:
            self.ignored -= 1
        elif self.ignored:
            return
        elif tag in self.LISTS:
            self.emit(LIST_END)
        elif tag == "a" and self.issue:
            number, label = self.issue[2], "".join(self.label)
            target = f"{self.issue[1]}#{number}"
            shown = any(match["number"] == number for match in PARTS.finditer(label))
            self.issue = None
            self.emit(PARTS.sub(lambda match: target if match["number"] == number else match[0], label)
                      if shown else target)
        elif tag not in self.INLINE:
            self.emit("\n")

    def handle_data(self, data):
        if not self.ignored:
            self.emit(re.sub(r"[\s\x00-\x1f]+", " ", data))

    def emit(self, text):
        (self.label if self.issue else self.parts).append(text)


def prose(html):
    parser = Prose()
    parser.feed(html)
    parser.close()
    text, opened, ends = "".join(parser.parts), [], {}
    for match in re.finditer(f"[{LIST_START}{LIST_END}]", text):
        if match[0] == LIST_START:
            opened.append(match.end())
        elif opened:
            ends[opened.pop()] = match.start()
    return text, ends


def run(args, **kwargs):
    try:
        return subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True, timeout=60, **kwargs)
    except FileNotFoundError as error:
        raise Unverifiable(f"{args[0]} is not installed") from error
    except subprocess.TimeoutExpired as error:
        raise Unverifiable(f"{args[0]} did not answer within {error.timeout:g} seconds") from error


def git(*args):
    env = dict(os.environ, GIT_NO_REPLACE_OBJECTS="1", GIT_OPTIONAL_LOCKS="0",
               GIT_TERMINAL_PROMPT="0", GIT_NO_LAZY_FETCH="1")
    return run(["git", *args], env=env)


def display(value):
    return "".join(chr(byte) if 0x20 <= byte < 0x7F and byte not in b"\\#`" else f"\\x{byte:02x}"
                   for byte in value)


def commit(name, revision):
    result = git("rev-parse", "--verify", "--quiet", "--end-of-options", revision + "^{commit}")
    if result.returncode:
        raise Unverifiable(f"the {name} revision is not available locally; run git fetch origin")
    return result.stdout.decode().strip()


def read_allowlist(revision):
    result = git("cat-file", "blob", f"{commit('policy', revision)}:{ALLOWLIST}")
    if result.returncode:
        raise Unverifiable(f"{display(revision.encode())} has no readable {ALLOWLIST}; "
                           "run git fetch origin, or pass --policy")
    exact, prefixes = set(), []
    for line in result.stdout.splitlines():
        path = line[:-3] if line.endswith(b"/**") else line
        if (not path or path != path.strip() or re.search(rb"[*?\[\]\\]", path)
                or any(part in (b"", b".", b"..") for part in path.split(b"/"))):
            raise Unverifiable(f"{ALLOWLIST} has an invalid line; use a file path or directory/**")
        if path == line:
            exact.add(path)
        else:
            prefixes.append(path + b"/")
    if not exact and not prefixes:
        raise Unverifiable(f"{ALLOWLIST} is empty")
    return lambda path: path != ALLOWLIST.encode() and (path in exact or path.startswith(tuple(prefixes)))


def changed_paths(base_revision, head_revision):
    base, head = commit("base", base_revision), commit("head", head_revision)
    if git("rev-parse", "--is-shallow-repository").stdout.strip() != b"false":
        raise Unverifiable("the history is shallow; run git fetch --unshallow origin")
    found = git("merge-base", "--all", base, head)
    bases = found.stdout.decode().split()
    if found.returncode or not bases:
        raise Unverifiable("base and head share no history")
    if len(bases) > 1:
        raise Unverifiable("base and head have several merge bases; merge the base branch into the head")
    result = git("diff-tree", "-r", "-z", "--no-renames", "--ignore-submodules=none", "--name-only",
                 bases[0], head)
    if result.returncode:
        raise Unverifiable("git could not compare base and head")
    return sorted(path for path in result.stdout.split(b"\0") if path)


def query(text, number, what, hint="check the number, gh auth status and your network"):
    result = run(["gh", "api", "graphql", "-f", "query=" + text, "-F", "owner={owner}",
                  "-F", "name={repo}", "-F", f"number={number}"])
    if result.returncode:
        raise Unverifiable(f"could not read {what}; {hint}")
    try:
        answer = json.loads(result.stdout)
        if answer.get("errors"):
            raise ValueError
        return answer["data"]["repository"]
    except (ValueError, KeyError, TypeError, AttributeError) as error:
        raise Unverifiable(f"GitHub returned an incomplete answer for {what}") from error


def complete(connection, what, entries):
    if connection["pageInfo"]["hasNextPage"]:
        raise Unverifiable(f"{what} has more than 100 {entries}, and only the first 100 are read; remove some")
    return connection["nodes"]


def labelled(item, what):
    return LABEL in {node["name"] for node in complete(item["labels"], what, "labels")}


def references(title, html, repo):
    text, ends = prose(html)
    sequences, list_end = [title], 0
    for word in LINK_WORD.finditer(text):
        inline = INLINE.match(text, word.end())
        listed = LIST.match(text, word.end()) if not inline and word.end() >= list_end else None
        if inline:
            sequences.append(re.sub(REMARK, " ", inline[1]))
        elif listed:
            list_end = ends.get(listed.end(), len(text))
            items = filter(None, map(LEADING.match, text[listed.end():list_end].split(ITEM)))
            sequences += [re.sub(REMARK, " ", item[1]) for item in items]
    numbers = {int(match["number"]) for sequence in sequences for match in PARTS.finditer(sequence)
               if (match["repo"] or repo).lower() == repo.lower()}
    leading = TITLE_NUMBER.match(title)
    if leading:
        numbers.add(int(leading[1]))
    return numbers


def read_pull(number):
    what = f"PR {number}"
    repository = query(PULL_QUERY, number, what)
    try:
        pull, repo = repository["pullRequest"], repository["nameWithOwner"]
        linked = references(pull["title"], pull["bodyHTML"], repo)
        for node in complete(pull["closingIssuesReferences"], what, "closing issues"):
            if node["repository"]["nameWithOwner"].lower() == repo.lower():
                linked.add(node["number"])
        linked.discard(number)
        return labelled(pull, what), linked, pull["baseRefName"]
    except (KeyError, TypeError, AttributeError) as error:
        raise Unverifiable(f"GitHub returned an incomplete answer for {what}") from error


def read_issues(numbers):
    issues = {}
    for number in sorted(numbers):
        what = f"linked item {number}"
        repository = query(ITEM_QUERY, number, what, "the number comes from the PR's title, body or closing links, or "
                           "from --issue; correct it, or check gh auth status and your network")
        try:
            item = repository["issueOrPullRequest"]
            if item["__typename"] == "Issue":
                issues[number] = labelled(item, what)
            elif item["__typename"] != "PullRequest":
                raise KeyError("__typename")
        except (KeyError, TypeError, AttributeError) as error:
            raise Unverifiable(f"GitHub returned an incomplete answer for {what}") from error
    return issues


def evaluate(paths, allowed, label, issues):
    outside = [path for path in paths if not allowed(path)]
    findings = []
    if label and outside:
        message = f"{len(outside)} changed path(s) outside the tooling allowlist"
        if ALLOWLIST.encode() in outside:
            message += f"; the allowlist itself can never change under the {LABEL} label"
        findings.append(dict(check="paths", rule="14", severity="error", items=[display(p) for p in outside],
                             expected="only paths in the tooling allowlist",
                             message=message, fix=SPLIT))
    unlabelled = [number for number in sorted(issues) if not issues[number]]
    if label and unlabelled:
        findings.append(dict(check="linked-issues", rule="14", severity="error",
                             items=[f"issue {number}" for number in unlabelled],
                             expected=f"every linked issue has the {LABEL} label",
                             message=f"{len(unlabelled)} linked issue(s) without the {LABEL} label",
                             fix=f"Label the issue if it is internal tooling. Otherwise link the right issue, "
                                 f"or remove the {LABEL} label and give the PR a milestone."))
    if paths and not outside and not label:
        findings.append(dict(check="missing-label", rule="14", severity="warning", items=[],
                             expected=f"a tooling-only PR has the {LABEL} label",
                             message=f"only tooling paths changed, but the {LABEL} label is missing",
                             fix=f"Add the {LABEL} label if this is internal tooling."))
    return dict(label=label, changed=len(paths), tooling_only=bool(paths) and not outside,
                linked_issues=sorted(issues) if label else None, findings=findings)


def render(report):
    lines = [f"{LABEL}: {report['changed']} changed path(s), label {'present' if report['label'] else 'absent'}"]
    if report["label"]:
        lines.append(f"linked issues: {', '.join(map(str, report['linked_issues'])) or 'none found'}")
    for finding in report["findings"]:
        lines.append(f"{finding['severity']}: {finding['message']}")
        lines += [f"- {item}" for item in finding["items"]]
        lines.append(f"fix: {finding['fix']}")
    if not report["findings"]:
        lines.append("ok")
    return "\n".join(lines)


def main(argv=None):
    parser = argparse.ArgumentParser(
        description=f"Check that a PR labelled {LABEL} changes only the paths in {ALLOWLIST} "
                    "and links only issues with that label. Reads Git and GitHub; writes nothing.",
        epilog="Run git fetch origin and commit first: only commits are compared. With --pr, label, links and "
               "base branch come from the PR, and the output matches CI. Before the PR exists, describe it with "
               f"--labelled and --issue. The allowlist is read from {POLICY}, so a PR cannot change its own "
               "policy. Linked issues are those the PR closes, those in its title, and those after words such as "
               "Refs, Part of, Implements or Delivers in its body as GitHub renders it; quotes, code, comments and other "
               "repositories are ignored. The output names the linked issues it found. "
               "Exit status: 0 passed or warned, 1 failed, 2 could not verify.")
    parser.add_argument("--pr", type=int, help="read label, links and base branch from this PR")
    parser.add_argument("--labelled", action="store_true", help=f"without --pr: the PR will have the {LABEL} label")
    parser.add_argument("--issue", type=int, action="append", default=[], help="without --pr: an issue it will link")
    parser.add_argument("--base", help="base revision (default: the PR's base branch on origin, or origin/main)")
    parser.add_argument("--head", default="HEAD", help="head revision (default: HEAD)")
    parser.add_argument("--policy", default=POLICY, help=f"revision that holds the allowlist (default: {POLICY})")
    parser.add_argument("--json", action="store_true", help="print findings as JSON")
    args = parser.parse_args(argv)
    if args.pr is not None and (args.labelled or args.issue):
        parser.error("--pr reads the label and links from the PR; drop --labelled and --issue")
    if any(number < 1 for number in args.issue + [1 if args.pr is None else args.pr]):
        parser.error("PR and issue numbers start at 1")
    try:
        label, linked, base = args.labelled, set(args.issue), "main"
        if args.pr is not None:
            label, linked, base = read_pull(args.pr)
        allowed = read_allowlist(args.policy)
        paths = changed_paths(args.base or f"refs/remotes/origin/{base}", args.head)
        report = evaluate(paths, allowed, label, read_issues(linked) if label else {})
    except Unverifiable as error:
        print(json.dumps({"error": str(error)}) if args.json else f"error: cannot verify: {error}")
        return 2
    print(json.dumps(report, indent=2) if args.json else render(report))
    return 1 if any(finding["severity"] == "error" for finding in report["findings"]) else 0


if __name__ == "__main__":
    sys.exit(main())
