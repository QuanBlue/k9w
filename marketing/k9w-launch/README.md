# k9w launch film: "Back asleep by 3:12"

1 phút 40 giây, 1920x1080, HyperFrames và GSAP. Cảnh phòng ngủ đang là hình vẽ, chờ thay bằng clip Google Flow; giọng đọc là giọng Kokoro (af_heart).

Ý tưởng: 3:07 sáng, vừa ngủ thì pod chết. Cách thông thường mất cả tiếng. Với k9w: bấm Ask AI trong Telegram, duyệt cách sửa trên điện thoại, 3:12 ngủ tiếp.

## Dựng và render

```bash
python3 build.py
npm run check
npm run render
```

Sửa `film.html` và `lines.json`, không sửa `index.html`. `build.py` (cần numpy, scipy, soundfile, ffprobe) đặt lại mọi cảnh, nhạc và phụ đề theo độ dài giọng đọc. Muốn đổi giọng: thay các file trong `assets/vo/` (giữ tên) rồi chạy lại. `voice.py` tạo giọng đọc bằng Kokoro. Phụ đề rời: `subs/*.srt` (Anh, Việt). Chuông và tiếng rung điện thoại do `phone.py` tổng hợp.

## Prompt Google

### Ảnh gốc (tạo trước, dùng làm ảnh tham chiếu cho cả 4 cảnh)

Gemini, tạo ảnh 16:9

```text
Photorealistic film still, 16:9. 3 AM in a small city apartment bedroom. A Vietnamese man in his early 30s, an engineer with a round friendly face and short wavy black hair, sleeps on his side under a burnt-orange blanket on the right half of the frame. A phone lies on a wooden nightstand at lower left. A window at upper left shows a dark skyline with a few lit windows and a thin moon. Warm orange city light falls across the room, everything else is near black. Empty dark wall at the top right for a title. Shallow depth of field, 35mm film look. No text, no logos.
```

### Cảnh A: vừa ngủ (0:00 đến 0:03)

Flow, 8 giây, giữ 3 giây đẹp nhất

```text
Very slow push-in. The engineer breathes slowly, fast asleep. A car's light slides across the ceiling. Sound: quiet room, distant city, slow breathing. Same bedroom, same person as the reference image. 3 AM, dark, a little warm orange city light through the window, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh B: điện thoại reo (0:03 đến 0:04)

Flow, 4 đến 6 giây

```text
Close-up of the nightstand. The phone lights up and vibrates, sliding a little on the wood; warm orange light spills over the blanket and the sleeping face behind it, out of focus. The eyes open. Sound: phone buzzing hard on wood. Same bedroom, same person as the reference image. 3 AM, dark, a little warm orange city light through the window, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh C: duyệt trên gối (chèn quanh 0:33 nếu muốn)

Flow, 6 giây

```text
Close-up. Still lying on the pillow, the engineer holds the phone above his face, lit softly by it, calm, taps once with a thumb, then a small relieved smile. The phone screen is never visible to camera. Same bedroom, same person as the reference image. 3 AM, dark, a little warm orange city light through the window, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh D: ngủ lại (1:31 đến 1:35)

Flow, 8 giây, giữ 3 giây

```text
The engineer puts the phone face down on the nightstand, pulls the blanket up and is asleep again within seconds. Slow pull-back. Sound: a long exhale, quiet room. Same bedroom, same person as the reference image. 3 AM, dark, a little warm orange city light through the window, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

## Bản dọc

`short.py` và `short.html` dựng bản dọc 1080x1920 (37 giây) từ cùng hình, giọng và bản quay: `python short.py`, rồi `npx hyperframes@0.10.15 render short --output renders/k9w-short.mp4`. Thêm `--full` (và `short-full.html`) thì ra bản dọc đủ tính năng, 1 phút 40 giây, trong `short-full/`. `--minute` thì ra bản khoảng 1 phút, trong `short-minute/`. Phụ đề rời: `subs/k9w-short*.srt`.

## Lời đọc

Chỉ dẫn giọng: Read like a tired but funny engineer telling a friend a story. Calm for the first line, then faster and more breathless until 'still digging.' Whisper 'Or. Stay in bed.' After that relaxed, confident, smiling, quick. Never sound like an advert. Say k9w as 'kay nine double-u'.

| Lúc | Câu |
|---|---|
| 0:00 | 3:07 AM. You're finally asleep. |
| 0:03 | Then your phone goes off. |
| 0:06 | Get up. |
| 0:07 | Find the laptop. |
| 0:09 | Wait for the VPN. |
| 0:10 | Which cluster? Which kubeconfig? Who has access? |
| 0:12 | An hour later, you're still digging. |
| 0:16 | Or. |
| 0:17 | Stay in bed. |
| 0:19 | This is k9w. Your cluster, in a browser tab. |
| 0:22 | The alert is already in Telegram. Tap, Ask AI. |
| 0:26 | It reads the logs, the config, the services. |
| 0:29 | And tells you exactly what broke. |
| 0:33 | The fix is ready. You approve it, from your pillow. |
| 0:38 | Fixed. It's 3:11. |
| 0:40 | On your phone tonight. On your PC tomorrow. |
| 0:44 | What's broken is already on top. |
| 0:47 | Ask the AI anything, right in k9w, |
| 0:53 | or from Telegram. Same question, same answer. |
| 0:58 | From OpenTelemetry and eBPF, |
| 1:01 | the traffic map shows who calls who, and where it breaks. |
| 1:06 | XRay it, and see everything it touches. |
| 1:10 | From Prometheus, VictoriaMetrics, or just metrics-server, |
| 1:13 | k9w sees what you reserve. |
| 1:16 | What you actually use. |
| 1:18 | And the right size. |
| 1:21 | No tools in the pod? Drop some in. |
| 1:27 | Read-only by default. Two-factor built in. Your RBAC decides. |
| 1:31 | And you? |
| 1:32 | Back asleep by 3:12. |
| 1:35 | k9w.dev. Free, and open source. |

## Không được nói sai

- AI, debug container và thao tác ghi đều phải bật mới có. Giữ dòng ghi chú ở cảnh AI: UI chụp với model giả lập.
- Không nói production-ready hay đã kiểm toán bảo mật. Giữ dòng "Not affiliated with k9s" và "Pre-1.0".
- Không để AI vẽ giao diện app: mọi màn hình trong phim là quay từ k9w thật trên cụm thật (`capture/README.md`). Số liệu của Traffic map và Right-size là mẫu, model của AI là kịch bản.
