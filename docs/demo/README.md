# k9w feature tour (M0)

![k9w demo: navigating, filtering, switching namespace, help](assets/demo.gif)

**Status: M0.** k9w currently does one thing: a live, virtualized pod list for a namespace, driven entirely from the keyboard. Everything on this page was captured from the **mock backend** (`web/mock/server.mjs`, ~10,000 simulated pods in `default`, plus a few small namespaces), not a real cluster. Pod names, statuses and restart counts are synthetic and change randomly as the mock emits updates.

Jump to: [Pod list](#pod-list) · [Filter](#filter) · [Command bar](#command-bar) · [Help](#help)

## Pod list

![Pod list](assets/screenshot-pods.png)

The default view is a pod table for the current namespace (`default` here, 10,000 rows). The table is virtualized, so only visible rows are in the DOM, and it stays live over a watch: rows are added, updated and removed as changes arrive. The header shows cluster, user, namespace, resource, connection state and the key hints.

- `j` / `k` (or arrows) move the selection, `g` / `G` jump to top / bottom, `Ctrl-f` / `Ctrl-b` page down / up.
- `w` toggles wide columns.

## Filter

![Filter active](assets/screenshot-filter.png)

Press `/` and type to filter rows as you type (here: `crash`). Prefix the text with `!` to invert the match (for example `!running` shows everything that is not running). The frame title shows `[shown/total]`. `Esc` clears the filter.

## Command bar

![Command bar](assets/screenshot-command.png)

Press `:` to open the command bar. M0 understands `:pods` and `:ns [name]`; `:ns` alone opens a namespace picker, and `:ns kube-system` switches directly. Pick a namespace in the list with `j`/`k` and `Enter`, or press `Esc` to dismiss.

## Help

![Help overlay](assets/screenshot-help.png)

Press `?` for the key reference overlay (generated from the same binding table the app uses). `Esc` or `?` closes it.

## How these were made

Mock server serving the built frontend (`K9W_MOCK_STATIC=web/dist K9W_MOCK_PODS=10000`), driven by Playwright/Chromium at 1280x800 (screenshots at 2x), with the GIF converted from the recorded video using ffmpeg palettegen/paletteuse.

Regenerate these images and `site/img/*.webp` with `node hack/capture-shots.mjs [docs|site|all]`; the header comment of that script lists the prerequisites (mock server on :8096 for these, a kind cluster with the demo `shop` namespace for the site images). It builds the GIF from captured frames with ImageMagick instead of ffmpeg.
