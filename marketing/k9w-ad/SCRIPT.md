# k9w: chiến lược quảng cáo và kịch bản video

Bản dựng: HyperFrames (`index.html` trong thư mục này), **4K 3840×2160, 60 fps, 2 phút 02 giây**.
Phần 2 (bản hero 2 phút) là kịch bản hiện hành; bản 60s cũ được giữ làm bản cắt ngắn.
Mọi con số lấy từ README và k9w.dev ngày 2026-12-06.

---

## Phần 1. Chiến lược quảng cáo

### 1.1 Mục tiêu

| Mục tiêu | Chỉ số (KPI) | Mức mong muốn sau 30 ngày |
|---|---|---|
| Nhận biết | Lượt xem video đủ 50%, lượt hiển thị | 50k lượt xem, tỉ lệ xem hết > 35% |
| Quan tâm | CTR từ video sang k9w.dev | > 1,5% (trả phí), > 4% (cộng đồng) |
| Dùng thử | Sao GitHub, lượt pull `ghcr.io/quanblue/k9w`, lượt `helm install` | +1.000 sao, +500 lượt pull |
| Cộng đồng | Issue, PR, bình luận chất lượng | 30 issue/PR từ người ngoài |

Đây là sản phẩm mã nguồn mở, nên đích đến là **cài thử và cho sao trên GitHub**, không phải mua hàng.
Mọi CTA đều dẫn về một hành động: mở k9w.dev, chép một dòng lệnh, chạy thử.

### 1.2 Khán giả

| Nhóm | Họ là ai | Nỗi đau | Thông điệp chạm đúng |
|---|---|---|---|
| A. Người dùng k9s | DevOps, SRE, kỹ sư on-call | Công cụ hay nhất nằm trong một cái terminal: không chia sẻ được, phải VPN, phải có kubeconfig, khó cho người khác xem cùng | "Vẫn phím đó, giờ trong một tab trình duyệt. Gửi link cho đồng đội là xong." |
| B. Trưởng nhóm Platform / Cloud | Người cấp quyền vào cụm cho cả công ty | Kubeconfig gửi qua chat, không biết ai làm gì, dashboard nặng nề | "Kubernetes RBAC quyết định, 2FA bắt buộc, có nhật ký audit, chỉ đọc mặc định." |
| C. Người khó tính về bảo mật, tự host | Security, ngân hàng, môi trường air-gap | Telemetry, CDN bên ngoài, database phải vận hành thêm | "Một binary. Không database, không CDN, không telemetry." |
| D. Developer ứng dụng (vòng ngoài) | Dev cần xem log, pod của dịch vụ mình | Không quen kubectl | "Click được, gõ phím càng nhanh. Có hướng dẫn trong app." |

Nhóm A là **mũi nhọn** (dễ chuyển đổi nhất, lan truyền mạnh nhất). Nhóm B là người **ra quyết định** triển khai cho cả đội. Video 60s nói với A trong 30 giây đầu và với B, C trong 30 giây sau.

### 1.3 Định vị

> **Với** kỹ sư vận hành Kubernetes đã yêu k9s,
> **k9w là** giao diện web điều khiển bằng bàn phím
> **giúp** cả đội dùng chung quy trình k9s trong một tab trình duyệt,
> **khác với** các dashboard nặng và dựa vào chuột,
> **vì** nó là một binary nhỏ, chỉ đọc mặc định, và để chính RBAC của Kubernetes quyết định quyền.

**Ý tưởng lớn (big idea):** *"Tốc độ của k9s. Phạm vi của trình duyệt."*
**Câu chốt tiếng Anh (dùng trong video):** *"The k9s workflow. In a browser tab."*
**Slogan phụ:** *"Fast for you. Safe for your team."*

### 1.4 Thứ bậc thông điệp

1. **Nhanh như k9s**: `:` `/` `Enter` `l` `shift-x`, không rời bàn phím.
2. **Thấy vấn đề trước**: trang Overview mở ra là thấy crash loop, OOM, pod pending.
3. **Phân quyền là của Kubernetes, không phải của k9w** (thông điệp chủ lực cho nhóm B, C):
   - Mỗi request chạy dưới danh tính của chính người dùng (impersonation `k9w:<tên>` + group), nên RBAC sẵn có của cụm quyết định. k9w chỉ có thể *thu hẹp*, không bao giờ *mở rộng* quyền.
   - Viewer bấm xoá thì chính API server từ chối, không phải nút bị ẩn.
   - Mỗi thao tác ghi đòi xác minh lại (mã TOTP mới hoặc passkey).
   - Bảng quyền theo từng cụm; cluster admin chỉ quản lý cụm của mình; mọi thao tác vào audit log.
   - Mặc định: chỉ đọc, shell tắt, Secret bị che.
