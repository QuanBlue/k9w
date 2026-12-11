# Plan: Trang profile cá nhân (`:profile`)

Ngày: 2026-12-11. Trạng thái: **chờ chủ dự án duyệt**. Mốc code đã đọc: `bd9f6435` (số dòng bên dưới theo commit này).

## Primary goal

Mọi người dùng k9w, kể cả viewer, mở một trang duy nhất là thấy tài khoản của mình có an toàn không và tự sửa được mọi thứ thuộc về mình (mật khẩu, xác thực hai lớp, passkey, phiên đăng nhập, Telegram, giao diện, AI), không phải nhờ admin hay nhớ từng lệnh `:`.

## Bố cục trang

Route `/ns/_/k9w-profile/<section>`; lệnh `:profile [section]`, alias `:me`. Sidebar bên trái giống trang Admin; `1`–`6` nhảy mục, `Tab` đổi ô, `Esc` thoát. Chữ trên giao diện là tiếng Anh như phần còn lại của app.

| # | Mục | Có sẵn, gom về | Làm mới |
|---|---|---|---|
| 1 | **Overview** | tên, nhóm, quyền theo cluster | checklist bảo mật, mỗi dòng có nút đi tới chỗ sửa |
| 2 | **Security** | đổi mật khẩu, passkey, phiên đăng nhập | thêm/đổi/gỡ app authenticator, tạo lại recovery code |
| 3 | **Telegram** | ghép, huỷ ghép | nhận tin riêng khi tài khoản có việc bảo mật |
| 4 | **Preferences** | theme, xuống dòng | múi giờ riêng, trang mở đầu, đặt lại mặc định |
| 5 | **AI** (ẩn khi AI tắt với tài khoản này) | API key riêng, model mặc định | xoá toàn bộ hội thoại đã lưu của mình |
| 6 | **Activity** | — | nhật ký việc của chính mình và việc admin làm lên tài khoản mình |

## Quyết định (đã chọn sẵn phương án đề xuất; đổi trước phase ghi trong cột cuối)

| # | Câu hỏi | Đề xuất | Chốt trước |
|---|---|---|---|
| D1 | `:passkeys`, `:sessions`, `:telegram` và hai nút `passkeys`, `telegram` ở header | Lệnh vẫn chạy nhưng mở đúng mục của trang; bỏ ba dialog cũ để chỉ còn một giao diện. Header chỉ còn tên người dùng (bấm vào mở profile) và `logout`. `:passwd`, `:theme`, `:aikeys` giữ dialog, trang chỉ mở lại chúng | Phase 1 |
| D2 | Preferences có nút Save/Discard không | Không: đổi là áp dụng ngay và tự đồng bộ theo tài khoản như theme hiện nay. Quy tắc Save/Discard là của trang Admin | Phase 2 |
| D3 | Cho tự thêm authenticator khi tài khoản chỉ có passkey | Có, phải xác thực lại trong 5 phút. Điều này thay một câu của ADR 0013 (dòng 60), nên cần ADR mới | Phase 3 |
| D4 | Tin bảo mật qua Telegram bật hay tắt mặc định | Bật cho mọi tài khoản đã ghép. Tắt phải xác thực lại, và bot gửi một tin báo là đã tắt | Phase 5 |
| D5 | Người dùng có thấy IP của admin đã thao tác lên tài khoản mình không | Thấy tên admin và hành động, không thấy IP | Phase 4 |

---

## Phase 0: Kết quả khảo sát (đã xong)

> **How this serves the primary goal:** biết chính xác cái gì đã chạy để trang mới gom lại thay vì làm lại, và chỉ ra những chỗ người dùng đang bị kẹt phải nhờ admin.

### Ngõ cụt đang có

