# Footage v2 notes

Recorded with `marketing/k9w-ad/capture/record2.mjs` from the real app (1440x855 CSS px at 8/3, CDP screencast, jpeg q95),
3840x2280, constant 60 fps H.264 (`-crf 16 -preset slow -pix_fmt yuv420p`). `footage/` (v1) is untouched.

Per clip: `<name>.mp4`, `<name>.png` (contact sheet: a frame at each mark and the last frame) and `<name>.marks.json`:
`duration`, `marks [{at,label,box:{x,y,w,h},mouse:{x,y}}]`, `keys [{at,key}]` (typed strings are one entry with `start`/`end`; the 2FA code is logged as `<2FA code>`),
`speedups [{from,to,factor:4}]`. All times are seconds of the delivered clip. Boxes are CSS px in the 1440x855 viewport (from `boundingBox()`, clamped to the viewport);
`mouse` is the cursor position at the mark. `marks-summary.md` lists every mark with its box.

Every page has a cursor overlay (28 px white arrow, orange glow ring, 400 ms orange click ripple), moved along 25-step eased paths.
Marks are in sync with the video: a calibration clip (page inverts at a mark) showed the frame at the same time within 25 ms.

| clip | length | what happens |
|---|---|---|
| keys | 10.4 s | Overview, `:pods shop`, `/pay`, hover payments-sync (CrashLoopBackOff), `l` logs (2.5 s), Esc, Shift-X XRay (2.2 s) |
| overview | 5.8 s | `:overview`, mouse over the attention card, `1` opens it in full |
| rbac-denied | 9.4 s | demo-viewer: `:pods shop`, `/mailer`, hover, Ctrl-d, name typed, Enter, step-up (code sped up 4x), 403 toast held 2 s (box in the last mark) |
| stepup | 7.8 s | demo-editor: `:deploy shop`, `/worker`, hover, `s`, 3, Enter, "Verify it's you" (box), code (4x), "scaled" |
| can-i | 6.6 s | demo-viewer: `:can-i`, `/pod\|sec\|dep` (no secrets row) |
| can-i-editor | 7.1 s | same for demo-editor (has a secrets row) |
| access | 7.9 s | admin: `:admin`, click Clusters, click staging, `x`: its access table (box) |
| audit | 8.6 s | admin: `:admin audit`, hover the editor's scale row, `/delete`, hover the viewer's denied delete |
| ai | 13.6 s | dev + scripted model: `:pods shop`, `/pay`, hover, `:ai`, question typed, proposal card (held 1.5 s), mouse to Reject and click |

## Caveats

- **Speed-ups are small.** Nothing in the demo waits long: page loads and the scripted model answer in < 0.8 s, so only the typed 2FA code
  (forced 4x) is sped up: rbac-denied 6.67-6.81 s, stepup 5.74-5.86 s. All other `speedups` are empty. The recorder does the 4x for any wait > 0.8 s
  when it happens (it did once in a test run, a 17 s crash-loop wait, so the pod status is now awaited before the clip starts).
- **Frame rate.** At 3840x2280 the screencast delivers 7-24 frames/s while things move and nothing while the page is still (gaps up to 1-2 s).
  The mouse glide (about 0.5 s) therefore has a few distinct positions, not 60 fps of motion.
- **Lengths** over the targets: access 7.9 s (6-7), audit 8.6 s (5-6), can-i 6.6 / 7.1 s (5-6). The marks let the video trim them.
- **audit**: the log filter is a plain substring (no `a|b`, no user column), so no single filter shows both the denied delete and the editor's writes.
  The clip first shows the unfiltered log with the editor's `scale`/`restart` rows (hover on the scale row), then `/delete` leaves the viewer's denied delete.
- **overview / keys** (Overview part): the demo cluster is the shared test cluster, so it also lists other namespaces; their names are rewritten
  (`SHOTS_REWRITE`: jobs, qa, docs, archive, reports, batch, sandbox, legacy, demo-*, `w9s-` stripped). Every clip passed the FORBIDDEN text check
  (username, hostname, /home, w9s, e2e) at each mark and at the end.
- **rbac-denied / stepup** need sessions older than 15 minutes (saved by `record2.mjs prep`), otherwise no "Verify it's you" dialog appears.
  They end with the toast / "scaled" message still on screen (no clean-end check).
- **stepup** scaled shop/worker 2 -> 3; restored to 2 with `kubectl scale` afterwards. **ai** rejects the proposal; nothing in the cluster changed.
- The header's CPU/MEM history comes from a 7 minute warm-up (pulse.json), shorter than the 17 minutes of the screenshots, so those graphs are not full.
  Local mode (rbac-denied, stepup, can-i) shows "CPU n/a / no metrics" in the header; that is how local mode looks here.
- Demo environment: `capture-shots.sh down` was run; the demo namespaces, bindings and files are gone. Ports 8080/8081 and the owner's users files were not touched.