4. **AI trực sự cố có rào chắn** (thông điệp chủ lực thứ hai, đang là chủ đề nóng):
   - Đọc với *quyền của bạn* (objects, events, logs, metrics, lịch sử Helm), chỉ GET, không shell.
   - Không tự sửa: đưa ra thẻ đề xuất với thay đổi thật, người dùng xác nhận hoặc từ chối.
   - Từ chối yêu cầu leo thang quyền, **do server chặn, không phải nhờ prompt**; không bao giờ đề xuất sửa Role, RoleBinding, webhook, token, kể cả với super-admin; mỗi lần từ chối được ghi audit.
   - Chạy được với model riêng trong mạng nội bộ (Ollama, vLLM), có token budget, tắt mặc định.
5. **Nhỏ đến mức quên nó tồn tại**: ảnh ~16 MB, ~41 MB RAM, 111 KB JS.

### 1.5 Bằng chứng (proof points) được phép dùng

- Ảnh container khoảng 16 MB (amd64), binary tĩnh 41 MB, JS ban đầu 111 KB gzip.
- Khoảng 41 MB RAM khi một người xem trang Overview (cụm kind 1 node, 39 pod).
- Benchmark cụm giả 200 node, 20.000 pod: một người xem toàn bộ pod dùng 83 MiB, pod mới hiện trong 0,2 s (p95).
- 43 theme, Apache-2.0, không database, không CDN, không telemetry.

### 1.6 Những điều KHÔNG được nói (rủi ro pháp lý và uy tín)

- Không nói "production-ready", "đã được kiểm toán bảo mật", "enterprise-grade": dự án đang ở giai đoạn đầu (v0.1), chưa có đánh giá bảo mật độc lập, mới thử trên kind.
- Không ngụ ý k9w là sản phẩm của k9s: luôn có dòng *"Inspired by k9s. Not affiliated with k9s."*
- Ảnh AI trong video được chụp với model giả lập: ghi chú nhỏ *"UI shown with a scripted model"*.
- Không gọi tên đối thủ (Lens, Headlamp, Rancher) trong quảng cáo trả phí. Dùng "heavy dashboards".
- Con số RAM luôn kèm điều kiện đo ("~41 MB, measured on kind").

### 1.7 Kênh phân phối và định dạng

| Kênh | Định dạng | Ghi chú |
|---|---|---|
| YouTube, k9w.dev (hero), README | 60s 16:9 (bản này) | Bản đầy đủ, có lồng tiếng |
| X / Twitter, LinkedIn | 30s 16:9 hoặc 1:1, phụ đề cứng | 80% xem không bật tiếng: chữ trên màn hình phải tự kể chuyện |
| Reddit r/kubernetes, r/devops, r/sre | 30s + bài viết kỹ thuật | Giọng khiêm tốn, kỹ thuật, nêu rõ giới hạn. Người dùng Reddit ghét quảng cáo bóng bẩy |
| Hacker News (Show HN) | Link GitHub + GIF demo | Không chạy video quảng cáo; viết "Show HN: k9w – the k9s workflow in a browser tab" |
| YouTube Shorts, TikTok, Reels | 15s 9:16 | Chỉ hook + bàn phím + CTA |
| Bumper YouTube | 6s | "3 AM. Prod down. `:pods` `/pay` `l`. Found it. k9w.dev" |
| CNCF Slack, KubeWeekly, DevOps Weekly | Link + GIF | Gửi kèm changelog |
| Cộng đồng Việt Nam (Viblo, nhóm Kubernetes VN, DevOps VN) | 60s có phụ đề tiếng Việt | Bài "Mình viết k9s cho trình duyệt" kể câu chuyện người làm |

### 1.8 Lịch tung ra (4 tuần)

| Tuần | Việc |
|---|---|
| T-1 | Teaser 6s: chỉ màn hình đen, chuông 3 giờ sáng, "Prod is down. You're on a train." |
| Tuần 1 (ra mắt) | Thứ Ba: Show HN + Reddit + X cùng ngày, 8h sáng giờ Mỹ (Đông). Ghim video 60s trên k9w.dev |
| Tuần 2 | Bản 30s cho LinkedIn nhắm nhóm B; bản 15s dọc cho Shorts |
| Tuần 3 | Chạy thử quảng cáo Reddit trả phí nhỏ (subreddit k8s/devops) với 2 hook A/B |
| Tuần 4 | Video "Under the hood" 2 phút: RBAC impersonation, vì sao không cần database. Đo, giữ hook thắng |

