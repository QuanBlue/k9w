# Plan: Login bắt buộc OTP, phân quyền k9w, quản trị user và multi-cluster

Ngày: 2026-11-28 · Trạng thái: **đã xong (2026-11-29)**, xem mục 6 · ADR: [0006](../decisions/0006-k9w-authz-multicluster.md)

> Ghi chú (2026-11-29): đây là tài liệu lịch sử, trạng thái và phần "hiện trạng" ở dưới đã cũ. Plan không được làm đúng như viết: k9w không có lớp phân quyền riêng, trên mọi cluster quyền vẫn do Kubernetes RBAC quyết định qua impersonation. Những gì đã làm: xem [api.md](../api.md#appendix-g-several-clusters) và [security.md](../security.md#remote-clusters).

## 0. Hiện trạng (đã đọc code, không làm lại)

k9w đã có phần lớn nền móng đăng nhập. Plan này **mở rộng**, không viết lại:

| Có sẵn | Ở đâu |
|---|---|
| Login user/password (argon2id), rate limit, lockout | `internal/auth/handler.go`, `ratelimit.go`, `password.go` |
| TOTP 6 số / 30s / SHA-1, chống replay, QR `otpauth://` cho Google Authenticator, Authy, Microsoft Authenticator | `internal/auth/totp.go`, `web/src/auth/qr.ts` |
| Đăng ký TOTP lần đầu (`enroll_totp`), 10 recovery code | `handler.go` |
| Session cookie niêm phong (XChaCha20), `__Host-`, SameSite=Strict, idle 30 phút, **absolute 12h mặc định** | `internal/auth/session.go`, `config.go:56-57` |
| Step-up TOTP cho write/exec/reveal | `internal/app/auth.go` |
| Quản lý user **chỉ qua CLI**: `k9w user add/list/passwd/disable/enable/reset-2fa/delete` | `internal/auth/cli.go`, `cmd/k9w/user.go` |
| Phân quyền = nhóm `k9w:viewer/editor/admin` → **Kubernetes RBAC qua impersonation**; k9w không có lớp phân quyền riêng | `internal/kube/identity.go`, `docs/security.md` |
| **Một cluster duy nhất** (kubeconfig hoặc in-cluster) | `kube.Factory`, `app.newFactory` |

Thread "App Security Hardening Audit" đã xong audit run-1 và sửa đủ 15 lỗi, nhưng **chưa commit**: nhánh `security/audit-run-1`, worktree `/home/quannt39/project/k9w-security`. Code đó đã đổi auth/session/store (ID ngẫu nhiên cho mỗi account, xoay session khi step-up, enroll lại TOTP phải nhập mật khẩu…), nên **plan này phải làm trên nhánh đó**. Các mục audit còn mở được đưa vào plan:

| Mục còn mở từ audit | Xử lý trong plan |
|---|---|
| #1 Leo quyền: `k9w:editor` có role `edit` toàn cluster, nên chạm được Secret/SA của k9w | Pha 2: **namespace được bảo vệ** trong authz của k9w + chuyển binding sang theo namespace |
| #2 Người xem chậm bị rớt khi bảng cache > 4 MiB | Ngoài phạm vi, ghi lại |
| #3 Chưa chạy e2e, helm-lint, Actions | Pha 8, bắt buộc trước khi merge |
| #4 Cookie đã thay vẫn dùng được sau restart | Pha 4: lưu "session generation" bền vững |

## 1. Yêu cầu → thiết kế

| # | Yêu cầu | Thiết kế |
|---|---|---|
| R1 | Trang login trước khi vào | Route riêng `/login` (SPA), mọi route khác chuyển về đó khi chưa có session; `returnTo` chỉ nhận path tương đối cùng base |
| R2 | Login bắt buộc OTP | Bỏ hẳn `--require-2fa=false`; không có đường nào ra session đầy đủ nếu thiếu TOTP |
| R3 | Lần đầu tạo OTP cho app bên thứ 3 | Giữ luồng `enroll_totp`, thêm: issuer theo cấu hình, label `issuer:username`, hiện secret dạng nhóm 4 ký tự để nhập tay, tương thích Google/Authy/Microsoft (SHA1/6/30) |
| R4 | Session chỉ hiệu lực 12h | Absolute timeout **cố định tối đa 12h** (config chỉ được giảm), hiện giờ hết hạn trên UI, cảnh báo trước 10 phút |
| R5 | Tạo account có phân quyền | Admin tạo user trong UI, gán role theo từng cluster |
| R6 | Admin xem mọi cluster | `admin` là vai trò hệ thống, ngầm có quyền trên mọi cluster |
| R7 | Role khác: view / edit / xóa | Role theo cluster: `viewer`, `editor`, `operator` (+ bật riêng exec, secret reveal) |
| R8 | Admin: thêm, xóa, phân quyền user | Admin API + UI `/admin/users` |
| R9 | Admin thêm cluster bằng kubeconfig | `/admin/clusters`: upload/paste, chọn context, validate, test, lưu mã hóa |
| R10 | Admin giám sát cluster | Dashboard sức khỏe từng cluster (Pha 7) |
| R11 | Admin reset OTP | Endpoint reset 2FA, kết thúc mọi session của user, user phải enroll lại |

## 2. Các quyết định thiết kế (cần chốt, có đề xuất)

### QĐ-1. Mô hình phân quyền: thêm lớp authz của k9w (đề xuất)

Hôm nay k9w không tự phân quyền mà để Kubernetes RBAC quyết định. Yêu cầu mới cần (a) admin gán role trong UI và (b) chạy với cluster thêm bằng kubeconfig, nơi chưa có ClusterRoleBinding nào cho `k9w:*`. Nên làm **hai lớp**:

- **Lớp A, luôn bật: k9w authz.** Server kiểm `(user, cluster, namespace, hành động)` theo role đã lưu **trước mọi lời gọi Kubernetes**, ở HTTP lẫn WebSocket (subscribe, logs, exec). Sai quyền trả `403 forbidden_role` và ghi audit `authz_denied`.
- **Lớp B, chọn theo từng cluster: chế độ truy cập.**
  - `impersonate` (khuyến nghị): credential trong kubeconfig chỉ có quyền `impersonate`, mỗi request vẫn đóng vai `k9w:<user>` + group `k9w:<role>`. RBAC của cluster đích là chốt thứ hai. k9w sinh sẵn manifest RBAC để admin `kubectl apply`.
  - `direct`: dùng thẳng credential của kubeconfig, lớp A là chốt duy nhất. UI hiện cảnh báo đỏ, và nên chỉ dùng kubeconfig có quyền đọc.

Đây là thay đổi nguyên tắc ("RBAC là lớp duy nhất"), nên cần **ADR 0006** và sửa `docs/security.md`.

### QĐ-2. Role

| Role | Phạm vi | Quyền |
|---|---|---|
| `admin` | Toàn hệ thống (cờ trên user) | Mọi cluster, mọi hành động; quản lý user, cluster; xem giám sát |
| `viewer` | Theo cluster | list/watch/get, describe, YAML (Secret bị che), logs |
| `editor` | như trên | viewer + apply/edit, scale, restart |
| `operator` | như trên | editor + delete, kill |
| Quyền phụ `exec`, `secretReveal` | gắn vào binding | Chỉ khi feature flag của server cũng bật; vẫn cần step-up |

Một user có nhiều binding: `{cluster, role, exec, secretReveal}` (đợt này chỉ theo cluster). Không có binding thì không thấy cluster đó.

### QĐ-3. Namespace được bảo vệ (đóng mục audit #1)

Mỗi cluster có danh sách `protectedNamespaces`. Mặc định là namespace của k9w, `kube-system`, `kube-public`, `kube-node-lease`. Trong các namespace này, user không phải admin chỉ được `viewer` và Secret luôn bị che: không write, không reveal, không exec, kể cả khi binding cho phép. Tài nguyên cluster-scoped mà ghi được (ClusterRole, ClusterRoleBinding, CRD, Node, Namespace, Webhook, PV) chỉ admin được ghi.

### QĐ-4. Lưu trữ: giữ backend hiện có

Không thêm DB. Giữ một replica và các Backend CAS sẵn có (file khi local, Secret khi in-cluster):

- `User` thêm field: `Admin bool`, `Bindings []Binding`, `MustChangePassword bool`, `CreatedAt`, `CreatedBy`, `LastLoginAt`, `PasswordChangedAt`.
- **Cluster store mới:** mỗi cluster một bản ghi (in-cluster là Secret `k9w-cluster-<id>`, có label `app.kubernetes.io/managed-by=k9w`). Metadata để rõ, kubeconfig mã hóa AES-256-GCM bằng **khóa mới `cluster-key`** trong `k9w-keys`, AAD = cluster ID.
- Cluster gốc (cluster của `--kubeconfig` hoặc in-cluster) được đăng ký sẵn với id `local`. Không xóa được, chỉ sửa được tên hiển thị.

### QĐ-5. Idle timeout (đã chốt 2026-11-28)

**Đăng nhập một lần dùng đủ 12h.** Absolute timeout là 12h và không được đặt cao hơn. Idle timeout mặc định bằng absolute (12h), nên không bị đá ra vì bỏ máy; vẫn có thể đặt thấp hơn bằng flag.

## 3. Pha triển khai

Mỗi pha là một PR, có test, không làm vỡ chế độ dev/local hiện tại.

### Pha 0. Chuẩn bị (0,5 ngày)
1. Review rồi commit `security/audit-run-1`, mở PR và merge vào `master`. Mọi pha sau làm trên đó.
2. Viết ADR `docs/decisions/0006-k9w-authz-multicluster.md` ghi QĐ-1 đến QĐ-5.
3. Chạy `kubectl auth can-i ... --as-group=k9w:editor` (mục audit #1) để ghi lại hiện trạng.

### Pha 1. Data model và store (1,5 ngày)
- `internal/store/store.go`: thêm `Binding`, các field mới của `User`. Validate: cluster id `[a-z0-9-]{1,40}`, role thuộc tập cố định, namespace hợp lệ (`kube.ValidNamespace`).
- `internal/store/cluster.go` (mới): interface `Clusters` gồm `Get/List/Create/Update/Delete` (CAS như `Users`). Hai backend file và Secret.
- `store.LoadOrCreateKeys`: thêm `cluster-key` (32 byte), có `cluster-key-previous` để xoay khóa.
- **Migration** khi khởi động, idempotent, ghi log: group `k9w:admin` → `Admin=true`; `k9w:editor` → binding `{local, editor}`; `k9w:viewer` → `{local, viewer}`. Giữ `Groups` để impersonate trên cluster `local`.
- Test: encode/decode, CAS conflict, record hỏng, AAD sai (copy kubeconfig sang cluster khác không giải mã được), migration chạy 2 lần cho cùng kết quả.

### Pha 2. Engine phân quyền (2 ngày)
- `internal/authz` (mới, không phụ thuộc HTTP): `Decide(user, cluster, ns, action, resource) → Allow | Deny(reason)`. Action là tập đóng: `list, get, watch, logs, describe, apply, scale, restart, delete, kill, exec, reveal`.
- Gắn vào:
  - `internal/server/api.go`, `write.go`: một middleware chung đặt **sau** CSRF/flag, **trước** step-up và lời gọi Kubernetes.
  - `internal/ws/hub.go`, `streams.go`: kiểm ở mỗi `sub`, `logs`, `exec`, và kiểm lại khi binding đổi. Hub nhận sự kiện "user changed" thì đóng các stream không còn quyền.
  - `/api/resources`, `/api/namespaces`: lọc theo binding, vì user giới hạn namespace chỉ thấy namespace của mình.
- Bảng test đầy đủ: role × action × namespace được bảo vệ × cluster không được gán × admin. Thêm fuzz cho parse action/resource.
- Thứ tự gate mới cho write: Method/CSRF/Origin → feature flag → **authz** → step-up → Kubernetes RBAC.

### Pha 3. Multi-cluster (3 ngày)
**Backend**
- `internal/kube/registry.go` (mới): `Registry` là map `clusterID → *Factory`. Hỗ trợ thêm, xóa, thay nóng; khi xóa thì đóng watch và client cache của cluster đó. Khóa client cache và hub đổi thành `(cluster, identity)`.
- **Validate kubeconfig** (`internal/kube/kubeconfig.go`). Đây là chỗ nhạy cảm nhất vì kubeconfig có thể chạy lệnh trên server:
  - Tối đa 64 KiB, YAML một document, chọn đúng **một** context.
  - **Từ chối `exec` và `auth-provider`**: plugin exec chạy binary tùy ý trên pod k9w.
  - **Từ chối mọi tham chiếu file**: `certificate-authority`, `client-certificate`, `client-key`, `tokenFile`. Chỉ nhận dữ liệu nhúng `*-data` và `token`, để không đọc được file trên server.
  - Từ chối `insecure-skip-tls-verify: true`, `as`/`as-groups` (impersonate sẵn), `username/password`.
  - `server` phải là `https://`. Mặc định chặn loopback, link-local (`169.254.0.0/16`, metadata cloud) và cluster IP của chính k9w (chống SSRF). Admin có thể cho phép dải riêng bằng flag `--cluster-allow-cidrs`.
  - `proxy-url`: mặc định từ chối.
- **Test kết nối trước khi lưu**: `/version`, `SelfSubjectReview` (whoami), và với chế độ `impersonate` thì `SelfSubjectAccessReview` verb `impersonate` trên users/groups. Kết quả hiện cho admin.
- Kubeconfig **chỉ ghi, không đọc lại**: API không bao giờ trả kubeconfig ra browser. Muốn đổi thì upload lại.
- Route: `/api/c/{cluster}/resources`, `/api/c/{cluster}/object/...`, …; các route cũ không có `{cluster}` thành alias của `local` trong 1 phiên bản rồi bỏ. Frame WS `sub/logs/exec` thêm field `cluster`, có thay đổi trong `docs/api.md`.

**Frontend**
- URL `/c/<cluster>/ns/<ns>/<resource>...`; `router.ts`, `drill.ts`, `crumbs.ts` thêm segment cluster.
- Chọn cluster như k9s: lệnh `:ctx` / `:cluster`, danh sách lấy từ `GET /api/clusters` (chỉ cluster user được gán), header hiện tên cluster và role hiện tại.
- Ẩn hoặc disable phím write/delete/exec theo role. Đây chỉ là tiện cho người dùng; server vẫn chặn.

### Pha 4. Login, OTP, session (2 ngày)
- **OTP bắt buộc**: xóa flag `--require-2fa` và env, config cũ còn đặt `false` thì **từ chối khởi động** kèm thông báo rõ. Session chỉ đầy đủ khi qua TOTP. Recovery code vẫn cho đăng nhập nhưng không tính là step-up, như hiện nay.
- **12h**: `session-absolute-timeout` tối đa 12h (validate trong `config.go`), mặc định 12h. `GET /api/me` trả `expiresAt`, `idleExpiresAt`.
- **Đóng mục audit #4**: thêm `SessionGen` lưu bền trong key store. Mỗi lần restart không cần tăng; khi bảng revoke trong bộ nhớ đầy hoặc khi admin "revoke all" thì tăng. Với logout một session: lưu id đã revoke vào backend kèm TTL ≤ 12h, giới hạn kích thước (12h làm danh sách nhỏ).
- **User do admin tạo**: admin đặt mật khẩu tạm (hoặc server sinh 20 ký tự, hiện **một lần**), `MustChangePassword=true`. Luồng lần đầu: password → đổi mật khẩu → enroll TOTP (QR + secret) → xác nhận code → 10 recovery code → vào app. Bước nào chưa xong thì cookie chỉ có hiệu lực cho bước kế tiếp, 10 phút, như cơ chế stage hiện có.
- **Trang `/login`** (`web/src/auth/AuthScreens.tsx`, `machine.ts`):
  - Các màn: Đăng nhập → (Đổi mật khẩu) → (Quét QR / nhập secret) → Nhập OTP → (Recovery codes) → vào app.
  - Ô OTP: `inputmode=numeric`, `autocomplete=one-time-code`, tự submit khi đủ 6 số; có link "Dùng recovery code".
  - Thông báo lỗi chung "Sai tài khoản hoặc mật khẩu", không lộ tài khoản có tồn tại; hiện thời gian chờ khi `429`.
  - Banner "Phiên hết hạn lúc HH:MM", cảnh báo 10 phút trước, hết hạn thì đóng WS và về `/login?returnTo=...`.
  - `returnTo`: chỉ nhận path bắt đầu bằng `/`, không `//`, không scheme, nằm trong base path (chống open redirect).
- Issuer TOTP: flag `--totp-issuer` (mặc định `k9w`); label `k9w:alice`. Test cho format URL đã có tại `flow_test.go:200`, cần thêm test issuer có dấu cách và ký tự đặc biệt (percent-encode).

### Pha 5. Admin API + CLI tương đương (2 ngày)
Mọi endpoint nằm dưới `/api/admin/`, yêu cầu: session đầy đủ + `Admin=true` + CSRF. **Mọi thao tác thay đổi cần step-up trong 5 phút** (ngắn hơn mức 15 phút thường). Mỗi thao tác ghi một dòng audit.

| Method | Path | Việc |
|---|---|---|
| GET | `/api/admin/users` | Danh sách: tên, admin, binding, 2FA đã enroll, disabled, last login (không bao giờ trả hash/secret) |
| POST | `/api/admin/users` | Tạo user + binding, trả mật khẩu tạm một lần |
| PATCH | `/api/admin/users/{name}` | Sửa admin, binding, disabled |
| POST | `/api/admin/users/{name}/reset-password` | Mật khẩu tạm mới, `MustChangePassword`, tăng epoch |
| POST | `/api/admin/users/{name}/reset-totp` | Xóa TOTP + recovery code, tăng epoch (đá mọi session), lần sau phải enroll |
| POST | `/api/admin/users/{name}/revoke-sessions` | Tăng epoch |
| DELETE | `/api/admin/users/{name}` | Xóa |
| GET | `/api/admin/clusters` | Danh sách + trạng thái (không có kubeconfig) |
| POST | `/api/admin/clusters/validate` | Parse + liệt kê context + kiểm tra an toàn + test kết nối, **không lưu** |
| POST | `/api/admin/clusters` | Lưu cluster (name, context, mode, protectedNamespaces) |
| PATCH | `/api/admin/clusters/{id}` | Sửa tên, mode, namespace bảo vệ, upload lại kubeconfig |
| DELETE | `/api/admin/clusters/{id}` | Xóa, đóng watch, xóa binding trỏ tới nó |
| GET | `/api/admin/clusters/{id}/rbac.yaml` | Manifest RBAC mẫu cho chế độ impersonate |

Bất biến kiểm phía server, có test:
- Không xóa, disable hay hạ quyền **admin cuối cùng đang hoạt động**.
- Admin không tự xóa hay hạ quyền chính mình qua UI (tránh tự khóa).
- Thay đổi binding hoặc admin thì tăng epoch của user đó, để session và WS cũ đóng trong ≤ 60 giây (đã có cơ chế recheck).
- Body tối đa 4 KiB; riêng kubeconfig 64 KiB. Không nhận field lạ.

CLI: `k9w user add --admin`, `k9w user grant <user> <cluster> <role> [--ns a,b] [--exec] [--reveal]`, `k9w user revoke`, `k9w user reset-2fa` (đã có), `k9w cluster add --kubeconfig f --context c --mode impersonate`, `k9w cluster list/delete`. **Admin đầu tiên chỉ tạo được bằng CLI** (`kubectl exec ... k9w user add --admin`); không có tài khoản hay mật khẩu mặc định.

### Pha 6. Admin UI (3 ngày)
Giữ phong cách k9s, không thêm thư viện UI. Lệnh `:users`, `:clusters` (chỉ admin thấy).
- **Users**: bảng (tên, role tóm tắt, 2FA ✓/✗, trạng thái, last login). Phím: `a` thêm, `e` sửa binding, `r` reset mật khẩu, `o` reset OTP, `k` revoke session, `d` disable/enable, `ctrl-d` xóa (gõ lại tên). Form binding: chọn cluster → role → exec/reveal.
- **Clusters**: bảng (tên, mode, trạng thái, version, node ready/total, CPU%, MEM%, lỗi gần nhất). `a` thêm theo wizard: paste/upload kubeconfig → chọn context → xem kết quả kiểm tra an toàn và test → chọn mode và namespace bảo vệ → lưu. Mode `impersonate` có nút tải `rbac.yaml`.
- Mật khẩu tạm hiện một lần trong dialog, có nút copy, đóng là mất.
- Mọi thao tác thay đổi đều qua dialog step-up hiện có (`web/src/auth/stepup.ts`).

### Pha 7. Giám sát cluster (1,5 ngày)
- `internal/monitor` (mới): mỗi cluster một goroutine, poll **60 giây** bằng credential của cluster (chỉ đọc): `/readyz`, `/version`, số node Ready/tổng, tổng CPU/MEM từ `metrics.k8s.io` nếu có, độ trễ, lỗi gần nhất và thời điểm. Có backoff khi lỗi. Chỉ giữ snapshot mới nhất, không lưu lịch sử, để vẫn nhẹ.
- Chỉ admin xem được (`GET /api/admin/clusters`, frame WS `cluster_status`). User thường chỉ thấy trạng thái online/offline của cluster mình được gán.
- Ở chế độ `impersonate`, monitor dùng identity riêng `k9w:monitor`, group `k9w:monitor`, với RBAC chỉ đọc nodes/metrics, có trong manifest mẫu.
- Ghi log khi trạng thái đổi (up→down); để sau: webhook cảnh báo.

### Pha 8. Tài liệu, triển khai, kiểm thử, review (2 ngày)
- Docs: `security.md` (lớp authz, kubeconfig, namespace bảo vệ, threat model mới: admin bị chiếm = mọi cluster), `api.md`, `architecture.md`, `local-mode.md`, `deploy.md`.
- Helm: thêm quyền cho ServiceAccount quản lý Secret `k9w-cluster-*`. Dùng Role trong namespace k9w, **không** dùng ClusterRole; `resourceNames` không áp được cho create nên giới hạn bằng namespace. Thêm values `totpIssuer`, `sessionIdleTimeout`, NetworkPolicy egress đến API server của cluster đích.
- E2E Playwright trên **2 cluster kind**: admin tạo user → user lần đầu đổi mật khẩu, enroll OTP (tính code từ secret trong test) → viewer không xóa được → operator xóa được → admin reset OTP → user bị đá ra và phải enroll lại → session hết hạn sau 12h (đổi đồng hồ giả) → admin thêm cluster thứ 2 → user chưa được gán không thấy nó.
- Chạy `hack/helm-lint.sh`, GitHub Actions, `go test -race`, vitest, size budget (≤150 KB gzip).
- Chạy lại security audit (run-2), tập trung vào authz bypass, kubeconfig/SSRF và admin API.

**Tổng ước lượng: khoảng 17–18 ngày công.**

## 4. Checklist an toàn

- [ ] Authz kiểm ở server cho **mọi** đường: HTTP, WS sub/logs/exec, discovery, namespaces. Frontend chỉ ẩn nút.
- [ ] Mọi thao tác admin: CSRF + `Admin` + step-up 5 phút + audit + bất biến "admin cuối cùng".
- [ ] Kubeconfig: chặn exec/auth-provider/file path/insecure TLS/impersonate sẵn; chặn SSRF; mã hóa khi lưu; không bao giờ trả ra ngoài; không ghi vào log hay audit.
- [ ] Chỉ ghi `clusterID` vào audit, không ghi server URL hay token.
- [ ] Đổi quyền, reset OTP, reset mật khẩu, disable: tăng epoch, session và WS đóng ≤ 60s.
- [ ] Session ≤ 12h cứng; revoke bền qua restart.
- [ ] Không có tài khoản mặc định; admin đầu tiên chỉ qua CLI trong pod.
- [ ] Namespace bảo vệ chặn write/exec/reveal vào namespace của k9w với non-admin.
- [ ] Rate limit giữ nguyên; thêm rate limit cho `/api/admin/clusters/validate` (gọi ra mạng).
- [ ] Sửa threat model: chiếm được tài khoản admin = mọi cluster đã thêm. Khuyến nghị ít admin, hostname riêng, không chạy dưới sub path dùng chung.

## 5. Quyết định (2026-11-28)

1. **QĐ-1**: *chưa trả lời*, nên tạm theo đề xuất: thêm lớp authz của k9w, mặc định `impersonate`. ADR 0006 để trạng thái `proposed` cho tới khi bạn xác nhận.
2. **QĐ-5**: một lần đăng nhập dùng đủ 12h (idle = absolute = 12h).
3. **Phạm vi binding**: chỉ theo cluster trong đợt này. Bỏ field `namespaces` khỏi `Binding` và khỏi form UI; namespace được bảo vệ (QĐ-3) vẫn giữ vì đó là luật của từng cluster. Giới hạn theo namespace để sau.
4. **Pha 0**: đã commit `security/audit-run-1` và mở PR #2 (https://github.com/QuanBlue/k9w/pull/2), PR đã merge.

## 6. Kết quả (2026-11-29)

**QĐ-1 đã chốt khác đề xuất:** giữ Kubernetes RBAC là lớp phân quyền duy nhất. k9w impersonate user với nhóm k9w của họ trên mọi cluster, RBAC của từng cluster quyết định, và mỗi cluster có `allowedGroups`. Không làm lớp authz riêng, role `operator`, chế độ `direct` và binding theo user. Lý do: ít mã phải giữ, một nguồn sự thật, và manifest `rbac.yaml` sinh sẵn cho từng cluster thay cho role trong k9w.

| Pha | Trạng thái |
|---|---|
| 0 | Xong: nhánh audit đã vào `master`, ADR 0006 đã sửa theo quyết định |
| 1 | Xong theo mô hình nhóm: lưu cluster mã hóa (`clusters.json` / Secret `k9w-clusters`), khóa integrity, `mustChangePassword` |
| 2 | Thay bằng: namespace được bảo vệ (HTTP, WS, Helm, AI), chặn ghi RBAC với non-admin, chart RBAC tối thiểu |
| 3 | Xong: registry, validate kubeconfig, chống SSRF lúc lưu và lúc dial, `/c/<id>/`, `:ctx`, đóng stream khi xóa cluster |
| 4 | Xong: OTP bắt buộc, 12h cứng, idle 12h, `expiresAt` + cảnh báo 10 phút, `returnTo`, revoke bền qua restart, đổi mật khẩu lần đầu, `--totp-issuer`, secret nhóm 4 ký tự |
| 5 | Xong: admin API user/cluster, step-up 5 phút, rate limit cho test/add cluster, `rbac.yaml`, CLI `k9w cluster list/add/delete/test` |
| 6 | Xong: Admin console (Users, Audit, Security, Server, AI, Clusters), nút bấm cho mọi phím |
| 7 | Xong: monitor 60 s (readyz, version, node, CPU/MEM, latency, lỗi gần nhất), audit `cluster_down`/`cluster_up` |
| 8 | Xong: docs, Helm values (`totpIssuer`, `clusters.*`, `networkPolicy.egressToClusters`), e2e. E2E dùng một cluster kind thêm lại chính nó, chưa dùng 2 cluster kind riêng |

Còn để sau: mục audit #2 (người xem chậm khi bảng > 4 MiB), giới hạn theo namespace, webhook cảnh báo khi cluster down.