- `web/src/auth/telegram/TelegramDialog.tsx` bảo người chưa có TOTP hãy "Enroll TOTP", nhưng `handleEnroll` (`internal/auth/handler.go:480`) trả `already_enrolled` cho tài khoản đã có passkey. Người chỉ dùng passkey không thể dùng Telegram riêng tư nếu admin không reset 2FA.
- Không có route nào để đổi authenticator sang máy mới hoặc tạo lại recovery code. Recovery code chỉ sinh ra lúc đăng ký yếu tố đầu tiên.
- `/api/admin/audit` chỉ dành cho admin; người dùng không xem được nhật ký của mình.

### Allowed APIs (dùng lại, không tạo bản khác)

| Việc | API / hàm | Nguồn |
|---|---|---|
| Đổi mật khẩu | `changePassword(current, next)` → `POST /api/auth/password`; kết thúc mọi phiên | `web/src/api.ts:953`, `internal/auth/passwd.go:99` |
| Phiên | `listSessions()`, `endSession(id)` | `web/src/api.ts:513`, `internal/auth/sessionlist.go:235` |
| Passkey | `listPasskeys`, `beginRegistration`, `createCredential`, `finishRegistration`, `renamePasskey`, `deletePasskey`. Câu trả lời của list đã có `totp: bool` và `recoveryCodes: <số còn lại>` | `web/src/auth/webauthn.ts`, `internal/auth/webauthn_handlers.go:645` |
| Telegram | `getTelegramPairing`, `createTelegramPairCode`, `cancelTelegramPairCode`, `confirmTelegramPairing`, `unpairTelegram` | `web/src/api.ts:551-555`, `internal/app/telegram.go:44` |
| Preferences | `GET/PUT /api/me/prefs`; `SYNCED_KEYS`; `prefChanged()`, `onPrefsApplied()` | `internal/prefs/prefs.go:64`, `web/src/prefs.ts:19`, `web/src/prefsBus.ts` |
| API key AI | `KeysDialog`; `getUserKeys`, `putUserKey`, `deleteUserKey` | `web/src/ai/keys/KeysDialog.tsx`, `web/src/ai/adminApi.ts` |
| Hội thoại AI | `listConversations()`, `deleteConversation(id)` | `web/src/ai/api.ts:18-23` |
| Quyền theo cluster | `ClusterInfo.role`, `.all`, `.namespaces` từ `GET /api/clusters`; `me.groups` | `web/src/api.ts:961` |
| Xác thực lại ở web | `withStepUp(fn, label)` | `web/src/auth/stepup.ts` |
| Xác thực lại ở server | `stepUpSession(r)` (phiên + CSRF) rồi `checkAdminStepUp(sess)` (5 phút); mẫu gọn là `managePasskey` | `internal/auth/webauthn_handlers.go:283,676`, `internal/auth/admin.go:254` |
| Đọc audit | `audit.Query{User, Before, Limit}`; `auditReader(cfg, sinks)` trả hàm đọc và ghi chú nguồn | `internal/audit/file.go:120`, `internal/app/auditapi.go:43` |
| Khung hai ô | `Console` trong `AdminView` (sidebar, `Splitter`, env lồng, `panes`) | `web/src/views/AdminView.tsx:78` |

### Không có, đừng giả định

- Không có email, tên hiển thị hay avatar trong `store.User` (`internal/store/store.go:41`). Không có `passwordChangedAt`.
- Không có API dùng token AI của riêng một người; `Service.Usage()` là bảng của admin.
- `Pairing` không ghi bot nào đã ghép (`internal/alerts/private.go:74`), nên chưa biết gửi tin riêng qua bot nào.
- Sự kiện `audit.Login` được ghi ngay sau bước mật khẩu, **trước** yếu tố thứ hai (`handler.go:248`). Nó không có nghĩa là đã đăng nhập xong.
- Trong cluster không có file audit: nhật ký chỉ là phần mà một pod giữ trong RAM (`auditReader`, nguồn `memory`).

### Ràng buộc chung cho mọi phase