### 1.9 Thử nghiệm A/B cho 3 giây đầu

- **Hook A, "3 giờ sáng"**: chuông báo động, CrashLoopBackOff trên prod. (Cảm xúc, chạm nỗi đau on-call.)
- **Hook B, "Kubeconfig trong Slack"**: tin nhắn "ai gửi mình kubeconfig prod với?" (Chạm nỗi đau của trưởng nhóm, nhóm B.)
- **Hook C, "6 phím"**: chỉ có bàn phím và đồng hồ đếm "6 keystrokes to root cause". (Chạm sự tự hào của người dùng k9s.)

Chỉ số chọn hook thắng: tỉ lệ giữ chân ở giây thứ 3 và CTR.

---

## Phần 2. Kịch bản bản hero 2 phút (4K, 60 fps) — bản hiện hành

Cấu trúc 5 hồi: **Nỗi đau → Tốc độ → Phân quyền → AI → Bằng chứng + CTA**. Hai hồi giữa (phân quyền 41 s, AI 28 s) chiếm hơn nửa video, vì đó là hai lý do khiến trưởng nhóm Platform và đội bảo mật đồng ý triển khai cho cả công ty.
Cảnh "footage" là quay màn hình thật của k9w (cụm kind demo, AI chạy với model giả lập), không phải ảnh tĩnh.
Âm thanh: giọng đọc Kokoro `am_michael` (bản nháp, có thể thay bằng giọng HeyGen), nhạc synthwave tạo bằng MusicGen vào lúc lộ logo, hiệu ứng âm thanh từ thư viện của HyperFrames (giấy phép Pixabay).

| Hồi | Thời gian | Hình ảnh | Chữ trên màn hình | Lời đọc |
|---|---|---|---|---|
| 1 Nỗi đau | 0:00–0:05 | Đồng hồ 03:07, cảnh báo đỏ rung | `ALERT · prod-eu · payments-sync · CrashLoopBackOff` | *Three A.M. Payments are down.* |
| | 0:05–0:12 | Terminal tuôn lệnh kubectl, bong bóng "VPN again?", "Which context am I in?", "Can you share your screen?" | `Your best tool lives in one terminal. / Your team doesn't.` | *Your best tool lives in one terminal. Your team doesn't.* |
| | 0:12–0:17.5 | Vệt cam, logo k9w (beat drop) | `The k9s workflow. In a browser tab.` | *Meet k9w. The k9s workflow, in a browser tab.* |
| 2 Tốc độ | 0:17.5–0:33 | **Footage**: `:pods shop` → `/pay` → `l` → `shift-x`, phím bấm hiện bên dưới | keycap theo từng phím | *Same keys. Colon for anything. Slash to filter. L for logs. Shift-X to see everything it touches.* |
| | 0:33–0:39 | **Footage**: trang Overview | `Opens on what needs attention.` | *And it opens on what's broken, before you even ask.* |
| 3 Phân quyền | 0:39–0:51.5 | Sơ đồ động: alice (k9w:viewer) → k9w (impersonate `k9w:alice` + groups) → API server (RBAC của bạn) → ✓ get pods / ✗ delete pods | `k9w doesn't invent permissions. Kubernetes RBAC decides.` · `k9w can only narrow what Kubernetes allows, never widen it.` | *Now, the part your security team will love. k9w doesn't invent its own permissions. Every request runs as you, and Kubernetes RBAC decides.* |
| | 0:51.5–0:58.5 | **Footage**: demo-viewer xoá pod, API server trả về forbidden | `A viewer tries to delete a pod. The refusal comes from Kubernetes RBAC.` | *A viewer tries to delete a pod. Kubernetes says no.* |
| | 0:58.5–1:04.5 | **Footage**: demo-editor scale, hộp "Verify it's you", nhập mã | `Every write: prove it's you.` | *Every write asks you to prove it's you, with a code or a passkey.* |
| | 1:04.5–1:14 | **Footage**: bảng quyền theo cụm, rồi audit log | `Access per cluster.` · `Every action, audited.` | *Access is set per cluster, and every action lands in the audit log.* |
| | 1:14–1:20 | 6 dấu tích + khiên | `Secure by default. Not retrofitted.` | *Read-only, shell off, secrets masked. Until you say otherwise.* |
| 4 AI | 1:20–1:22.5 | Tiêu đề | `An on-call assistant. With guardrails.` · `off by default` | *Then there's the assistant.* |
| | 1:22.5–1:37 | **Footage**: hỏi "Why is payments-sync crash looping?", AI đọc từng bước, thẻ đề xuất | `It investigates with your permissions.` → `It proposes the exact change. You confirm or reject.` · ghi chú `UI shown with a scripted model` | *Ask why a pod is crash looping. It reads objects, events, logs and metrics, with your permissions, never more. When it finds the fix, it doesn't apply it. It proposes the exact change, and you decide.* |
| | 1:37–1:48 | 8 thẻ rào chắn: Reads only · You approve every fix · Refuses escalation (server-enforced) · Never touches RBAC · Your model · Secrets filtered · Token budgets · Audited | `An AI that can't touch prod.` + chú thích trung thực về dữ liệu gửi cho nhà cung cấp model | *It can't write. It refuses to escalate, enforced by the server, not a prompt. And it can run on your own model, inside your network.* |
| 5 Bằng chứng + CTA | 1:48–1:55 | 4 ô số chạy | `~16 MB · ~41 MB · 111 KB · 0` | *One small binary. No database. No telemetry.* |
| | 1:55–2:02 | Logo, `k9w.dev`, `helm install` tự gõ | `Fast for you. Safe for your team.` · `Inspired by k9s. Not affiliated. Early development (v0.1).` | *k9w. Fast for you. Safe for your team.* |

