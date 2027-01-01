<p align="center">
  <img src="resources/icon.png" width="128" height="128" alt="Tea icon">
</p>

<h1 align="center">Tea</h1>

<p align="center">A small, fast code editor written in Go, based on Mayoi. It draws a native UI on the GPU with
<a href="https://github.com/egoist/mygo">MyGo</a>, with no webview and no Electron, and the packaged app is about 18 MB.</p>

Tea is a fork of [Mayoi](https://github.com/sorrycc/Mayoi), originally created by chencheng (sorrycc). Tea builds on Mayoi's source code and is maintained independently. See [LICENSE](LICENSE) for the original copyright notice and MIT license.

![Tea AI Chat](https://github.com/user-attachments/assets/d94b06c1-5e06-4542-9790-299e675891e9)

## What's new in Tea

- **AI Chat:** Open an ACP-powered chat pane beside the workspace, with support for multiple providers such as OpenCode, Crush and Pi ACP.
- **AI agent controls:** Select provider, model and thinking level, with loading states, searchable/scrollable model selection and per-provider defaults.
- **AI agent activity:** Follow thinking, messages, plans, file reads/edits, command execution and summaries, with automatic scrolling while the agent works. Approve or reject tool permission requests in chat.
- **AI conversation editing:** Edit a sent message and regenerate the conversation from that point.
- **AI Chat sessions:** Save conversation history locally, switch between workspace sessions and resume sessions supported by the agent.
- **Inline Transform:** Select code and press `Ctrl+I` to preview and apply a transformation using an ACP agent.
- **AI change previews:** View file edits as unified diff cards showing only changed hunks and nearby context, plus command output in terminal-style cards.
- **AI file context:** Attach workspace files with `@`, add editor selections from any workspace project to AI Chat as `@file (line:line)` chips, and keep selected ranges as request scope.
- **Ayu Mirage:** Updated to Zed's color palette based on [EnhancedJax/vscode-ayu-zed](https://github.com/EnhancedJax/vscode-ayu-zed).
- **Language servers:** Automatically install missing plugin language servers using npm, or pnpm when available.
- **Svelte:** Bundled language server support for Svelte and SvelteKit files.
- **TypeScript:** Start the built-in TypeScript 7 language server automatically when the workspace has no TypeScript installation.
- **Debugger:** Set persistent breakpoints, control execution, inspect the call stack and explore variable values.
- **Call hierarchy:** Explore incoming and outgoing calls from the editor.
- **Rename All:** Preview symbol changes across files, apply them and reset unchanged buffers.
- **Git change blocks:** Stage or restore individual changes and unstage individual staged changes.
- **Outline:** Navigate symbols in the active editor from the Explorer's collapsible Outline section, with selection highlighting and a draggable divider.
- **Multi-root workspaces:** Open multiple project folders in one workspace, save or reopen them using `.tea-workspace` files, and choose a project in Source Control.

## Features

- **Editor:** tabs, Chroma syntax highlighting, indent guides, sticky scroll, breadcrumbs and word wrap
- **Smart editing:** auto-indent, auto-closing brackets and quotes, line commands, and per-tab undo
- **Vim mode:** normal, insert and visual modes, with motions, operators, text objects, counts and `.`, registers,
  macros, marks, search, and `:` commands as `:s`, `:g` and `:normal`
- **Columns:** split the editor side by side or stacked, and drag tabs between columns
- **Explorer:** a live file tree that follows the disk and dims Git-ignored files
- **Quick open:** fuzzy file search, go to line (`:42`), go to symbol (`@`) and a command palette (`>`, ⇧⌘P)
- **Find and replace:** case, whole-word and regex matching, searched in the background in large files
- **Search:** find and replace across the folder's files (⇧⌘F, ⇧⌘H), with files to include and exclude, and a
  preview of each replacement
- **Git:** a source control view to stage, commit, amend, undo, pull and push, every change in one diff, folded
  around the changes, inline or side by side, a graph of the commits with their branches and tags, each with its own
  diff, gutter marks that revert or stage a change, branches and blame
- **GitHub:** a sidebar view of the issues and pull requests open, issues read and commented on in tabs, a pull
  request's conversation, changes, commits and checks in one tab, reviewed and merged from there, **Work on
  Issue** that hands an issue to an agent in a worktree of its own, and review threads sent to an agent as notes
- **Terminal:** Ghostty's emulator (libghostty-vt), in the bottom panel, at a side of the window, or in a tab
- **Remote SSH:** open a folder on another machine with the system's `ssh`, nothing installed there: the Explorer,
  search, Git and terminals run on the host, and its ports forward to this machine
- **Image viewer:** PNG, JPEG, GIF, WebP and BMP
- **Previews:** a live preview of Markdown, SVG and Mermaid beside the source (⇧⌘V), with the Markdown's Mermaid
  blocks drawn as diagrams and its LaTeX math as formulas
- **Windows:** a window per folder or every folder in one window as project tabs, a welcome page with the recent
  folders and hosts, Open Recent (⌃R), and a `mayoi` shell command that opens files at a line, compares them, waits
  for them to close and runs any command
- **Themes:** light and dark, The Matrix with digital rain and the White Rabbit, Purple Gold, the Halloween themes
  Jack-o'-Lantern, Witch's Brew and Blood Moon, GTA VI with wanted stars, and Claude, Qoder, Grok Bot and Cursor, each in light and dark
- **Auto save,** and every window reopened as you left it, with its columns, tabs and carets
- **Settings:** a settings window with search and a keyboard shortcuts editor, over JSON files applied as you save
  them, with the code's and the terminal's fonts, weight, ligatures and line height, keyboard shortcuts in VS Code's
  format, and a folder's own settings in `.mayoi/settings.json` (see [docs/SETTINGS.md](docs/SETTINGS.md))
- **AI commit messages:** write commit messages from changes using a separately configured ACP provider and model
- **Settings sync:** sign in with GitHub or Google, and your settings and keyboard shortcuts follow you between machines
- **Plugins:** JavaScript or TypeScript with no build step, run in Mayoi's own engine: commands, views, previews,
  formatters, diagnostics, themes, snippets and language servers, on SSH folders too (see [docs/PLUGINS.md](docs/PLUGINS.md))

See [docs/FEATURES.md](docs/FEATURES.md) for the details, [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for a tour of the
source and how fast it runs, and [CONTRIBUTING.md](CONTRIBUTING.md) to build, test and release Mayoi.

## AI Chat with ACP

Tea connects AI Chat to agents using the Agent Client Protocol (ACP). Install the agents you want to use and make sure their commands are available on your `PATH`. Pi ACP's example also requires Node.js and `npx`; `npx` may download the package when it runs. Follow each agent's setup and authentication instructions before connecting.

Add agent definitions to your **user** `settings.json` (not a folder's `.mayoi/settings.json`). For example:

```json
{
  "agent_acp": {
    "Crush": {
      "type": "custom",
      "command": "crush",
      "args": ["acp"],
      "env": {}
    },
    "OpenCode": {
      "type": "custom",
      "command": "opencode",
      "args": ["acp"],
      "env": {}
    },
    "Pi ACP": {
      "type": "custom",
      "command": "npx",
      "args": ["-y", "@geohar/pi-acp"],
      "env": {}
    }
  }
}
```

If `settings.json` already contains settings, add `agent_acp` inside the existing JSON object rather than replacing the file. Configure only the agents you need, then open AI Chat and select a provider. You can also choose a default provider in **Settings → AI**. See [ACP agent settings](docs/SETTINGS.md#acp-agents) for more options.

Settings are stored as plaintext; avoid putting credentials in `env`. Use the agent's secure credential mechanism instead.

## Tour

<table>
  <tr>
    <td width="50%"><b>Columns</b>: split the editor and drag tabs between columns<br>
      <a href="docs/screenshots/columns.png"><img alt="Two columns of Go source" src="docs/screenshots/columns.png"></a></td>
    <td width="50%"><b>Vim mode</b>: motions, operators, text objects and visual mode<br>
      <a href="docs/screenshots/vim-visual.png"><img alt="Lines selected in Vim's visual mode" src="docs/screenshots/vim-visual.png"></a></td>
  </tr>
  <tr>
    <td><b>Peek a change</b>: click a gutter mark to see the lines at HEAD, then revert or stage them<br>
      <a href="docs/screenshots/change-peek.png"><img alt="A change peeked from the gutter" src="docs/screenshots/change-peek.png"></a></td>
    <td><b>Side-by-side diff</b>: every change in one tab, with changed words tinted<br>
      <a href="docs/screenshots/scm-diff-split.png"><img alt="Source control with a side-by-side diff" src="docs/screenshots/scm-diff-split.png"></a></td>
  </tr>
  <tr>
    <td><b>Commit graph</b>: branches, tags and merges, and each commit's changes in a tab<br>
      <a href="docs/screenshots/commits.png"><img alt="The commit graph and a commit's diff" src="docs/screenshots/commits.png"></a></td>
    <td><b>Markdown preview</b>: live beside the source<br>
      <a href="docs/screenshots/markdown-preview.png"><img alt="A Markdown file and its preview" src="docs/screenshots/markdown-preview.png"></a></td>
  </tr>
  <tr>
    <td><b>Terminal</b>: Ghostty's emulator in the panel or, here, in a tab<br>
      <a href="docs/screenshots/terminal-tab.png"><img alt="A terminal in a column beside the code" src="docs/screenshots/terminal-tab.png"></a></td>
    <td><b>Command palette</b>: every command by name, with its shortcut<br>
      <a href="docs/screenshots/command-palette.png"><img alt="The command palette" src="docs/screenshots/command-palette.png"></a></td>
  </tr>
  <tr>
    <td><b>Search in files</b>: as you type, with each match in context<br>
      <a href="docs/screenshots/search.png"><img alt="Search across the folder's files" src="docs/screenshots/search.png"></a></td>
    <td><b>Project tabs</b>: every folder in one window, on a rail<br>
      <a href="docs/screenshots/project-tabs.png"><img alt="Projects on a rail at the left of the window" src="docs/screenshots/project-tabs.png"></a></td>
  </tr>
  <tr>
    <td><b>Remote SSH</b>: the Explorer, Git, search and terminals on the host, and its ports here<br>
      <a href="docs/screenshots/remote-window.png"><img alt="A folder open on an SSH host" src="docs/screenshots/remote-window.png"></a></td>
    <td><b>The Matrix</b>: one of the themes, with the whole window in the code's font<br>
      <a href="docs/screenshots/theme-matrix.png"><img alt="The Matrix theme" src="docs/screenshots/theme-matrix.png"></a></td>
  </tr>
</table>

## Installation

### macOS

Requires macOS 13 or later. Download the DMG for your architecture from
[Tea releases](https://github.com/wid4t/tea/releases/latest) and drag **Tea** to Applications.

Tea builds are not signed with an Apple Developer ID or notarized, so macOS may block them. Only open a build you
trust; see [Apple's instructions for opening an app from an unidentified developer](https://support.apple.com/guide/mac-help/open-a-mac-app-from-an-unidentified-developer-mh40616/mac).
The existing Homebrew cask installs upstream Mayoi, not Tea.

### Linux

Requires GTK 3, such as on Ubuntu 22.04 or later. Download a package for your architecture from
[Tea releases](https://github.com/wid4t/tea/releases/latest).

### Windows

Download the installer for your architecture from [Tea releases](https://github.com/wid4t/tea/releases/latest).

Automatic updates are not configured. Download new versions from the releases page.

### Build from source

Requires Go 1.27 or later; Linux also needs GTK 3. From the repository:

```sh
go run ./cmd/tea ~/some/project    # open a folder or a file
go tool mygo build                   # build the application and distributable package
```

On Windows, run `scripts\build-windows.bat` to build `build\tea.exe` without
an extra console window. If building directly, use:

```powershell
go build -ldflags="-H=windowsgui" -o .\build\tea.exe .\cmd\tea
```

Plain `go build` produces a console application on Windows.

See [CONTRIBUTING.md](CONTRIBUTING.md) for development and testing.

## Keyboard shortcuts

| Shortcut                  | Action                                                  |
| ------------------------- | ------------------------------------------------------- |
| ⌘P / ⇧⌘O / ⌃G             | Quick open / go to symbol / go to line                  |
| F12 or ⌘-click / ⌃- / ⌃⇧- | Go to definition / go back / go forward                 |
| ⌘K ⌘I                     | Show hover; again to scroll it with the arrows          |
| ⌘F / ⌥⌘F / ⌘G             | Find / replace / next match                             |
| ⇧⌘F / ⇧⌘H                 | Find in files / replace in files                        |
| ⌘S / ⇧⌘S / ⌥⌘S            | Save / save as / save all                               |
| ⌘O / ⌥⌘O / ⌃R             | Open folder / open folder in a new window / open recent |
| ⌘N / ⌘W / ⌘1…9 / ⌃Tab     | New file / close tab / go to tab / next tab             |
| ⇧⌘] / ⇧⌘[ / ⌃⌘1…9         | Next / previous / go to project, with project tabs      |
| ⌘\\ / ⌥⌘→ / ⌥⌘←           | Split right / next column / previous column             |
| ⌘B / ⌃\` / ⌃⇧\`           | Toggle sidebar / toggle terminal panel / new terminal   |
| ⌘Z / ⇧⌘Z                  | Undo / redo                                             |
| Tab / ⇧Tab, ⌘] / ⌘[       | Indent / outdent                                        |
| ⌘/                        | Toggle line comment                                     |
| ⌥↑ / ⌥↓, ⇧⌥↑ / ⇧⌥↓        | Move line / copy line                                   |
| ⇧⌘K / ⌘↵ / ⇧⌘↵            | Delete line / insert line below / insert line above     |
| ⌘L / ⇧⌘\\                 | Select line / go to bracket                             |
| ⌘= / ⌘- / ⌘0              | Zoom the whole window in / out / reset                  |
| ⇧⌘V                       | Toggle SVG preview                                      |
| ⌥Z                        | Toggle word wrap for the current tab                    |

## Privacy

Mayoi sends an anonymous count once a day and on each update, with only its version and system. Set `usageStats` to
`false` to turn it off. Crash reports are sent only when you say so. See [docs/PRIVACY.md](docs/PRIVACY.md).

## License

[MIT](LICENSE)
