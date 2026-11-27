# Keybindings

w9s follows k9s conventions. This page lists every planned binding and the milestone in which it arrives. Only M0 bindings work today.

## Focus rule

Keys do not fire while focus is in a text input, the terminal or the editor. For example, typing `j` in the filter box inserts the letter and does not move the cursor. `Esc` leaves the input and returns to table navigation.

## Reference

| Key | Action | Arrives | Works today |
|---|---|---|---|
| `:` | Command bar: resource kind, `ns`, `q`; `ctx` later | M0 (`:pods`, `:ns`); other kinds in M1 | Partly: `:pods` and `:ns` |
| `/` | Filter the current table (substring; `!` prefix inverts) | M0 | Yes |
| `j` `k` | Move down / up | M0 | Yes |
| `↑` `↓` | Move up / down | M0 | Yes |
| `g` `G` | Jump to top / bottom | M0 | Yes |
| `Ctrl-f` `Ctrl-b` | Page down / up | M0 | Yes |
| `Esc` | Go back; leave filter or command bar | M0 | Yes |
| `Enter` | Drill down (deployment, pods, containers) | M1 | No |
| `d` | Describe | M1 | No |
| `y` | YAML (Secrets masked) | M1 | No |
| `l` | Logs: follow, container picker | M1 | No |
| `p` | Previous logs | M1 | No |
| `0` | Switch to all namespaces | M1 | No |
| `1`-`9` | Namespace favourites | Not scheduled | No |
| `?` | Help overlay listing every binding | Not scheduled | No |
| `s` | Shell | M3 | No |
| `e` | Edit YAML | M3 | No |
| `Ctrl-d` | Delete, with typed confirmation | M3 | No |
| `Ctrl-k` | Kill (force delete) | M3 | No |

## Notes

- `s`, `e`, `Ctrl-d`, `Ctrl-k` and Secret reveal are gated by feature flags (`readOnly`, `exec`, `secretReveal`), step-up verification and audit logging. A disabled feature is refused by the backend, not only hidden in the UI.
- "Not scheduled" means the kickoff spec lists the key but does not assign it to a milestone. The milestone will be set when the feature is planned.
- `:ctx` (context switching) is mentioned in the spec as "later" and has no milestone.