**Cắt từ bản 2 phút:** bản 60s = hồi 1 + hồi 2 (rút) + sơ đồ RBAC + footage viewer bị từ chối + thẻ đề xuất AI + CTA. Bản 30s cho LinkedIn nhắm trưởng nhóm: chỉ hồi 3 + 1 thẻ AI + CTA ("Give your whole team the cluster, without giving away the cluster").

---

## Phụ lục. Kịch bản 60 giây ban đầu (dùng làm bản cắt ngắn)

**Nhạc:** synthwave tối, nhịp 120 BPM (mỗi phách 0,5 s). Im lặng ở giây 0 đến 2, beat vào ở giây 12 (lộ diện logo). Mọi cú cắt rơi đúng phách.
**Giọng đọc:** nam hoặc nữ, trầm, bình tĩnh, kiểu kỹ sư kể chuyện, không kiểu bán hàng. Tiếng Anh, có phụ đề tiếng Việt cho bản VN.
**Màu:** nền `#08090a`, chữ `#f7f8f8`, cam thương hiệu `#ffa500`, xanh OK `#4ade80`, đỏ cảnh báo `#ff5c5c`. Chữ đơn cách (monospace) cho lệnh, sans-serif cho tiêu đề.

| # | Thời gian | Hình ảnh | Chữ trên màn hình | Lời đọc (VO) | Âm thanh |
|---|---|---|---|---|---|
| 1 | 0:00–0:05 | Màn hình đen. Đồng hồ **03:07** hiện ra. Thẻ cảnh báo đỏ trượt vào, rung nhẹ. | `03:07 AM` · `ALERT · prod-eu · payments-sync · CrashLoopBackOff` | *"Three AM. Payments are down."* | Tiếng chuông pager, tim đập |
| 2 | 0:05–0:12 | Terminal: các lệnh kubectl tuôn ra liên tục, chồng lên nhau. Các "bong bóng" bật lên: *VPN?*, *Which context am I in?*, *"Can you share your screen?"*. Cuối cảnh, tất cả mờ đi, câu chốt hiện ra. | `Your best tool lives in one terminal.` / `Your team doesn't.` | *"Your best tool lives in one terminal. Your team doesn't."* | Tiếng gõ phím dồn dập, nhiễu |
| 3 | 0:12–0:16 | Vệt cam quét ngang. Logo k9w bật lên (đàn hồi). | `k9w` · `The k9s workflow. In a browser tab.` | *"Meet k9w. The k9s workflow, in a browser tab."* | Beat drop |
| 4 | 0:16–0:28 | Khung trình duyệt `k9w.example.com`. Bốn ảnh chụp đổi nhau theo phách: command bar, danh sách pod, log, XRay. Phím bấm (keycap) bật lên ở dưới, đồng hồ đếm số phím. | Phím: `:pods` → `/payments` → `l` → `shift-x` · `6 keys → root cause` | *"Same keys. Colon for anything. Slash to filter. L for logs. Shift-X to see everything it touches."* | Tiếng phím cơ khí trên từng keycap |
| 5 | 0:28–0:34 | Ảnh Overview, zoom chậm (Ken Burns). | `Opens on what needs attention.` · `crash loops · OOM kills · pending pods · failing nodes` | *"It opens on what's broken, before you even ask."* | Nhạc nền |
| 6 | 0:34–0:43 | Danh sách kiểm 6 dòng, mỗi dòng tích xanh theo phách. Một tấm khiên cam ở bên phải. | `Secure by default. Not retrofitted.` · Read-only · Shell off · Secrets masked · 2FA / passkey · Kubernetes RBAC decides · Audit log | *"Read-only until you say otherwise. Two-factor on every account. And Kubernetes RBAC, not k9w, decides who sees what."* | "Tick" mỗi dòng |
| 7 | 0:43–0:50 | Bốn ô số liệu, số chạy từ 0 lên. | `~16 MB image` · `~41 MB RAM` · `111 KB JS` · `0 DB · 0 CDN · 0 telemetry` | *"One small binary. No database. No CDN. No telemetry."* | Whoosh nhẹ |
| 8 | 0:50–0:55 | Ảnh AI assistant, thẻ đề xuất được làm nổi. | `An AI that can't touch prod.` · `It proposes. You approve.` · chú thích nhỏ: `Off by default · UI shown with a scripted model` | *"And an AI that can investigate, but never write."* | |
| 9 | 0:55–1:00 | Logo, dòng lệnh `helm install` tự gõ, URL lớn. | `k9w.dev` · `Open source · Apache-2.0` · `★ github.com/QuanBlue/k9w` · chú thích: `Inspired by k9s. Not affiliated. Early development (v0.1).` | *"k9w. Fast for you. Safe for your team."* | Nhạc kết, im ở khung cuối |

