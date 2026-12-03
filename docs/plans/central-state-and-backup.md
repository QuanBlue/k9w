# Plan: Trạng thái tập trung, hội thoại AI bền vững, backup/restore

Ngày: 2026-12-01. Trạng thái (2026-12-02): **P1–P5 xong và đã vào master; P6 phần tài liệu xong, audit bảo mật run-3 đang chạy riêng**. Các câu hỏi ở mục 7 đã chốt.
Thay thế một phần nhánh `feat/w3-ha` (chưa merge) và sửa ADR 0008 (hội thoại chỉ trong RAM).

## 0. Quyết định đã chốt (2026-12-01)

| # | Câu hỏi | Chốt |
|---|---|---|
| D1 | Nơi lưu tập trung thống kê và hạn mức AI | **Object Kubernetes** (Secret trong namespace của k9w), không database |
| D2 | Audit trong màn admin | **webhook/stdout** gửi ra hệ thống log ngoài; k9w không lưu audit tập trung |
| D3 | Hội thoại AI | **Lưu tập trung, có mã hoá**, restart không mất |
| D4 | Sao lưu | **Export/Import** trên màn admin và CLI `k9w backup` / `k9w restore`, file mã hoá bằng passphrase, gồm toàn bộ trạng thái + values tham khảo, import kiểm phiên bản và đủ bộ trước khi ghi |
| D5 | Sao lưu ra ngoài | **Tuỳ chọn** đẩy lên object storage |

Nguyên tắc chung: **admin chỉ thấy một bộ số liệu tổng; không có số liệu theo pod; restart, rollout, đổi tên pod không làm mất gì** (ngoại trừ tối đa vài chục giây số đếm chưa kịp đẩy lên của pod chết đột ngột).

## 1. Hiện trạng (đã đọc code)

| Trạng thái | In-cluster hiện nay | Local mode | Restart | Nhiều replica (`feat/w3-ha`) |
|---|---|---|---|---|
| Users, nhóm, TOTP, passkey, revocation | Secret `k9w-users` | `users.json` | giữ | dùng chung |
| Khoá ứng dụng (TOTP, session, CSRF, AI, integrity) | Secret `k9w-keys` | file keys trong data dir | giữ | dùng chung |
| Cấu hình AI, API key (mã hoá bằng `ai-key`) | Secret `k9w-ai` | `ai.json` | giữ | đọc lại mỗi 4 s |
| Cluster từ xa, bảng quyền | Secret `k9w-clusters` | `clusters.json` | giữ | đọc lại mỗi 4 s |
| Cài đặt admin | chỉ đọc (Helm values) | `settings.json` | giữ | — |
| Khoá đăng nhập, hoạt động phiên | RAM | RAM | **mất** | Secret `k9w-logins`, `k9w-activity` |
| Thống kê (Statistics) | RAM + `stats.json` nếu bật PVC (mặc định **tắt**) | `stats.json` | **mất** nếu không PVC | mỗi pod một file, cộng 32 file mới nhất → **rơi số liệu theo thời gian** |
| Hạn mức AI (req/phút, token/ngày) | RAM | RAM | **reset về 0** | **mỗi pod đếm riêng → N lần hạn mức** |
| Hội thoại AI | RAM, tối đa 100 × 1 MiB, bỏ sau 30 phút không dùng | RAM | **mất** | mỗi pod riêng |
| Token port-forward, challenge passkey | RAM | RAM | mất (chấp nhận, ngắn hạn) | **request sang pod khác lỗi** |
| Audit | stdout (+ ring 5000 trong RAM) | `audit.jsonl` + stdout | ring mất | webhook mới |

Chart tạo sẵn các Secret và Role chỉ cho `get, update` theo `resourceNames`. Kế hoạch giữ nguyên kiểu này: **mọi Secret mới đều tạo sẵn bằng chart, k9w không cần quyền `create`/`delete` Secret**.

## 2. Thiết kế: thống kê và hạn mức AI tập trung (D1)

