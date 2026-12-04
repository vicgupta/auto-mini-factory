package main

// subHelp is the help for each two-word subcommand: amf pr merge --help
// and amf help pr merge.
var subHelp = map[string]string{
	"memory sync": `Usage:
  amf memory sync [flags]

Backfills or refreshes the repo's memory from GitHub's issues and pull
requests: only what changed since the last sync, or everything with --full.
`,
	"memory similar": `Usage:
  amf memory similar <issue-number | "text"> [flags]

Ranks past issues, pull requests and runs like an issue or a piece of text.
`,
	"memory show": `Usage:
  amf memory show <issue-number> [flags]

Shows an issue's full history from memory: its pull requests and every run.
`,
	"issue create": `Usage:
  amf issue create "Title" [flags]
  amf issue "Title" [flags]

Creates an issue labeled amf:ready. The body comes from --body, --file, or
stdin when it is not a terminal.

--body sets the body, even when empty; --file reads a file, or stdin for
--file -. --body and a nonempty --file conflict. --label replaces amf:ready;
--no-label creates an unlabeled issue and conflicts with an explicit --label;
a blank label is rejected. Surrounding whitespace in the title and label is
trimmed. Prints #N <url>.
`,
	"issue label": `Usage:
  amf issue label <issue-number> [label...] [flags]
  amf issue label <selectors> [label...] [flags]

Adds the given labels to an issue. --add and --remove also add and remove
labels and may repeat. Names may be comma-separated; at least one label
is required. Labels already present (or absent) are skipped.
Adding an amf status label (amf:in-progress, amf:pr-open, amf:done,
amf:failed) removes the issue's other status label, so an issue keeps one.
Prints #N: added ...; removed ..., or #N unchanged.

To act on a set, replace the issue number with --state, --label or
--unlabeled. Selectors combine; state defaults to open. --label selects an
existing label; --unlabeled selects issues with no labels and conflicts
with --label. Pull requests are excluded. All pages are fetched before
changes, newest first. Stops on the first error; earlier changes remain.
No matches prints No matching issues in owner/name.
`,
	"issue unlabel": `Usage:
  amf issue unlabel <issue-number> [label...]
  amf issue unlabel <selectors> [label...]

Removes the given labels from an issue. Names may be comma-separated;
at least one label is required. Labels already absent are skipped.
Accepts open or closed issues, but not pull requests.
Prints #N: removed ..., or #N unchanged.

To act on a set, replace the issue number with --state, --label or
--unlabeled, as for issue label. State defaults to open; selectors combine,
but --label and --unlabeled conflict. All pages are fetched before changes,
newest first. Stops on the first error; earlier changes remain.
No matches prints No matching issues in owner/name.
`,
	"issue close": `Usage:
  amf issue close <issue-number> [flags]

Closes an issue, optionally commenting first. Accepts 42 or #42, but not
pull requests. Labels are left as they are. Needs no git checkout.

--comment posts its text before closing, with configured secrets redacted.
--delete-branch deletes this repository's remote amf/issue-N branch after
closing. A deletion failure (including a missing branch) reports an error;
the issue stays closed. Local branches and worktrees are left as they are.
An already closed issue succeeds without commenting or deleting.
Prints Closed #N <url>, or #N is already closed.
`,
	"issue reopen": `Usage:
  amf issue reopen <issue-number>

Reopens a closed issue. Accepts 42 or #42, but not pull requests.
An open issue succeeds unchanged. Labels are left as they are.
Needs no git checkout. Prints Reopened #N <url>, or #N is already open.
`,
	"issue view": `Usage:
  amf issue view <issue-number> [flags]

Shows an open or closed issue: title, state, author, every label, URL and
body. Labels are shown in GitHub's order, or - when there are none.
Accepts 42 or #42, but not pull requests. Needs no git checkout.
--json prints one object with number, title, state, url, labels, author and
body; labels is an array of names ([] when empty).
`,
	"pr list": `Usage:
  amf pr list [flags]

Lists pull requests, newest first, with the issue each was opened for.
Drafts are included.

--state open (the default) lists open PRs; closed excludes merged ones,
merged selects only merged ones, and all includes everything. --issue keeps
the PRs for one issue, before --limit applies (0, the default, means no
limit). The issue comes only from a canonical amf/issue-N head branch in
this repository. Text columns are PR, ISSUE, STATE, TITLE (- for no issue);
--json prints an array of {number, title, state, draft, url, head, base,
issue}, or [] for no matches.
`,
	"pr merge": `Usage:
  amf pr merge <number> [flags]

Merges a pull request: a merge commit, or --squash or --rebase.

--squash and --rebase conflict. Merged, closed and draft PRs are refused.
The merge is pinned to the fetched head SHA; GitHub's required checks and
reviews still apply. --delete-branch deletes the head afterwards only when it
is in this repository; a deletion failure is an error after the merge has
already succeeded. Prints Merged #N <url>, Squashed and merged #N <url>, or
Rebased and merged #N <url>.
--update-branch first merges the base into a head that is behind (GitHub's
Update branch) and merges the new head; --wait-for-checks waits up to 30
minutes for the head's checks to pass, failing if one fails (a head with
no checks after 2 minutes is merged).
When the head is amf/issue-N in this repository, issue N is labeled
amf:done and loses amf:failed, amf:pr-open and amf:in-progress.
`,
	"pr sweep": `Usage:
  amf pr sweep [flags]

Sweeps the open pull requests amf opened: those with an amf/issue-N head in
this repository whose issue is labeled amf:pr-open. Drafts are skipped.

For each, oldest first: a branch behind its base is updated (GitHub's Update
branch, as amf pr merge --update-branch does), and its checks then run on
the new head, so the next sweep merges it (--wait-for-checks waits instead).
With --merge, a PR whose checks passed (or that has none) is merged with
that method, pinned to its head, and its issue labeled amf:done; without
--merge nothing is merged. A PR that can't merge (a conflict, failed checks,
a change to AGENTS.md, or GitHub refusing) gets a status comment, once per
head and reason. Pending checks are left for the next sweep.

In a checkout, the sweep holds the repo lock (.amf/watch.lock), so it
fails while watch, run or auto works there. --dry-run only reads from
GitHub and reports a conflicting PR as blocked, suggesting amf run N --force,
instead of would-update. amf watch --merge runs the same sweep each poll.
Prints one line per PR: #N (issue #M) <action>[: reason] <url>, where the
action is merged, updated, waiting, ready, blocked, or would-update or
would-merge with --dry-run. --json prints an array of {number, issue, url,
action, reason, commit}.

Exits 1 when at least one PR is blocked and none was merged or updated, so a
sweep that could only block fails; it exits 0 when there was nothing to
sweep or progress was made. With --dry-run, would-merge and would-update
count as progress.
`,
	"pr view": `Usage:
  amf pr view <number> [flags]

Shows a pull request: title, state, branches, checks and body.

Also shows the author, inferred issue, mergeability, change counts and URL.
For an open pull request it also shows how many commits its branch is behind
the base, and its head commit's checks: none, pending, passed or failed.
While GitHub is still computing mergeability, it is re-read a few times
(about 6 seconds in all) before showing unknown.

--json prints one object with number, title, state, draft, url, head, base,
author, issue, mergeable, mergeable_state, additions, deletions,
changed_files, behind_by, ahead_by, checks ({state, summary}) and body;
issue, mergeable, behind_by, ahead_by and checks may be null.
`,
	"pr diff": `Usage:
  amf pr diff <number> [flags]

Shows a pull request's diff, or one changed path per line.

--name-only prints one changed path per line, fetching every page of
changed files.
`,
	"pr comment": `Usage:
  amf pr comment <number> (--body text | --file path) [flags]

Posts a comment on a pull request. Exactly one of --body or --file is
required; --file reads a file, or stdin for --file -. An empty or
whitespace-only comment is rejected. Configured secrets are redacted.
The number must be a pull request; an issue fails with
"#N is not a pull request in OWNER/REPO". Prints the comment's URL.
`,
	"pr close": `Usage:
  amf pr close <number> [flags]

Closes a pull request, optionally commenting first. Issue labels are left as
they are.

--comment posts its text before closing. --delete-branch deletes the head
afterwards only when it is in this repository. A PR already closed succeeds
without commenting or deleting; a merged PR fails. Prints Closed #N <url>, or
#N is already closed.
`,
	"pr reopen": `Usage:
  amf pr reopen <number>

Reopens a closed pull request.

An open PR succeeds unchanged; a merged PR fails. Issue labels are left as
they are. Prints Reopened #N <url>, or #N is already open.
`,
	"pr ready": `Usage:
  amf pr ready <number>

Marks a draft pull request ready for review.

Closed or merged PRs fail. Issue labels are left as they are. Prints
#N is ready for review <url>, or #N is already ready for review.
`,
	"pr draft": `Usage:
  amf pr draft <number>

Converts a pull request to a draft.

Closed or merged PRs fail. Issue labels are left as they are. Prints
#N is now a draft <url>, or #N is already a draft.
`,
	"tag list": `Usage:
  amf tag list [flags]

Lists every tag, sorted by name ascending. Tags have no authoritative
creation-time order, so no tag is presented as "latest". GitHub's listing
supplies each tag's commit. --limit keeps the first N after sorting (0, the
default, means no limit). --json prints an array of {name, commit}, or [].
Needs no git checkout. This command never writes.
`,
	"tag view": `Usage:
  amf tag view <name> [flags]

Shows a tag and the commit it ultimately points to. Annotated tags are peeled
recursively. A response that is incomplete, points to anything other than a
commit, repeats a tag object (a cycle), or nests deeper than 16 tag objects
is rejected, and the ref name and each tag object's SHA are checked, so amf
never reports another tag's object. --json prints {name, commit}. Needs no
git checkout. This command never writes.
`,
	"tag create": `Usage:
  amf tag create <name> --commit <sha>

Creates a lightweight tag at a full, lower-case 40- or 64-character commit
SHA. amf first reads the ref and peels annotated tags recursively; an
existing tag at the same commit succeeds without a write, and one at a
different commit fails. amf never moves, force-updates or deletes a tag, and
never treats target_commitish or a branch as authority. The SHA must name a
commit object in the repository. Before any new tag POST, the fixed
amf-release-policy.json at that exact SHA must be valid and all required CI
must pass. No policy override or CI bypass. Needs no git checkout.
`,
	"release list": `Usage:
  amf release list [flags]

Lists releases newest first by creation time, ties by release ID. --state
all (the default) includes drafts and prereleases; published keeps only
releases that are neither, draft keeps drafts, and prerelease keeps releases
marked prerelease. --limit keeps the first N after filtering (0 means no
limit). Every page of releases and of each shown release's assets is fetched;
an inline asset array is not treated as complete. Drafts are visible only
when the token can see them. --json prints an array, or [].
Needs no git checkout. This command never writes.
`,
	"release view": `Usage:
  amf release view <tag> [flags]

Shows the release for a tag, including every asset. The commit is the actual
commit the tag peels to, shown separately from target_commitish, which GitHub
recorded at creation and which does not prove the tag's ref. A draft whose tag
does not exist yet shows commit as unknown; a published release with a missing
tag is an error. --json prints one object with commit null when unknown.
Needs no git checkout. This command never writes.
`,
	"release latest": `Usage:
  amf release latest [flags]

Shows GitHub's latest published, non-prerelease release, with every asset and
the tag's actual peeled commit. When there is none, prints
No published releases in owner/name. and exits 0; --json prints null.
Needs no git checkout. This command never writes.
`,
	"release create": `Usage:
  amf release create <tag> --plan <file> --manifest <file>

Creates a draft release pinned to the plan's tag, full commit SHA and exact
artifact set. The tag must already exist and peel to that SHA. amf reads the
required CI policy from amf-release-policy.json in that exact commit,
requires all its CI to pass, and records the repository, tag, SHA, policy
and artifact names, SHA-256 sums and sizes in a versioned ownership record
in the draft body. An existing draft
is reused only when its record matches exactly; an unrelated draft or
published release is never modified. The command prints the draft release ID
for stage and publish. It never uploads an artifact or publishes. Needs no
git checkout.
`,
	"release stage": `Usage:
  amf release stage <tag> --release <id> --plan <file> --manifest <file>

Stages the plan's named artifacts on the pinned draft release. Required
exact-target CI must pass before uploads. Existing remote content is
preflighted and identity/record/CI are refreshed before each upload. Every
file is
rejected if it is a symlink, not regular, outside the plan directory, has an
unsafe or duplicate name, or is not covered exactly once by the checksum
manifest. amf copies each file into a bounded temporary snapshot while hashing
it and uploads only that verified snapshot, so a rename or replacement cannot
substitute different bytes. An existing asset with the same name is skipped
only after its remote size and downloaded bytes match the recorded plan; a
different, unfinished or unexpected asset fails closed and is never deleted or
overwritten. A lost upload response is resolved by re-reading and verifying the
remote asset. A successful or interrupted stage can be rerun. It never
publishes.
`,
	"release publish": `Usage:
  amf release publish <tag> --release <id> --plan <file> --manifest <file>

Publishes the pinned draft only after rechecking the tag's actual peeled SHA,
the exact recorded plan, release identity and policy, every expected artifact's
remote size and bytes, and the required CI on the exact commit. The required
CI policy comes from the fixed amf-release-policy.json at that commit: every
required check and
status must have the recorded name and provenance (app ID or creator ID), be
the latest attempt, and be completed successfully; missing, pending, failed,
inconclusive, wrong-SHA or wrong-source results fail, and an unreadable policy
fails closed. amf creates a create-only publication claim asset to serialize
cooperating publishers. Claim bytes, artifacts, identity, record, tag and
current CI are revalidated after claiming, before the single publish PATCH.
It never
uses GitHub CAS or transactions; an ambiguous interrupted publication is
re-read, and if it is still ambiguous amf refuses and leaves recovery to an
operator. An already published identical retry verifies and returns without
modification. CLI intent to publish is necessary but does not grant an
assistant permission to release.
`,
}