- JS tải lần đầu ≤ 150 KB gzip (`make size`). Trang và từng mục là chunk riêng qua `lazyView`; thêm `views/ProfileView.tsx` vào danh sách cấm của `web/src/bundle.test.ts`.
- `PUT /api/me/prefs` từ chối cả tài liệu nếu có khoá lạ. Khoá mới phải thêm đồng thời ở `prefs.go` và `SYNCED_KEYS`.
- Menu, dialog làm tối nền, đóng khi bấm ra ngoài hoặc `Esc`. Không thêm dòng gợi ý phím lặp lại nút đang có.
- Dev mode không có tài khoản: `:profile` chỉ hiện Preferences và một dòng giải thích.
- Không ghi mật khẩu, mã, secret, recovery code vào log, audit, localStorage hay thông báo.

---

## Phase 1: Khung trang và gom các mục có sẵn

> **How this serves the primary goal:** sau phase này người dùng đã có một nơi duy nhất để tự đổi mật khẩu, quản lý passkey, phiên và Telegram.

**Làm gì**

1. Tạo `web/src/profile.ts` chép mẫu `web/src/admin.ts` (`SECTIONS`, `profileRoute`, `profileSpec`, `parseSection`, `stepSection`). Hằng `PROFILE_RES = "k9w-profile"`, theo cách đặt tên của `BOOKMARKS_RES` để không trùng CRD.
2. `App.tsx`: thêm `{ kind: "profile"; section }` vào `ViewSpec` và nhánh trong memo `spec` cạnh `adminSpec` (khoảng dòng 413). Đi theo mọi chỗ đang xử lý riêng `"admin"`: dòng 157, 595, 599, 641, 831, 1106, 1132, 1262; và `web/src/crumbs.ts:27`.
3. Tạo `web/src/views/ProfileView.tsx` theo `Console`. Tách phần sidebar dùng chung (danh sách, focus, `1`–`9`, j/k) thành `web/src/components/SideConsole.tsx` nếu `AdminView` giữ nguyên hành vi và test cũ không phải sửa; nếu không thì chép, đừng ép.
4. Tách thân của `PasskeysDialog`, `SessionsDialog`, `TelegramDialog` thành `PasskeysPanel`, `SessionsPanel`, `TelegramPanel` (bỏ `Modal`, `onClose`, nút Close). Dialog con (thêm, đổi tên, xoá, xác nhận) giữ nguyên.
5. Mục Security xếp dọc: Password (nút mở `ChangePasswordDialog`), Passkeys, Sessions. Mục Telegram là `TelegramPanel`.
6. `command.ts`: thêm `profile`, `me` (tham số là tên mục, có gợi ý) vào `BUILTINS` và bộ phân tích; `passkeys`, `sessions`, `telegram` điều hướng tới mục tương ứng và cuộn tới đúng khối (D1). Cập nhật `helpCommands.ts`, `keys.ts` (ctx mới `profile`, `profileSide`).
7. `Header.tsx`: tên người dùng thành nút mở profile, bỏ hai nút `passkeys`, `telegram`. Thêm "Profile" vào `Toolbar` (`App.tsx:1489`).

**Tham chiếu**: `AdminView.tsx:78-212`, `admin.ts`, `Lazy.tsx` (`lazyView`), ba file dialog, `Header.tsx` quanh khối `User:`.

**Kiểm chứng**

- Test đơn vị: phân tích route, alias và mục sai; breadcrumb; viewer mở được; dev mode chỉ có Preferences.
- Chuyển test của ba dialog sang panel, không giảm số trường hợp.
- Sửa e2e dùng `.dialog-passkeys`, `:sessions` và nút `passkeys`: `hack/e2e/local-passkey.spec.mjs:58,85,144`, `hack/e2e/local.spec.mjs:180,840`.
- `make lint test-web build size`.

**Tránh**

