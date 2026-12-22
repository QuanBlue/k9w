# k9w launch film: "Still hot"

58 giây, 1920x1080, `index.html` (HyperFrames, GSAP). Đây là bản mẫu chuyển động: cảnh 1 và 10 đang là hình vẽ, chờ thay bằng clip Google Flow; chưa có giọng đọc.

Ý tưởng: nửa đêm, tô phở vừa ra thì pod chết. Sửa xong bằng k9w, phở vẫn nóng. Một dấu chấm dẫn mắt xuyên suốt: đèn báo trên điện thoại, dấu chấm của "No problem.", nút Confirm.

## Dựng và render

```bash
python3 ../k9w-ad/capture/synth_bgm.py assets/bgm/track.wav 53.5 32 34 44 48.4
npm run check
npm run render
```

Nhạc không commit, lệnh đầu tạo lại (cần numpy, scipy, soundfile). Nguồn hiệu ứng âm thanh: `assets/sfx/CREDITS.md`.

## Prompt Google

### Ảnh gốc (tạo trước, dùng làm ảnh tham chiếu cho cả 4 cảnh)

Gemini, tạo ảnh 16:9

```text
Photorealistic film still, 16:9. A Vietnamese engineer in their early 30s in a dark hoodie sits alone at a low metal table at a night street noodle stall. A steaming white bowl with blue rings, beef noodle soup, herbs and chopsticks sits on the right third of the frame. A phone lies face down on the table at center left. Left third is dark and empty for a title. One warm red-shaded lamp overhead, teal and red bokeh, shallow depth of field, 35mm film look. No text, no logos.
```

### Cảnh A: tô phở vừa ra (0:00 đến 0:03)

Flow, 8 giây, giữ 3 giây đẹp nhất

```text
Slow push-in. A hand sets the steaming bowl on the table, the engineer picks up chopsticks, relaxed, about to take the first bite. Steam curls through the lamp light. Sound: quiet street at night, sizzling wok, bowl touching metal. Same location, same bowl, same person as the reference image. Night street noodle stall in Vietnam, one warm red-shaded lamp overhead, soft teal and red bokeh behind, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh B: điện thoại rung (0:03 đến 0:05)

Flow, 4 đến 6 giây

```text
Extreme close-up at table height. The phone, face down, starts vibrating and slides a little; a red glow pulses from under its edge. Ripples tremble across the broth in the foreground. The chopsticks freeze mid-air, out of focus. Sound: phone buzzing hard on metal. Same location, same bowl, same person as the reference image. Night street noodle stall in Vietnam, one warm red-shaded lamp overhead, soft teal and red bokeh behind, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh C: bình tĩnh xử lý (chèn thêm giữa 0:31 và 0:39 nếu muốn)

Flow, 6 giây

```text
Medium close-up. The engineer looks down at the phone held low, face lit softly by its light, calm and focused, taps once with a thumb, then a small satisfied half smile. The phone screen is never visible to camera. Same location, same bowl, same person as the reference image. Night street noodle stall in Vietnam, one warm red-shaded lamp overhead, soft teal and red bokeh behind, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

### Cảnh D: vẫn còn nóng (0:48 đến 0:53)

Flow, 8 giây, giữ 4 giây

```text
The engineer puts the phone face down, pulls the bowl closer and takes a big happy slurp of noodles, steam still rising strongly. They close their eyes, content. Slow pull-back. Sound: a long slurp, street ambience. Same location, same bowl, same person as the reference image. Night street noodle stall in Vietnam, one warm red-shaded lamp overhead, soft teal and red bokeh behind, shallow depth of field, 35mm film look, natural handheld micro-movement. No text, no captions, no logos, no readable phone screen.
```

## Lời đọc

Chỉ dẫn giọng: Read like a tired but funny engineer telling a friend a story. Low, close to the mic, dry humour, real pauses. Never sound like an advert. Say k9w as 'kay nine double-u'.

| Lúc | Câu |
|---|---|
| 0:00 | Eleven forty-seven. Your noodles just arrived. |
| 0:06 | So did this. |
| 0:09 | No laptop. No VPN. No kubeconfig. |
| 0:12 | No problem. |
| 0:14 | This is k9w. Your cluster, in a browser tab. |
| 0:18 | See what's broken, first. |
| 0:24 | No tools in the pod? Drop some in. |
| 0:31 | The AI finds the cause. |
| 0:35 | You make the call. |
| 0:39 | Running. |
| 0:49 | And your noodles?  Still hot. |
| 0:53 | k9w dot dev. |

## Không được nói sai

- AI, debug container và thao tác ghi đều phải bật mới có. Giữ dòng ghi chú ở cảnh AI: UI chụp với model giả lập.
- Không nói production-ready hay đã kiểm toán bảo mật. Giữ dòng "Not affiliated with k9s" và "Pre-1.0".
- Không để AI vẽ giao diện app: mọi màn hình trong phim là ảnh chụp k9w hoặc dựng lại từ dữ liệu demo trong repo.