// helpSeeAlso lists related topics for commands with flags. Group and topic
// help include their footers directly, since they don't use commandHelp.
var helpSeeAlso = map[string][]string{
	"init":            {"env", "auth", "doctor"},
	"run":             {"agents", "env", "memory"},
	"watch":           {"run", "agents", "env", "memory"},
	"auto":            {"run", "agents", "pipeline", "memory"},
	"list":            {"issue", "issue label", "run"},
	"pipeline":        {"agents", "run", "env"},
	"doctor":          {"init", "env", "auth"},
	"ui":              {"watch", "run", "auto", "memory"},
	"update":          {"version"},
	"version":         {"update"},
	"completion":      {"help", "flags"},
	"man":             {"help", "flags"},
	"issue create":    {"issue label", "issue list", "run"},
	"issue label":     {"issue unlabel", "issue list", "run"},
	"issue unlabel":   {"issue label", "issue list", "watch"},
	"issue close":     {"issue reopen", "issue view"},
	"issue reopen":    {"issue close", "issue view"},
	"issue view":      {"issue list", "issue close", "issue label"},
	"pr list":         {"pr view", "pr diff", "pr merge"},
	"pr merge":        {"pr view", "pr sweep", "run"},
	"pr sweep":        {"pr merge", "watch"},
	"pr view":         {"pr diff", "pr merge"},
	"pr diff":         {"pr view"},
	"pr comment":      {"pr view", "pr list"},
	"pr close":        {"pr reopen", "issue label"},
	"pr reopen":       {"pr close", "pr view"},
	"pr ready":        {"pr draft", "pr merge"},
	"pr draft":        {"pr ready", "pr view"},
	"tag list":        {"tag view", "tag create", "release list"},
	"tag view":        {"tag list", "tag create", "release view"},
	"tag create":      {"tag view", "release create", "release list"},
	"release list":    {"release view", "release latest", "tag list"},
	"release view":    {"release list", "release latest", "tag view"},
	"release latest":  {"release list", "release view", "tag view"},
	"release create":  {"release stage", "release publish", "tag create"},
	"release stage":   {"release create", "release publish"},
	"release publish": {"release stage", "release create", "release view"},
	"auth login":      {"auth", "auth status", "env"},
	"auth status":     {"auth", "auth login", "doctor"},
	"auth logout":     {"auth", "auth login"},
	"auth token":      {"auth", "auth login", "env"},
	"memory sync":     {"memory", "memory similar", "memory show"},
	"memory similar":  {"memory", "memory sync", "memory show"},
	"memory show":     {"memory", "memory sync", "memory similar"},
}

