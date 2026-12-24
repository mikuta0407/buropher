# buro — command line client

`buro` is a command line client for coding agents such as Claude Code: they keep their tasks, progress notes and findings
in the issues and wiki pages of a server. It has short output, uses names instead of ids, and reads every update back,
because the API silently ignores changes that the role or the workflow does not allow.

It is a separate program from the `buropher` server. It only uses the Redmine compatible REST API, so it also works
with Redmine, and the server does not need it.

`buro skill install` writes the instructions for Claude Code (Japanese) to `~/.claude/skills/buro`. A complete example,
from the server to the agent's instructions, is in [contrib/ai-tasks](../contrib/ai-tasks/README.md) (Japanese).

## Setup

1. Enable the REST API in *Administration > Settings > API*.
2. Create a user for the agent (not an administrator) and add it to the projects with a suitable role.
3. Install `buro` (`buro_*` archives of the releases, or `go build ./cmd/buro`) and create
   `~/.config/buro/config.json` with mode 600:

```json
{
  "url": "https://buropher.example.com",
  "api_key": "API key of the agent's user",
  "projects": { "~/projects/foo": "foo" }
}
```

`projects` maps directories to project identifiers; the closest parent of the current directory is used. `-p` and
`BURO_PROJECT` override it. `BURO_URL`, `BURO_API_KEY` and `BURO_CONFIG` (path of the file) are also available.
The URL must be `https` unless the host is `localhost`.

| Key | Default | |
|---|---|---|
| `start_status` | `作業中` | status set by `buro start` |
| `done_status` | `完了` | status set by `buro done` |
| `pr_field` | `PR` | issue custom field (long text) with the pull request URLs, one per line |
| `auto_close_field` | `マージで完了` | issue custom field (boolean): the issue may be closed once its pull requests are merged |

The custom fields are needed only for `-pr` and `-auto-close`.

## Usage

```sh
buro meta                                   # trackers, statuses, priorities
buro list                                   # open issues of the project
buro list -s 待ち -q "ldap" -stale 14        # by status, words, days without an update
buro show 12                                # description, pull requests, last 5 notes
buro add "Fix the login form" -d - < body.md
buro start 12
buro update 12 -s 確認待ち -pr https://github.com/o/r/pull/34 -m "Merged; not tried on real hardware yet"
buro done 12 -m "Fixed in abc1234; go test ./... passes"
```

Wiki pages (Markdown) are read by section, so that long pages do not have to be loaded as a whole:

```sh
buro wiki list
buro wiki search ldap signing               # lines that contain every word, in all pages
buro wiki toc Active_Directory              # headings, sizes and the version
buro wiki show Active_Directory "DNS"       # only the matching sections
buro wiki append Active_Directory "DNS" < text.md
buro wiki put New_page -parent Wiki < page.md
buro wiki put New_page -base 3 -m "Rewrite" < page.md   # replaces version 3
```

`put` refuses to overwrite a page without `-base`, and a page that was changed after it was read is not overwritten.
There are no commands to rename or delete pages.

`buro help` lists all options. Errors go to standard error with exit status 1.