### Phiên bản cắt ngắn

**30s (LinkedIn, X):** cảnh 1 (3s) → 3 (3s) → 4 (10s) → 6 (7s) → 7 (3s) → 9 (4s).
**15s dọc 9:16 (Shorts, Reels, TikTok):** cảnh 1 (2s) → 3 (2s) → 4 rút gọn còn `:pods` `/pay` `l` (6s) → 6 chỉ 3 dòng (3s) → 9 (2s).
**6s bumper:** `3 AM. Prod down.` → `:pods /pay l` → `Found it.` → `k9w.dev`.

### Tiêu đề và mô tả để đăng

- **YouTube:** *"k9w: the k9s workflow in a browser tab (open source Kubernetes UI)"*
- **X:** *"3 AM, prod is down, your laptop has no kubeconfig. k9w gives your team the k9s keys in a browser tab: read-only by default, RBAC decides, ~16 MB image. Open source → k9w.dev"*
- **Reddit:** *"I built a browser UI that keeps the k9s keyboard workflow (open source, read-only by default, impersonates users so RBAC decides)"*: thân bài nêu rõ giới hạn (v0.1, chưa audit, mới thử trên kind) và xin góp ý.

---

## Phần 3. Bản dựng HyperFrames

- `index.html`: 9 cảnh trên, đúng thời gian ở bảng trên. Ảnh chụp thật của k9w trong `assets/`.
- Chưa có nhạc và giọng đọc: thêm bằng skill `/media-use` của HyperFrames (TTS hoặc file thu âm), mỗi file là một `<audio id=...>` có `data-start`.
- Xem trước: `npx hyperframes preview` · kiểm tra: `npm run check` · xuất MP4: `npm run render` (cần FFmpeg) hoặc `npx hyperframes render --docker`.

### Render 4K 60 fps bằng GPU (Windows)

WSL không thấy GPU (không có `/dev/dri`), nên render chạy trên Windows: Chrome vẽ bằng Intel Arc, FFmpeg mã hoá bằng Intel QSV. Bản 131 s mất khoảng 13 phút.
Thư mục làm việc `E:\k9w-render` (ổ C: gần đầy): bản sao dự án ở `project\`, FFmpeg ở `tools\`, kết quả ở `out\`.

1. Chép `index.html` và `assets\` vào `E:\k9w-render\project` (robocopy).
2. Chạy `powershell -File E:\k9w-render\render-full.ps1`. Script này gọi `hyperframes render --fps 60 --quality delivery --gpu --browser-gpu -w 6 --frames-cache-dir E:\k9w-render\frames`, và trỏ npm cache, Chrome cache, TEMP sang E:.

Giọng đọc: `assets/vo/*.wav` (Kokoro `am_michael`). Nhạc: `capture/synth_bgm.py`. Footage: `capture/record.mjs` và `assets/footage/NOTES.md`.