// helpExamples are the short examples before a command's See also footer.
var helpExamples = map[string]string{
	"auth":           "  amf auth status\n  amf auth login --client-id Ov23liABC123\n",
	"issue":          "  amf issue create \"Fix login redirect\" --body \"Users land on /404\"\n  amf issue list --label amf:ready\n",
	"pr":             "  amf pr list\n  amf pr view 57\n",
	"tag":            "  amf tag list --limit 10\n  amf tag view v1.2.3 --json\n",
	"release":        "  amf release list --state published\n  amf release latest --json\n",
	"memory":         "  amf memory sync\n  amf memory similar 42\n",
	"help":           "  amf help run\n  amf help pr merge\n",
	"memory sync":    "  amf memory sync\n  amf memory sync --full --memory-backend markdown\n",
	"memory similar": "  amf memory similar 42\n  amf memory similar \"login redirect loops\" --limit 10 --json\n",
	"memory show":    "  amf memory show 42 --json\n",
	"init":           "  amf init\n",
	"doctor":         "  amf doctor\n  amf doctor --dir ~/work\n  amf doctor --fix-labels\n",
	"ui":             "  amf ui\n  amf ui --listen 127.0.0.1:9090\n",
	"version":        "  amf version\n",
	"issue label":    "  amf issue label 42 amf:ready bug\n  amf issue label 42 --remove amf:failed --add amf:ready\n  amf issue label --state open --unlabeled amf:ready\n",
	"issue unlabel":  "  amf issue unlabel 42 amf:ready bug\n  amf issue unlabel --state closed --label amf:ready amf:ready\n",
	"issue close":    "  amf issue close 42 --comment \"Superseded by #43\"\n  amf issue close 42 --delete-branch\n",
	"issue reopen":   "  amf issue reopen 42\n",
	"issue view":     "  amf issue view 42\n  amf issue view 42 --json\n",
	"issue create": `  amf issue create "Fix login redirect" --body "Users land on /404"
  amf issue create "Add a dark mode" --file spec.md --no-label
`,
	"list": `  amf issue list --label amf:ready
  amf issue list --state all --search login --limit 10 --json
`,
	"run": `  amf run 42
  amf run 42 --agent claudecode --agent-timeout 90m
  amf run 42 --part                 # ...one part of a larger issue: Part of #42
  amf run 42 --dry-run
  amf run 42 --merge=squash          # or: -m squash
`,
	"watch": `  amf watch
  amf watch --interval 2m --exclude-label blocked
  amf watch --agent codex --merge=rebase
`,
	"auto": `  amf auto "add a --verbose flag to the CLI"
  amf auto "add a health check endpoint" --no-checkpoint --merge=squash
  amf auto --continue --approve
  amf auto status
  amf auto --abort
`,
	"pipeline":        "  amf pipeline\n  amf pipeline --fetch\n",
	"update":          "  amf update --check\n  amf update --version v0.0.7\n",
	"pr list":         "  amf pr list --state merged --limit 5\n  amf pr list --issue 42 --json\n",
	"pr merge":        "  amf pr merge 57 --squash --delete-branch\n  amf pr merge 57 -u -w --squash\n",
	"pr sweep":        "  amf pr sweep --dry-run\n  amf pr sweep --merge=squash --wait-for-checks\n",
	"pr view":         "  amf pr view 57 --json\n",
	"pr diff":         "  amf pr diff 57 --name-only\n",
	"tag list":        "  amf tag list --limit 10\n  amf tag list --json\n",
	"tag view":        "  amf tag view v1.2.3\n  amf tag view v1.2.3 --json\n",
	"tag create":      "  amf tag create v1.2.3 --commit 0123456789abcdef0123456789abcdef01234567\n",
	"release list":    "  amf release list --state published --limit 5\n  amf release list --json\n",
	"release view":    "  amf release view v1.2.3\n  amf release view v1.2.3 --json\n",
	"release latest":  "  amf release latest\n  amf release latest --json\n",
	"release create":  "  amf release create v1.2.3 --plan plan.json --manifest checksums.txt\n",
	"release stage":   "  amf release stage v1.2.3 --release 42 --plan plan.json --manifest sums.txt\n",
	"release publish": "  amf release publish v1.2.3 --release 42 --plan plan.json --manifest sums.txt\n",
	"pr comment":      "  amf pr comment 57 --body \"Looks good to me\"\n  amf pr comment 57 --file review.md\n",
	"pr close":        "  amf pr close 57 --comment \"Superseded by #58\" --delete-branch\n",
	"pr reopen":       "  amf pr reopen 57\n",
	"pr ready":        "  amf pr ready 57\n",
	"pr draft":        "  amf pr draft 57\n",
}

