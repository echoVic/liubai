# Liubai for agents

Liubai (留白) is the user's Markdown notes app: their notes and personal knowledge base. The `liubai` command searches, reads, writes and organizes those notes through the Liubai app on this computer, and prints JSON for you to read. When Liubai is not running, the command opens it and waits for it.

## The notes

- Liubai's sidebar holds two kinds of documents:
  - drafts, which Liubai keeps itself;
  - opened files: Markdown files the user opened in Liubai. They stay where they are on disk, and have a `path`.
- A command names a document by its `id`. Titles can repeat, so never pick a document by its title alone: get its id from `list`, `search` or `resolve`.
- `[[Title]]` links to the document with exactly that title. Several documents can share a title, so a link can lead to several; `resolve` shows which. A title with `[`, `]` or `|` can't be linked to.
- Tags are in the `tags` field of the YAML front matter at the top of a document. Tag names have no `#`.

## Running the command

Below, `liubai` stands for the command exactly as your skill wrote it, such as `/Users/you/.local/bin/liubai`. Write it so every time.

Run each command by itself, as one plain command:

- Don't join it to other commands with `|`, `&&` or `;`, and don't pipe its output anywhere (no `| jq`, no `| head`): read the JSON it prints.
- Don't use redirections (`>`, `2>&1`, `<`), `$variables`, `~`, wildcards, or variable assignments before the command. Write every path in full, as an absolute path.
- Put each title, tag or search text in single quotes when it has spaces or special characters (including `#`, `^`, `{`, `}`, `\`, `*`, `?`, `[`, `]` or a leading `=`): `liubai search 'reading notes'`. If the text itself contains an apostrophe (`'`), use double quotes instead and avoid `$`, `` ` ``, `\` and `"` inside them (Codex's parser refuses `'\''`).
- Write tags without `#`: `--tag reading`, not `--tag #reading`.

Why: Codex runs a command outside its sandbox under the user's "always allow" rule only when the whole line is plain commands that the rules allow. Its parser (`codex-rs/shell-command/src/bash.rs`) takes redirections, heredocs, `$`, `~`, wildcards and a quoted command name as not plain, and a pipe adds a command that the rule does not cover. Codex then asks the user again, or runs the command in its sandbox, where it can't reach Liubai. Other agents match "always allow" rules on the start of the command too, so writing it one way every time works for all of them.

### Passing text

`new`, `append` and `write` take the text of the document:

1. Write the text to a unique temporary file with your own file-writing tool, for example `/tmp/liubai-note-<unique>.md`.
2. Pass the file's absolute path with `--file`: `liubai append 0123abcd --file /tmp/liubai-note-<unique>.md`
3. Delete the temporary file afterwards.

That works everywhere. Outside Codex, you may instead give the text on standard input with a quoted heredoc (`EOF` at column 0):

```sh
liubai append 0123abcd <<'EOF'
The text to add.
EOF
```

- In Codex, never use a heredoc: Codex asks the user every time, even after they chose "always allow".
- In Windows PowerShell, use `--file`. Don't put a statement that sets the output encoding before the command: Codex sets PowerShell's output to UTF-8 itself (`UTF8_OUTPUT_PREFIX` in `codex-rs/shell-command/src/powershell.rs`), and the extra statement makes the line more than one plain command. Also note that Windows PowerShell 5.1 strips embedded double quotes from command-line arguments, so pass text containing `"` via `--file` and avoid double quotes in titles or search queries there.

The text must be UTF-8. A byte order mark at its start is dropped, and Windows line ends (CRLF) become LF. A document holds at most 8 MB.

## Commands

Options can go anywhere after the command, and `--tag x` is the same as `--tag=x`. Everything after `--` is an argument, even what starts with `--`. Lists show 20 documents, or as many as `--limit` asks for, up to 100.

### Finding documents

- `liubai list [--tag <tag>] [--limit <n>]`
  Documents, most recently changed first; with `--tag`, only those with that tag.
  Example: `liubai list --tag reading --limit 10`
- `liubai search <text> [--tag <tag>] [--limit <n>]`
  Documents whose title or text contains the text, ignoring case, as Liubai's sidebar filter finds them. All the words make one phrase.
  Example: `liubai search 'reading notes' --tag work`
- `liubai tags`
  Every tag in use, with the number of documents that have it.
  Example: `liubai tags`
- `liubai backlinks <id> [--limit <n>]`
  The documents that link to this one.
  Example: `liubai backlinks 0123abcd`
- `liubai resolve <title> [--limit <n>]`
  The documents that `[[title]]` leads to: none, one or several.
  Example: `liubai resolve 'Weekly report'`

### Reading

- `liubai read <id>`
  The whole document, front matter included, with its title, tags, revision and, for an opened file, its path.
  Example: `liubai read 0123abcd`

### Writing

- `liubai new [--title <title>] [--tag <tag>]... [--file <path>]`
  Creates a draft with the text, the title and the tags. Without `--title`, Liubai takes the title from the text, as it does for the user. The draft shows in the sidebar; what the user is looking at stays.
  Example: `liubai new --title 'Meeting notes' --tag work --file /tmp/liubai-note-<unique>.md`