**Thống kê** — Secret `k9w-stats`:
- Dữ liệu giữ nguyên cấu trúc hiện tại của `internal/stats` (48 bucket giờ + 90 bucket ngày, giới hạn số user/model, phần dư vào `other`). Thường < 100 KiB; trần cứng 900 KiB (nén gzip trước khi ghi), vượt thì gộp các bucket cũ hơn trước.
- Mỗi replica đếm vào **delta** trong RAM; cứ **30 s** (và khi tắt máy êm, SIGTERM) đẩy delta lên: đọc Secret → cộng → `update` với `resourceVersion`; xung đột thì đọc lại và cộng lại (delta không mất, không cộng hai lần vì delta chỉ xoá sau khi update thành công).
- Màn Statistics đọc tổng từ Secret + delta chưa đẩy của chính replica (để số liệu của chính mình không trễ). Bỏ hẳn file `stats-<pod>.json` và trần 32 file.
- "Phiên đang hoạt động" lấy từ `k9w-activity` (đã dùng chung) thay vì của replica trả lời.
- Local mode: giữ `stats.json` (một tiến trình), cùng code đường delta.

**Hạn mức AI** — Secret `k9w-ai-usage`:
- `tokensPerDay`: bộ đếm theo (user, ngày UTC), đẩy delta mỗi **10 s** hoặc ngay khi một lượt vượt 10% hạn mức. Trước mỗi lượt kiểm tra `tổng chung + delta chưa đẩy`. Sai số tối đa: số token của các lượt đang chạy song song trên các replica trong ≤ 10 s; ghi rõ trong tài liệu.
- `requestsPerMinute`: giữ theo replica nhưng **chia cho số replica** (như rate limit đăng nhập), vì đẩy lên Secret mỗi request là quá nặng. Ghi rõ.
- Chặn tạm (cooldown 15 phút sau 5 tin bị chặn): đưa vào cùng Secret để có hiệu lực trên mọi pod.
- Giữ 2 ngày gần nhất, xoá cũ khi ghi.

## 3. Thiết kế: hội thoại AI lưu tập trung có mã hoá (D3)

Ràng buộc: Secret tối đa 1 MiB; không cho k9w quyền tạo Secret tuỳ ý; không làm nặng etcd.

- **Pool cố định N Secret** `k9w-conv-0` … `k9w-conv-{N-1}` (mặc định N = 16, chart tạo sẵn, Role `get, update` theo tên). Hội thoại vào shard `hash(conversationID) mod N`. Tổng dung lượng bị chặn ≈ N × 900 KiB ≈ 14 MiB.
- **Mã hoá**: khoá mới `conv-key` trong `k9w-keys`; mỗi hội thoại là một bản ghi AES-256-GCM, AAD = (conversationID, owner, cluster). Nén gzip trước khi mã hoá. Không có khoá thì không đọc được kể cả có quyền đọc Secret.
- **Kích thước**: hội thoại đã có nén lịch sử (compaction) ở 75% của 1 MiB; bản lưu tối đa **256 KiB sau nén**; lớn hơn thì lưu bản đã compact gần nhất. Shard đầy thì bỏ hội thoại **lâu không dùng nhất của shard** (LRU).
- **Ghi**: sau mỗi lượt hoàn tất (debounce 2 s), `update` có `resourceVersion`, thử lại khi xung đột. Lượt đang chạy (đang stream) chỉ nằm ở pod xử lý; pod chết giữa lượt thì mất đúng lượt đó, hội thoại còn đến lượt trước.
- **Đọc**: replica nào nhận câu hỏi tiếp cũng nạp được hội thoại từ shard → **không cần sticky session cho AI nữa**. Hai tab hỏi cùng lúc trên hai pod: khoá lạc quan theo `revision` của hội thoại; bên thua nhận "hội thoại vừa được cập nhật, tải lại".
- **Quyền**: chỉ chủ hội thoại đọc được; admin **không** đọc nội dung (chỉ thấy số lượng, dung lượng). Xoá user, disable user, `reset-2fa`, "đăng xuất mọi nơi" → xoá hội thoại của user đó. User xoá được hội thoại của mình (đã có lịch sử trong sidebar).
- **Proposal** (thẻ đề xuất sửa) vẫn chỉ dùng 1 lần, hết hạn 10 phút; lưu trạng thái "đã dùng" vào cùng bản ghi để không replay được trên pod khác.
- **Giữ bao lâu**: xem câu hỏi Q4.
- **Local mode**: cùng cơ chế, lưu file `conversations/` trong data dir (mã hoá như trên).
- **ADR 0014** sửa ADR 0008: dữ liệu cluster (YAML, log, events đã qua bộ lọc credential) giờ nằm lâu trong Secret, mã hoá. Threat model mới: ai đọc được Secret **và** `k9w-keys` thì đọc được hội thoại → `k9w-keys` là tài sản quan trọng nhất (đã vậy từ trước vì giữ khoá phiên).

