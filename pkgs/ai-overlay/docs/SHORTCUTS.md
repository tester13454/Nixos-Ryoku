# Keyboard shortcuts

Shortcuts are driven by `ai-overlay-cmd` (Electron's globalShortcut is a no-op
on Wayland). Bind in Hyprland:

```
bind = SUPER, H, exec, ai-overlay-cmd hide
bind = SUPER, S, exec, ai-overlay-cmd show
bind = SUPER, T, exec, ai-overlay-cmd toggle-stealth
bind = SUPER, A, exec, ai-overlay-cmd ask
bind = SUPER, V, exec, ai-overlay-cmd capture
bind = SUPER, G, exec, ai-overlay-cmd gallery
```

Optional config file: `~/.config/ai-overlay/shortcuts.json` (not yet read by
the app; reserved for future in-app customization). Format:

```json
{ "hide": "SUPER,H", "show": "SUPER,S" }
```
