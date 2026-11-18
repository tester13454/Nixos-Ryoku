# Keyboard shortcuts and commands

Shortcuts are driven by `ai-overlay-cmd` (Electron's `globalShortcut` is a no-op
on Wayland). The CLI writes a JSON command to
`$XDG_RUNTIME_DIR/ai-overlay/command`, which the app watches. Bind in Hyprland:

```
bind = SUPER, H, exec, ai-overlay-cmd hide
bind = SUPER, S, exec, ai-overlay-cmd show
bind = SUPER, T, exec, ai-overlay-cmd toggle-stealth
bind = SUPER, A, exec, ai-overlay-cmd ask
bind = SUPER, V, exec, ai-overlay-cmd capture
bind = SUPER, G, exec, ai-overlay-cmd gallery
```

## Command list

| Command | Effect |
| --- | --- |
| `toggle-listening` (aliases `listen`, `listening`, `mic`) | Start/stop capture |
| `toggle-visibility` (`visible`, `visibility`) | Show/hide the overlay |
| `toggle-stealth` (`stealth`) | Toggle the Hyprland `noscreenshare` rule |
| `toggle-pill` (`pill`, `collapse`) | Hide the overlay (session keeps running) |
| `hide` / `show` | Hide/show the overlay |
| `capture` (`screenshot`, `region`) | Vision capture; accepts a `region` |
| `ask` (`prompt`, `answer`) | Ask a question; accepts `text` |
| `transcript` | Toggle the transcript view |
| `state` | Emit current state |
| `gallery` | Open the state gallery |
| `quit` | Quit the app |
| `clear-context` | Reset context, transcript, insight and answer |

## Arguments: text, JSON and region

`ai-overlay-cmd <cmd> [arg]`. A plain arg is sent as `text`; an arg beginning
with `{` is parsed as JSON and merged into the command object, so capture can
take a fixed region and ask can pass text explicitly:

```
ai-overlay-cmd ask 'what should I say?'
ai-overlay-cmd ask '{"text":"what should I say?"}'
ai-overlay-cmd capture '{"region":"0,0,100,100"}'
ai-overlay-cmd clear-context
ai-overlay-cmd quit
```

## Config file and in-app editor

`~/.config/ai-overlay/shortcuts.json` is read at startup and written by the
settings screen (Settings → Shortcuts). Overrides merge with the defaults:

```json
{ "hide": "SUPER,H", "show": "SUPER,S" }
```

The settings screen also has a "Copy Hyprland binds" button that generates the
`bind = ...` lines for your current table. There is no in-app key-recorder; the
actual key grabs stay in Hyprland.

## In-app keys (panel)

While the panel has focus:

| Keys | Effect |
| --- | --- |
| `Ctrl+Enter` | Copy the current answer / code |
| `Ctrl+Shift+Space` | Hide the overlay |
| `Ctrl+\` | Toggle hide/show |
| `Ctrl+Shift+S` | Toggle listening |
| `Escape` | Cancel end-confirm or close the menu |
| Menu open: `1`–`9` | Run the matching menu item |
| Menu open: `Tab` | Say next |