## 4. Thiết kế: phần còn lại của nhiều replica

- **Token port-forward** → Secret `k9w-portforwards` (bản ghi: hash của token, user, session, cluster, ns, pod, port, hạn). Pod nào nhận `/_pf/<token>/` cũng tự mở stream tới pod đích → không cần sticky. Thu hồi khi phiên kết thúc dùng cơ chế revocation chung (≤ 2–5 s).
- **Challenge passkey** → Secret `k9w-challenges` (TTL 2 phút, dùng một lần, xoá khi dùng); hoặc đưa vào cookie đăng nhập đã mã hoá và chỉ lưu "đã dùng" vào Secret. Chọn cách 1 cho đơn giản.
- **TOTP chống dùng lại** trên hai pod cùng lúc: kiểm tra `lastStep` được ghi bằng `update` có `resourceVersion` → thêm test 2 tiến trình.
- **Sticky session** vẫn khuyến nghị cho WebSocket (một tab = một kết nối), nhưng không còn bắt buộc cho tính đúng của dữ liệu.
- **Audit (D2)**: giữ stdout + webhook của `feat/w3-ha`; bỏ phần "mỗi pod một file audit trên PVC RWX" khỏi chế độ nhiều replica (vẫn cho 1 replica). Màn Audit ghi rõ "sự kiện gần đây của replica này; log đầy đủ ở <đích webhook/stdout>".

## 5. Thiết kế: Backup / Restore (D4, D5)

### 5.1 Nội dung bản backup

| Phần | Có | Ghi chú |
|---|---|---|
| `k9w-keys` | có | **bắt buộc**: thiếu thì TOTP, API key AI, hội thoại, chữ ký integrity đều vô dụng |
| `k9w-users` (users, nhóm, TOTP, passkey, recovery code đã hash, revocation) | có | |
| `k9w-ai` (cấu hình, API key đã mã hoá) | có | |
| `k9w-clusters` (kubeconfig cluster từ xa, đã mã hoá) | có | |
| `k9w-stats`, `k9w-ai-usage` | có | |
| `k9w-conv-*` | tuỳ chọn khi export (~~mặc định có~~ **mặc định không**, ADR 0019) | xem Q1 |
| `settings.json` (local mode) | có | |
| `k9w-logins`, `k9w-activity`, `k9w-portforwards`, `k9w-challenges` | **không** | trạng thái ngắn hạn |
| Audit | **không** | D2: nằm ở hệ thống log ngoài |
| Values tham khảo | có, **chỉ để đọc** | YAML Helm values sinh từ cấu hình đang chạy (flag/env đã gộp), bỏ mọi bí mật; import **không** áp dụng, chỉ hiển thị khác biệt |
| Manifest | có | phiên bản k9w, schema của từng phần, chế độ (local/in-cluster), namespace, external URL, số user/cluster, thời điểm, SHA-256 từng phần |