- Không đòi quyền admin ở bất kỳ mục nào.
- Phím `d` trong danh sách passkey và phiên chỉ ăn khi danh sách đó có focus; hai danh sách cùng trang, đừng để một phím xoá tác động nhầm danh sách.
- Không để poll 2 giây của Telegram chạy khi đang ở mục khác.

---

## Phase 2: Preferences và AI

> **How this serves the primary goal:** người dùng tự chỉnh cách k9w hiển thị cho mình, và thiết lập đó đi theo tài khoản sang máy khác.

**Làm gì**

1. Hai khoá mới ở `internal/prefs/prefs.go` và `SYNCED_KEYS`:
   - `k9w.timezone`: `"browser"` hoặc tên IANA (`time.LoadLocation`, từ chối `Local` và rỗng như `config.ValidateTimezone`); vắng mặt = theo server.
   - `k9w.start`: địa chỉ nội bộ, tối đa 512 ký tự, bắt đầu bằng `/ns/` hoặc `/c/`, không có ký tự điều khiển, `//` hay `\`; vắng mặt = overview.
2. `web/src/timezone.ts`: `currentTimezone()` trả múi giờ cá nhân nếu có, rồi mới tới server; `"browser"` là giờ trình duyệt dù server đã đặt. Mọi hàm `format*` đã đi qua đây nên không sửa từng màn. Nghe `onPrefsApplied`. Sửa câu "Change display timezone in Admin → Server" ở `StatsView.tsx:209` để trỏ tới profile.
3. Trang mở đầu: chỉ khi vào địa chỉ gốc `/` (`createRouter`/`resolve` trong `router.ts`). Giá trị phải qua `routeOf` của `bookmarks.ts:34`; sai thì về overview. Ô chọn: Overview, Pulses, một bookmark, hoặc "trang tôi vừa xem".
4. Mục Preferences gồm theme (mở `ThemePicker`), múi giờ (`Select` + `timezoneOptions`), trang mở đầu, xuống dòng (`readWrap`/`writeWrap`), và "Reset to defaults" có xác nhận, xoá các `SYNCED_KEYS` rồi `notifyPrefsApplied()` và `prefChanged()`.
5. Mục AI gồm model mặc định (`k9w.ai.model`), nút mở `KeysDialog`, số hội thoại đã lưu, "Delete all my conversations" có xác nhận. Xoá lần lượt bằng `deleteConversation`, theo mẫu `endAllOthers` của `SessionsDialog`: cái đã mất thì bỏ qua, lỗi thì dừng và báo còn bao nhiêu.

**Tham chiếu**: `prefs.go:64-130`, `prefs.ts`, `text/wrap.ts`, `timezone.ts:13-32`, `bookmarks.ts:34`, `docs/api.md:184-200`.

**Kiểm chứng**

- Go: bảng giá trị hợp lệ và không hợp lệ của từng khoá, gồm `//evil`, `https://…`, `/ns/../..`, múi giờ bịa.
- Web: thứ tự ưu tiên cá nhân > server > trình duyệt; tải lại trang giữ lựa chọn; link sâu không bị trang mở đầu ghi đè; không có vòng lặp điều hướng.
- e2e: đặt múi giờ ở trình duyệt A, đăng nhập ở trình duyệt B thấy cùng múi giờ.

**Tránh**

- Không đổi múi giờ dùng cho tin Telegram, backup hay số liệu phía server.
- Không dùng `location.href` với `k9w.start`; chỉ đưa qua router.

---

## Phase 3: Tự quản lý authenticator và recovery code

> **How this serves the primary goal:** đổi điện thoại hoặc hết recovery code là lý do hay gặp nhất phải nhờ admin reset 2FA; phase này để người dùng tự làm.

**Làm gì**

1. ADR `docs/decisions/0024-self-service-factors.md`, thay dòng 60 của ADR 0013.
2. Bốn route `POST` trong `serveAuth`, đều cần phiên đầy đủ, Origin, CSRF và step-up ≤ 5 phút (chép thứ tự kiểm tra của `managePasskey`):

