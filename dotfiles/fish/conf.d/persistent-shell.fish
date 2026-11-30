# ~/.config/fish/conf.d/persistent-shell.fish — auto-attach every interactive
# shell to the persistent tmux hub (see ~/nixos/docs/PERSISTENT-SHELL.md).
#
# Sourced for EVERY fish start (conf.d runs before config.fish). The guard
# chain below means: interactive shell, tmux installed, not already inside
# tmux, no opt-out -> attach to (or create) the shared "main" session. Closing
# the terminal window then only detaches; all work keeps running server-side,
# and any other device (`ssh dramatis`) attaches to the same session.
#
# Opt out for a single raw terminal:  TMUX_HUB_OFF=1 kitty

# Attach/create the hub session "main" with its standard windows:
#   local = plain shell on this machine,  win = ssh-win (Windows shell, which
#   reconnects by itself when the peer reboots or the wifi drops).
function __tmux_hub_attach
    set -l hub main
    if not tmux has-session -t "$hub" 2>/dev/null
        tmux new-session -d -s "$hub" -n local
        if command -v ssh >/dev/null 2>&1
            tmux new-window -t "$hub" -n win "$HOME/.local/bin/ssh-win"
        end
        tmux select-window -t "$hub":local 2>/dev/null
    end
    exec tmux attach -t "$hub"
end

# Convenience wrappers (usable from inside tmux too).
function ta --description 'attach to the main hub session'
    tmux attach -t main
end
function tw --description 'jump to (or create) the win-pc window in the hub'
    if not tmux list-windows -t main -F '#{window_name}' 2>/dev/null | grep -qx win
        tmux new-window -t main -n win "$HOME/.local/bin/ssh-win"
    end
    tmux select-window -t main:win
end
function tl --description 'jump back to the local window in the hub'
    tmux select-window -t main:local
end
function ts --description 'switch hub session (fzf picker)'
    if not command -v fzf >/dev/null 2>&1
        tmux choose-tree -Zs
        return
    end
    set -l target (tmux list-sessions -F '#{session_name}' | fzf --reverse --prompt 'session> ')
    and tmux switch-client -t "$target"
end

if status is-interactive
    and command -v tmux >/dev/null 2>&1
    and not set -q TMUX
    and not set -q TMUX_HUB_OFF
    __tmux_hub_attach
end