### 5.2 Định dạng và mã hoá
- File `k9w-backup-<YYYYMMDD-HHMMSS>.k9wb`: header rõ (magic, phiên bản định dạng, tham số KDF, nonce) + thân mã hoá (tar các phần JSON + manifest).
- **Passphrase**: tối thiểu 16 ký tự (khuyến nghị cụm từ), nhập 2 lần; KDF **argon2id** (64 MiB, t=3, đã dùng cho mật khẩu) → khoá 256 bit; mã hoá **XChaCha20-Poly1305** (hoặc AES-256-GCM theo chunk 1 MiB để file lớn không phải nằm hết trong RAM). Sai passphrase hay file bị sửa → lỗi rõ, không ghi gì.
- Không có passphrase "mặc định", không lưu passphrase ở đâu cả (trừ backup tự động, xem 5.5).

### 5.3 Export
- **Màn admin** (`:admin` → mục mới **Backup**): nút Export → hộp thoại kiểu k9s (passphrase ×2, chọn có kèm hội thoại AI không) → tải file. Cần `k9w:admin` + step-up mới (≤ 5 phút) + audit `backup_export` (không ghi passphrase, ghi SHA-256 file).
- **CLI**: `k9w backup --out FILE` (local mode đọc data dir; in-cluster chạy `kubectl exec deploy/k9w -- k9w backup --out -` ra stdout, passphrase từ TTY hoặc `--passphrase-file`). Cùng định dạng.
- Bản chụp nhất quán: đọc tất cả Secret, ghi lại `resourceVersion`; nếu có Secret đổi trong lúc đọc thì đọc lại (tối đa 3 lần).

### 5.4 Import / Restore
1. **Giải mã + kiểm tra** (chưa ghi gì): magic, phiên bản định dạng; SHA-256 từng phần khớp manifest; **đủ bộ** (keys, users, ai, clusters bắt buộc); chữ ký integrity của bản ghi hợp lệ với `integrity-key` trong bản backup; **phiên bản schema**: cũ hơn hoặc bằng → chạy migration như khi nâng cấp; mới hơn bản đang chạy → từ chối ("cần k9w ≥ x.y").
2. **Xem trước**: bảng so sánh hiện tại ↔ bản backup (số user, admin, cluster, provider AI, hội thoại, khác biệt values tham khảo, external URL khác → cảnh báo passkey sẽ không dùng được).
3. **Xác nhận**: gõ tên namespace / "restore"; step-up mới.
4. **Ghi**: khoá ghi toàn cục (Lease `k9w-restore` hoặc annotation trên `k9w-keys`), các replica tạm từ chối ghi; ghi từng Secret với `resourceVersion`; **đánh số lại phiên bản bản ghi lớn hơn hiện tại** để cơ chế chống rollback không coi bản phục hồi là tấn công; ký lại integrity.
5. **Sau khi ghi**: tăng epoch → **mọi phiên đăng xuất** (khoá phiên có thể đã đổi); các replica nạp lại; audit `backup_restore` (người làm, SHA-256, tóm tắt).
6. Hỏng giữa chừng: trước khi ghi, tự tạo **bản backup an toàn** của trạng thái hiện tại (cùng passphrase vừa nhập) để quay lại; báo rõ phần nào đã ghi.
- CLI: `k9w restore --in FILE [--dry-run]`, cùng các bước; `--dry-run` chỉ làm 1–2.

### 5.5 Backup tự động ra object storage (tuỳ chọn, D5)
- Đích: **S3-compatible** (AWS S3, MinIO, Ceph, Cloudflare R2, GCS qua S3 interop). Client S3 tự viết tối giản (SigV4, PUT/GET/LIST/DELETE) để không kéo AWS SDK (giữ binary nhỏ) — ước tính +200 KB.
- Lịch: cron trong tiến trình (mặc định hằng ngày 02:00 UTC); nhiều replica → chỉ pod giữ **Lease** `k9w-backup` chạy.
- Giữ lại: N bản gần nhất (mặc định 14) và/hoặc theo ngày; xoá bản cũ sau khi bản mới tải lên thành công.
- Mã hoá cho backup tự động: **khoá công khai** (age/X25519 recipient) trong Helm values — cluster chỉ giữ khoá công khai, nên ai lấy được bucket **và** cluster cũng không giải mã được; khoá riêng do admin giữ ngoài cluster, dùng khi restore. (Phương án kém hơn: passphrase lưu trong Secret.) Xem Q2.
- Thông tin truy cập: Secret do người dùng tạo (access key) hoặc danh tính workload (IRSA / GKE Workload Identity) — xem Q5.
- Màn admin mục Backup: trạng thái lần chạy gần nhất, nút "Chạy ngay", danh sách bản trên bucket (tên, ngày, dung lượng, phiên bản), "Restore từ bản này" (dán khoá riêng / passphrase). Lỗi upload → audit + hiện trên dòng chẩn đoán header (mức warning).
- NetworkPolicy của chart: thêm egress tới endpoint object storage khi bật.

