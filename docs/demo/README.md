# k9w walkthrough

![k9w demo: browsing a Kubernetes cluster from the keyboard](assets/demo.gif)

A short tour of k9w. The screenshots show demo data. The assistant screenshot uses a **scripted model server**, not a real model: it shows how the interface works, not the quality of a diagnosis. Press `?` in any view for its keys; the full list is in [keybindings.md](../keybindings.md).

Jump to: [Browse](#browse) · [Look inside](#look-inside) · [Change things](#change-things) · [Helm](#helm-releases) · [Assistant](#ai-assistant) · [Accounts and administration](#accounts-and-administration) · [Help and themes](#help-and-themes)

## Browse

![Pod list](../../site/img/pods.webp)

Any resource the cluster serves, custom resources included, as a live table. `j` / `k` move, `/` filters (`!` inverts), `Enter` drills down, `Esc` goes back. CPU and memory figures need metrics-server.

![Command bar with a suggestion](../../site/img/command.webp)

`:` opens the command bar: `:deploy`, `:svc kube-system`, `:ns`, `:ctx`. `Tab` accepts the suggestion.

## Look inside

![Describe view](../../site/img/describe.webp)

`d` describes an object with its events, `y` shows its YAML. Secret values are masked on the server.

![Log view](../../site/img/logs.webp)

`l` follows the logs of a pod or container, `p` shows the previous instance. `0`-`6` choose the time range.

![Shell in a container](../../site/img/shell.webp)

`s` opens a shell, on a server started with `--feature-exec`. `Ctrl-Shift-X` closes it.

## Change things

k9w is read-only unless the server runs with `--read-only=false`. With login on, each change also needs a recent two-factor code, and Kubernetes RBAC decides.

![YAML editor](../../site/img/editor.webp)

`e` edits the YAML; `Ctrl-s` applies it with server-side apply. Leaving with changes that were not applied asks first.

![Scale dialog](../../site/img/scale.webp)

`s` scales a deployment or statefulset, `r` restarts a rollout.

![Delete dialog](../../site/img/delete.webp)

`Ctrl-d` deletes, after you type the name.

## Helm releases

![Revision history of a Helm release](../../site/img/helm.webp)

`:helm` lists releases. From there: history, notes, manifest, values (`--feature-secret-reveal`), rollback and uninstall (`--read-only=false`).

## AI assistant

![AI assistant, captured with a scripted model server](../../site/img/ai.webp)

Off by default (`--feature-ai`). It reads the cluster with your own permissions and cannot write; a fix is a proposal that you confirm or reject. **Cluster data you can read is sent to the model provider you configure.** Press `a` for the panel or `:ai` for full screen. See [security.md](../security.md#ai-assistant).

## Accounts and administration

![Sign-in screen](../../site/img/login.webp)

Local and in-cluster mode have local accounts with a password and two-factor. Dev mode has no login.

![Admin console, users and groups](../../site/img/admin-users.webp)

`:admin` opens the console for members of `k9w:admin`: users, and in local mode their groups.

![Admin console, server settings](../../site/img/admin-settings.webp)

![Admin console, audit log](../../site/img/audit.webp)

Server settings and the audit log are available in local mode.

![Admin console, clusters](../../site/img/clusters.webp)

Admins add remote clusters; everyone switches between the ones they may use with `:ctx`.

## Help and themes

![Help overlay](../../site/img/help.webp)

`?` shows the keys of the current view.

![In-app user guide](../../site/img/guide.webp)

`:guide` opens the user guide, in English or Vietnamese.

![A light theme](../../site/img/theme-light.webp)

`:theme` previews and picks one of 43 themes.

## Try it

Follow the [quick start](../../README.md#quick-start).