| Route | Body | Trả về | Phiên khác |
|---|---|---|---|
| `/api/auth/totp/change/begin` | `{}` | `{secret, otpauthUrl, pending}` | — |
| `/api/auth/totp/change/finish` | `{pending, code}` | `{}` | kết thúc nếu thay TOTP cũ; giữ nếu chỉ thêm |
| `/api/auth/totp/remove` | `{}` | `{}` | kết thúc |
| `/api/auth/recovery-codes` | `{}` | `{recoveryCodes}` | giữ |

3. `pending` là chuỗi niêm phong bằng khoá TOTP với AAD riêng, chứa secret, username, ID tài khoản, epoch, `loginRef` và hạn 10 phút. Không để secret trong cookie như `handleEnroll`: trong app đang chạy, một request nền có thể ghi đè cookie và làm mất secret đang chờ. Gắn với `loginRef` chứ không phải SID, vì step-up giữa chừng đổi SID.
4. `finish`: giới hạn số lần sai bằng `sessionAttempt`, so mã bằng `matchTOTP`, ghi `LastStep`, tất cả trong một `users.Update` có `p.matches`. Recovery code giữ nguyên khi thêm hoặc thay TOTP.
5. `remove`: từ chối `ErrLastFactor` khi không còn passkey **dùng được** (`usablePasskeys`, không phải `len(Passkeys)`). Kết thúc phiên khác và cấp cookie mới đúng trình tự của `handlePasskeyDelete`, gồm `table.rotate` trước khi lưu epoch.
6. `recovery-codes`: thay toàn bộ 10 mã bằng `newRecoveryCodes`; mã cũ chết ngay.
7. Audit: dùng `TOTPEnroll` với `step=added|replaced|removed`; thêm action `recovery_codes_renew`.
8. Web: khối Authenticator (Set up / Move to a new device / Remove) và Recovery codes ("7 of 10 left", Make new codes). Lấy QR từ `auth/qr.ts`, ô nhập từ `CodeInput`, màn hiện mã từ luồng `codes` của `PasskeysDialog`. Đổi phiên thì gọi qua `rotateSession` hoặc làm mới phiên như khi xoá passkey, để CSRF và socket theo kịp.
9. Sửa dòng hướng dẫn cụt ở Telegram thành nút "Set up authenticator", và câu "cannot add an authenticator app later" ở `guide/en.ts` và `docs/security.md:152`.

**Kiểm chứng**

- Go: thiếu step-up, step-up cũ 6 phút, sai CSRF, sai Origin, `pending` của tài khoản khác / hết hạn / epoch cũ, dùng lại mã, hai `finish` song song, gỡ yếu tố cuối, passkey sai host không được tính, hai replica.
- Đổi TOTP làm cửa sổ Telegram 30 phút và link Secret đang chờ mất hiệu lực (dấu vân TOTP trong `auth/telegram.go:32`); viết test giữ điều này.
- e2e `local-passkey`: tài khoản chỉ có passkey thêm authenticator, ghép Telegram được, đổi sang "máy mới", mã cũ bị từ chối.

**Tránh**

- Không nới `handleEnroll`: nó chấp nhận cookie mới qua bước mật khẩu.
- Recovery code không bao giờ là step-up. Người đã mất hết yếu tố vẫn phải nhờ admin; ghi rõ câu này trên trang.

---

## Phase 4: Activity và checklist bảo mật

> **How this serves the primary goal:** người dùng trả lời được "tài khoản của tôi có ổn không" mà không cần hỏi admin.

**Làm gì**