## 6. Pha triển khai (giao sub-agent, main agent review)

| Pha | Nội dung | Phụ thuộc |
|---|---|---|
| P1 | Rework `feat/w3-ha`: thống kê + hạn mức AI tập trung (mục 2), bỏ stats/audit theo pod, port-forward + challenge passkey dùng chung (mục 4), test 2 tiến trình (TOTP replay, budget chung, logout). **Xong** | merge port-forward, passkey trước |
| P2 | Hội thoại AI lưu tập trung có mã hoá (mục 3), ADR 0014, e2e: restart server giữa hai câu hỏi vẫn tiếp tục được. **Xong** | P1 |
| P3 | Định dạng backup + `k9w backup/restore` CLI + kiểm tra phiên bản/đủ bộ + test khôi phục chéo (local → local, cluster → cluster). **Xong** | P1, P2 |
| P4 | Màn admin Backup (export/import, xem trước, xác nhận), e2e. **Xong** | P3 |
| P5 | Object storage + lịch + Lease + khoá công khai, test với MinIO trên kind. Backend, chart, CLI, API: xong. Giao diện (panel Object storage trong màn Backup): xong, e2e với S3 giả | P3 |
| P6 | Tài liệu (security, deploy, local-mode, api, architecture, README, CHANGELOG, guide EN/VI) và chú thích chart: **xong** (nhánh `docs/p6`, chờ review). Audit bảo mật run-3 trên toàn bộ: đang chạy riêng, chưa xong | tất cả |

## 7. Câu hỏi đã chốt (2026-12-01)

| # | Câu hỏi | Chốt |
|---|---|---|
| Q1 | Bản backup có kèm hội thoại AI không? | ~~Mặc định **có**~~ Đã thay bằng [ADR 0019](../decisions/0019-backup-conversations-opt-in.md): mặc định **không**, phải chọn khi export |
| Q2 | Mã hoá backup tự động lên object storage | **Khoá công khai (age/X25519)**, khoá riêng admin giữ ngoài cluster — *chủ dự án chốt* |
| Q3 | Restore: thay toàn bộ hay gộp | **Thay toàn bộ** + đăng xuất mọi người; có xem trước và tự backup trạng thái hiện tại trước khi ghi — *chủ dự án chốt* |
| Q4 | Hội thoại AI giữ bao lâu | Xoá sau **7 ngày** không dùng; tối đa **10 hội thoại/người**; pool 16 shard — *chủ dự án chốt* |
| Q5 | Thông tin truy cập object storage | Cả **Secret access key** và **workload identity** (IRSA/GKE) (mặc định) |
| Q6 | Chuyển môi trường bằng restore (local → cluster, cluster A → B) | **Có**; cảnh báo khi external URL khác (passkey mất hiệu lực), kiểm tra cluster từ xa còn kết nối — *chủ dự án chốt* |
| Q7 | Ai được export/import | Chỉ `k9w:admin` + step-up mới (mặc định) |
| Q8 | Backup tự động: lịch và số bản giữ | Hằng ngày 02:00 UTC, giữ 14 bản, chỉnh được (mặc định) |
| Q9 | Admin có đọc nội dung hội thoại người khác không | **Không**; chỉ số lượng, dung lượng, xoá được (mặc định) |

Mục 3 dùng các giá trị của Q4 (7 ngày, 10/người) thay cho các con số ví dụ.
