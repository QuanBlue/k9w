# k9w launch film: "Still hot"

1 phút 37 giây, 1920x1080, HyperFrames và GSAP. Cảnh tô phở đang là hình vẽ, chờ thay bằng clip Google Flow; giọng đọc là giọng máy nháp.

Ý tưởng: nửa đêm, tô phở vừa ra thì pod chết. Sửa xong bằng k9w, phở vẫn nóng. Trước khi có k9w: cắt dồn, nhịp tim nhanh dần, không nhấp nháy, rồi im bặt. Có k9w: nhạc bung, mỗi câu một tính năng.

## Dựng và render

```bash
python3 build.py
npm run check
npm run render
```

Sửa `film.html` và `lines.json`, không sửa `index.html`. `build.py` (cần numpy, scipy, soundfile, ffprobe) đặt lại mọi cảnh, nhạc và phụ đề theo độ dài giọng đọc. Muốn đổi giọng: thay các file trong `assets/vo/` (giữ tên) rồi chạy lại. `voice.py` tạo giọng nháp bằng Kokoro. Phụ đề rời: `subs/*.srt` (Anh, Việt). Nguồn hiệu ứng âm thanh: `assets/sfx/CREDITS.md`.

## Prompt Google

### Ảnh gốc (tạo trước, dùng làm ảnh tham chiếu cho cả 4 cảnh)

Gemini, tạo ảnh 16:9

```text
Photorealistic film still, 16:9. A Vietnamese engineer in their early 30s in a dark hoodie sits alone at a low metal table at a night street noodle stall. A steaming white bowl with blue rings, beef noodle soup, herbs and chopsticks sits on the right third of the frame. A phone lies face up with its screen off on the table at center left. Left third is dark and empty for a title. One warm red-shaded lamp overhead, teal and red bokeh, shallow depth of field, 35mm film look. No text, no logos.
```

### Cảnh A: tô phở vừa ra (0:00 đến 0:04)

Flow, 8 giây, giữ 4 giây đẹp nhất

```text
Slow push-in. A hand sets the steaming bowl on the table, the engineer picks up chopsticks, relaxed, about to take the first bite. Steam curls through the lamp light. Sound: quiet street at night, sizzling wok, bowl touching metal. Same location, same bowl, same person as the reference image. Night street noodle stall in Vietnam, one warm red-shaded lamp overhead, soft teal and red bokeh behind, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh B: điện thoại rung (0:04 đến 0:05)

Flow, 4 đến 6 giây

```text
Extreme close-up at table height. The phone lies face up, screen turned away from camera, lights up and starts vibrating, sliding a little; warm red light spills onto the table. Ripples tremble across the broth in the foreground. The chopsticks freeze mid-air, out of focus. Sound: phone buzzing hard on metal. Same location, same bowl, same person as the reference image. Night street noodle stall in Vietnam, one warm red-shaded lamp overhead, soft teal and red bokeh behind, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh C: bình tĩnh xử lý (chèn quanh 0:47 nếu muốn)

Flow, 6 giây

```text
Medium close-up. The engineer looks down at the phone held low, face lit softly by its light, calm and focused, taps once with a thumb, then a small satisfied half smile. The phone screen is never visible to camera. Same location, same bowl, same person as the reference image. Night street noodle stall in Vietnam, one warm red-shaded lamp overhead, soft teal and red bokeh behind, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh D: vẫn còn nóng (1:26 đến 1:29)

Flow, 8 giây, giữ 4 giây

```text
The engineer puts the phone face down, pulls the bowl closer and takes a big happy slurp of noodles, steam still rising strongly. They close their eyes, content. Slow pull-back. Sound: a long slurp, street ambience. Same location, same bowl, same person as the reference image. Night street noodle stall in Vietnam, one warm red-shaded lamp overhead, soft teal and red bokeh behind, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

## Lời đọc

Chỉ dẫn giọng: Read like a tired but funny engineer telling a friend a story. Calm for the first line, then faster and more breathless until 'getting cold!'. Whisper 'Breathe.' After that relaxed, confident, smiling, quick. Never sound like an advert. Say k9w as 'kay nine double-u'.

| Lúc | Câu |
|---|---|
| 0:00 | 11:47 PM. Your noodles just arrived. |
| 0:04 | Then your phone goes off. |
| 0:07 | Payments are down. |
| 0:08 | Your laptop is at home. |
| 0:09 | The VPN won't connect. |
| 0:11 | Which cluster? Which kubeconfig? Who has access? |
| 0:13 | Everyone is asking. And your noodles are getting cold! |
| 0:16 | Breathe. |
| 0:17 | Open a tab. |
| 0:18 | This is k9w. Your whole cluster, right in the browser. |
| 0:22 | It fits your laptop, your tablet, and the phone in your pocket. |
| 0:27 | What's broken is already on top. |
| 0:30 | XRay it, and see everything it touches. |
| 0:33 | There. That one config. |
| 0:35 | Ask the AI what went wrong. |
| 0:37 | It digs through the logs, the config, the services. |
| 0:41 | It finds the root cause: one wrong address. |
| 0:45 | It even writes the fix. |
| 0:47 | But nothing changes until you say yes. |
| 0:51 | And, we're back. |
| 0:52 | But that's just one night. |
| 0:54 | You reserve this much CPU. |
| 0:56 | You actually use this much. |
| 0:59 | k9w shows you the right size. |
| 1:02 | Debug pods that don't even have a shell. |
| 1:05 | Work in several terminals, side by side. |
| 1:08 | See every Helm release, and roll it back. |
| 1:11 | Send each alert to the right team. |
| 1:13 | See who changed what, and when. |
| 1:16 | Follow the logs of a whole deployment. |
| 1:18 | And switch clusters without leaving the tab. |
| 1:21 | Read-only by default. Two-factor built in. Your RBAC decides. |
| 1:26 | And your noodles? |
| 1:27 | Still hot. |
| 1:29 | k9w.dev. Open source, and ready when you are. |

## Không được nói sai

- AI, debug container và thao tác ghi đều phải bật mới có. Giữ dòng ghi chú ở cảnh AI: UI chụp với model giả lập.
- Không nói production-ready hay đã kiểm toán bảo mật. Giữ dòng "Not affiliated with k9s" và "Pre-1.0".
- Không để AI vẽ giao diện app: mọi màn hình trong phim là ảnh chụp k9w, hoặc dựng lại theo UI với dữ liệu mẫu. Số liệu ở cảnh Right-size, log, danh sách cụm và Change history là mẫu.