1. `audit.Query` thêm `Account string`: khớp khi `User == Account`, hoặc `Resource == "users" && Name == Account`. Áp dụng cho cả `Read` và `Ring.Query` qua `match`.
2. `GET /api/auth/activity?before=&limit=` trong `internal/app`, gắn cùng cách `telegramAPI.mountAuth`. `Account` luôn lấy từ phiên. Nhận đúng hai tham số trên, `limit` tối đa 200. Sự kiện do người khác làm thì bỏ `sourceIP` và `detail` (D5). Trả kèm `source`, `since` của `auditReader`; không trả `webhook`. Không có gì để đọc thì `501`, giao diện ghi "not kept on this server".
3. Mục Activity: bảng thời gian, việc, đối tượng, nơi, kết quả; nút "Load more"; lọc All / Sign-in & security / Changes. Nguồn `memory` thì ghi "only what this k9w pod has kept since …".
4. Mục Overview: tên, nhóm, quyền từng cluster (dùng `roleLabel` và `ClusterInfo`), số phiên đang mở. Checklist tính hoàn toàn từ các API đã có:
   - có ít nhất hai yếu tố (authenticator + passkey, hoặc hai passkey);
   - còn ≥ 3 recovery code;
   - không có passkey bị đánh dấu hỏng hoặc không dùng được ở địa chỉ này;
   - đã ghép Telegram (gợi ý, không phải cảnh báo);
   - đang có nhiều hơn một phiên (thông tin).

**Tham chiếu**: `auditapi.go:43-107`, `audit/file.go:120-190,275`, `audit/ring.go:66`, `adminAudit.ts`, `AuditView.tsx`.

**Kiểm chứng**

- Người A gọi với `?user=B`, `?account=B` vẫn chỉ nhận của A; cluster admin cũng vậy.
- Tài khoản xoá rồi tạo lại cùng tên: nhật ký khoá theo tên, nên người mới sẽ thấy việc của người cũ. Chặn bằng cách bỏ mọi sự kiện cũ hơn lần `user_add` gần nhất của tên đó; có test.
- Sự kiện của admin không lộ IP và `detail`.

**Tránh**

- Không mở rộng quyền của `/api/admin/audit`.
- Không hiện "đăng nhập thành công" từ `audit.Login` của tài khoản có 2FA; hiện sự kiện của bước cuối.

---

## Phase 5: Tin bảo mật qua Telegram

> **How this serves the primary goal:** người dùng biết ngay khi có người vào hoặc thay đổi tài khoản mình, không phải tự nhớ mở trang ra xem.

**Làm gì**

1. `Pairing` thêm `Bot string` (hash token, ghi lúc `ClaimPairCode`) và `MuteSecurity bool`, đều `omitempty`. Bản ghi cũ không có `Bot`: thử lần lượt các bot đã cấu hình, bot nào gửi được thì lưu lại.
2. Đánh dấu thiết bị lạ: ở bước đăng nhập **hoàn tất** (`signedIn`, `handler.go:259`), xét cookie thiết bị bằng `readDevices` trước khi `rememberDevice`, rồi ghi `device=new` vào `Detail` của sự kiện audit thành công. `signedIn` có bốn nơi gọi, kiểm từng nơi; không báo ở lần đăng ký đầu tiên.
3. `alertTee` (`internal/app/alerts.go:34`) chuyển các sự kiện sau vào `alerts.Service.NotifyAccount(user, kind, at, ip)`: đăng nhập từ trình duyệt lạ; đổi mật khẩu; thêm, đổi, gỡ authenticator hoặc passkey; tạo lại recovery code; tài khoản bị khoá chờ; ghép hoặc huỷ ghép Telegram; admin reset, khoá hoặc đổi nhóm.
4. Gửi từ chính replica ghi sự kiện, qua một hàng đợi có giới hạn và một worker; không chờ Telegram trong request đăng nhập. `sendMessage` không đụng `getUpdates` nên không cần leader.
5. Chống dồn tin: khoá chờ tối đa một tin mỗi 15 phút, mọi loại tối đa 20 tin mỗi giờ mỗi tài khoản, vượt thì một tin gộp.
6. Nội dung: việc gì, lúc nào, IP, trình duyệt, "Not you? Open k9w > Profile > Security". Không có mã, link đăng nhập hay nút thao tác. Mọi giá trị qua `escape`.
7. `PUT /api/auth/telegram/notices {"security": bool}` qua `authedWrite`; tắt thì cần step-up và bot gửi tin cuối (D4). Huỷ ghép phải gửi bằng `Pairing` vừa bị xoá mà `Unpair` trả về, vì lúc đó không còn tra được.
8. Web: công tắc trong mục Telegram và nút "Send a test message" có giới hạn tần suất.