- `liubai append <id> [--tag <tag>]... [--file <path>]`
  Adds the text at the end of the document, after a blank line. `--tag` also adds tags to its front matter.
  Example: `liubai append 0123abcd --tag reading --file /tmp/liubai-note-<unique>.md`
- `liubai write <id> --revision <n> [--file <path>]`
  Replaces the whole text of the document, front matter included. The revision is the one your latest `read` gave.
  Example: `liubai write 0123abcd --revision 7 --file /tmp/liubai-note-<unique>.md`

### Organizing

- `liubai rename <id> <title>`
  Gives a draft a new title, and changes the links `[[Old title]]` in other documents to `[[New title]]`. Opened files can't be renamed.
  Example: `liubai rename 0123abcd 'Weekly report'`
- `liubai tag <id> [--add <tag>]... [--remove <tag>]...`
  Adds and removes tags in the front matter.
  Example: `liubai tag 0123abcd --add reading --remove todo`
- `liubai delete <id>`
  As deleting in the sidebar does: a draft goes to Liubai's trash; an opened file leaves the sidebar, and the file stays on disk.
  Example: `liubai delete 0123abcd`

### Help

- `liubai skill` prints this guide.
- `liubai help` prints the usage of every command as JSON.

Neither needs Liubai to be running.

## Output

Every command but `skill` prints one line of JSON:

- success: `{"schemaVersion":1,"ok":true,"result":{…}}`, exit code 0;
- failure: `{"schemaVersion":1,"ok":false,"error":{"code":"…","message":"…"}}`, exit code 1 for `usage` and 2 for every other code.

Text is not escaped for HTML: Markdown's `<`, `>` and `&` come out as they are. The message is in the language of Liubai's interface; act on the code.

The results:

- `list`, `search`, `backlinks`, `resolve`: `{"items":[…],"total":…,"truncated":…}`. Each item has `id`, `title`, `tags`, `updated` (RFC 3339), `excerpt` and, for an opened file, `path`. `total` counts every match, and `truncated` says the list shows fewer. `backlinks` has a `status` when nothing can link to the document: `unnamed` when its title is not one a link can name, `ambiguous` when another document has the same title.
- `tags`: `{"tags":[{"name":…,"count":…}]}`.
- `read`: `id`, `title`, `tags`, `updated`, `revision`, `path` for an opened file, and `content`.
- `new`, `append`, `write`, `rename`, `tag`, `delete`: `id`, `title`, the new `revision`, and `change`, the change as Liubai keeps it for the user; a command that changed nothing has none. A `warning` says that an opened file could not be written to disk: tell the user. `rename` adds `links`: `updated` and `skipped` list the documents whose links changed and could not change, and a `note` says why no link changed: `unnamed`, `ambiguous` (another document had the old title too) or `invalid-name` (the new title can't be linked to).

## Errors

- `usage`: the command or its arguments are wrong. Fix them as the message says; `liubai help` lists every command.
- `not_found`: no document has this id; it may have been deleted. Find it again with `list`, `search` or `resolve`.
- `busy`: the user is typing in the document. Wait a few seconds and try again.
- `stale_revision`: the document changed after you read it. Read it again, and make your change again on the new text.
- `disk_changed`: the opened file was changed on disk by another program. Tell the user; don't try again.
- `cannot_rename_file`: opened files can't be renamed in Liubai. Tell the user.
- `title_taken`: another document has this title. Choose another title, or ask the user.
- `invalid`: the text, a title, a tag or the search text can't be used, for example because it is too long or not UTF-8. Fix it as the message says.
- `blocked`: your sandbox kept the command from reaching Liubai. Run the same command again outside the sandbox. In Codex, run it again with `sandbox_permissions: "require_escalated"`, a one-sentence `justification`, and `prefix_rule: ["<command path>"]`: the command's path alone, as your skill writes it, such as `["/Users/you/.local/bin/liubai"]`. Once the user chooses to always allow it, no liubai command asks again.
- `unavailable`: the command could not reach Liubai or open it. If you ran it in a sandbox, run it again outside the sandbox first: Liubai may not open from inside one. If it still fails, tell the user that Liubai could not be opened.
- `version_mismatch`: Liubai was updated while it ran. Ask the user to restart Liubai.
- `failed`: something else went wrong; the message says what.

After `failed` or `unavailable` from `new`, `append`, `write`, `rename`, `tag` or `delete`, the change may have been made all the same. Before you try again, check: `liubai read <id>`, or `liubai list` after `new`.

## Rules

- Read a document before you change it, and give `write` the `--revision` of your latest `read`.
- Append when adding is enough; rewrite only when the user's request needs it.
- Keep the user's formatting, front matter and links as they are.
- Change only what the user asked you to change.

Liubai records every change you make, and the user can undo each of them in Liubai's Settings › Agent.

[liubai:skill] end of guide