func init() {
	helpExamples["issue list"] = helpExamples["list"]
	helpExamples["issue run"] = helpExamples["run"]
	helpExamples["issue watch"] = helpExamples["watch"]
	for group := range helpSubcommands {
		helpExamples[group+" help"] = helpExamples[group]
	}
	subHelp["issue list"] = listHelp
	subHelp["issue run"] = runHelp
	subHelp["issue watch"] = watchHelp
}

const flagsHelp = `Flag conventions

Every flag has a long form, --full-word, and a one-letter short form, shown
first in each command's help:
  -a, --agent <name>
A letter keeps its meaning on every command that has the flag, and no
command has two flags with the same letter.

  -a  --add              issue label
  -a  --agent            run, watch, auto
  -A  --abort            auto
  -b  --body             issue create, pr comment
  -b  --memory-backend   run, watch, auto, memory, ui
  -B  --no-browser       auth login
  -c  --check            update
  -c  --comment          issue close, pr close
  -c  --continue         auto
  -C  --client-id        auth login
  -d  --delete-branch    issue close, pr merge, pr close
  -D  --draft            run, watch
  -e  --eval-rounds      run, watch, auto
  -E  --env-file         every command
  -f  --file             issue create, pr comment
  -f  --force            run, auth token
  -F  --fetch            pipeline
  -F  --fix-labels       doctor
  -F  --full             memory
  -g  --dir              every command
  -G  --clone-dir        every command
  -h  --help             every command
  -H  --host             auth login, auth status, auth logout, auth token
  -i  --interval         watch
  -i  --issue            pr list
  -j  --json             issue/pr list, issue/pr view, pr sweep, memory
  -l  --label            issue create/list/label/unlabel, watch
  -l  --listen           ui
  -L  --limit            issue list, pr list, memory
  -m  --merge            run, watch, auto, pr sweep
  -M  --max-issues       auto
  -n  --dry-run          run, auto, pr sweep
  -N  --name-only        pr diff
  -N  --no-checkpoint    auto
  -N  --no-label         issue create
  -o  --scopes           auth login
  -O  --color            every command
  -p  --memory-dir       run, watch, auto, memory, ui
  -P  --checkpoint-after auto
  -P  --part             run
  -q  --quiet            every command
  -r  --rebase           pr merge
  -R  --remove           issue label
  -s  --squash           pr merge
  -s  --state            issue list, issue label, issue unlabel, pr list
  -S  --search           issue list
  -t  --agent-timeout    run, watch, auto
  -T  --stale-timeout    watch
  -u  --update-branch    pr merge
  -U  --unlabeled        issue label, issue unlabel
  -v  --log-level        run, watch, auto
  -V  --version          update
  -w  --wait-for-checks  run, watch, auto, pr merge, pr sweep
  -W  --log-file         run, watch, auto
  -x  --exclude-label    watch
  -X  --close-issues     auto
  -y  --approve          auto

Values follow the flag as the next word or after =: --agent codex,
--agent=codex, -a codex and -a=codex are the same. A boolean flag takes no
value (--dry-run), or =true / =false.

Durations are Go durations: 30s, 5m, 1h30m, 2h.

--merge's method is optional: --merge alone is a merge commit, and
--merge=squash, --merge squash, -m squash and -m=squash all squash. Only the
words merge, squash and rebase are taken as its method.

Go's flag parser also accepts one dash before a long name (-agent) and two
before a short one (--a), so older spellings such as -b, -f and --timeout
keep working; --timeout is a hidden, deprecated alias of --agent-timeout.
The global path flags -g, --dir, -E, --env-file and -G, --clone-dir work on
any command, before --.
--quiet (-q) suppresses progress, keeping warnings, errors and the final
summary. -O, --color=auto|always|never controls status color (default auto).
Auto uses color only on terminals, unless NO_COLOR is nonempty or TERM=dumb.

See also: amf help run, amf help env
`