**Tham chiếu**: `alerts/engine.go:28` (mẫu hàng đợi không chặn), `alerts/private.go:314,531,598`, `alerts/telegram.go:216`, `alerts/token.go`, ADR 0021.

**Kiểm chứng**

- Telegram giả trong test: đúng người, đúng bot, bot bị chặn (403) không làm đăng nhập lỗi hay chậm; hàng đợi đầy thì bỏ và ghi log.
- Tài khoản xoá rồi tạo lại không nhận tin của người cũ (`matchesUserID`).
- Đọc và ghi lại bản ghi `Pairing` cũ; backup rồi restore giữ công tắc.

**Tránh**

- Không gửi vào nhóm cảnh báo của cluster.
- Không phụ thuộc công tắc alerts của cluster; không có bot nào thì ẩn công tắc và nói lý do.
- Lệnh CLI `k9w user …` chạy ở tiến trình khác nên không gửi tin; ghi vào tài liệu.

---

## Phase 6: Kiểm chứng và tài liệu

> **How this serves the primary goal:** chứng minh một viewer bình thường làm được hết mọi việc trên trang ở bản chạy thật, và tìm được hướng dẫn.

1. Kịch bản e2e trọn vẹn với tài khoản **viewer**: mở trang từ header → Overview báo thiếu yếu tố dự phòng → thêm passkey → đổi authenticator → tạo lại recovery code → đổi múi giờ → xem Activity thấy các việc vừa làm → đổi mật khẩu → đăng nhập lại, lựa chọn còn nguyên.
2. Soi lại code:
   - `git grep -nE "PasskeysDialog|SessionsDialog|TelegramDialog" web/src` không còn gì;
   - danh sách khoá ở `prefs.go` và `SYNCED_KEYS` khớp nhau (thêm test so hai danh sách nếu chưa có);
   - không route mới nào nhận tên tài khoản từ client.
3. `/security-review` trên nhánh, trọng tâm Phase 3 và 4.
4. Tài liệu: `docs/api.md`, `security.md`, `features.md`, `keybindings.md`, `architecture.md`, `wiki/`, hướng dẫn trong app (`guide/en.ts`, kể cả `need`), `CHANGELOG.md`, ADR 0024 vào `decisions/README.md`, mock server `web/mock/server.mjs`.
5. Cổng chạy một lần cho cả nhánh: `make lint test build size vuln`, helm lint, e2e mọi mode. Push một lần.

## Thứ tự và khả năng tách

Phase 1 trước tất cả. Phase 2, 3, 4 độc lập nhau. Phase 5 sau Phase 3 (dùng sự kiện mới) và dùng công tắc trong mục Telegram của Phase 1. Có thể phát hành ngay sau Phase 1 + 3 nếu cần sớm.

## Chưa làm

- Email, avatar, tên hiển thị: k9w không gửi mail, và tên tự đặt dễ dùng để giả người khác trong audit.
- API token cá nhân: mở một đường vào mới ngoài trình duyệt, cần thiết kế bảo mật riêng.
- Đồng bộ bookmark theo tài khoản: 100 bookmark vượt hạn 8 KiB của preferences, cần kho riêng.
- Tự đặt phím tắt; đổi ngôn ngữ giao diện.
- Xem token AI đã dùng của mình.
- Profile cho tài khoản chưa được cấp cluster nào (màn `NoAccess` nằm ngoài `App`).
