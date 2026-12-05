// Hướng dẫn sử dụng bằng tiếng Việt. Cùng mục, cùng khối và cùng phím với en.ts.
import type { Section } from "./content";

export const vi: Section[] = [
  {
    id: "start",
    title: "Bắt đầu",
    summary: "k9w là k9s trong một tab trình duyệt: điều khiển các cụm của bạn bằng bàn phím.",
    blocks: [
      { h: "Màn hình, từ trên xuống" },
      {
        table: [
          ["Header", "Cụm, người dùng, phiên bản, phím của màn hình, CPU và bộ nhớ, tình trạng cụm"],
          ["Khung chính", "Màn hình hiện tại; tiêu đề ghi tài nguyên, namespace và số dòng: `Pods(default)[12]`"],
          ["Breadcrumb", "Vị trí hiện tại, ví dụ `<deployments> <pods>`; bấm một mục để quay lại"],
          ["Dòng trạng thái", "Thông báo, lỗi và trạng thái kết nối"],
        ],
      },
      { h: "Phút đầu tiên" },
      { text: "k9w mở ra ở trang tổng quan cụm ([[health]]): những gì cần chú ý, các namespace của bạn, các node và cảnh báo gần đây. Hãy bắt đầu từ đó." },
      {
        keys: [
          ["1-4 Tab", "Chọn một khối của trang tổng quan: cần chú ý, namespace, cụm, sự kiện"],
          ["j k", "Di chuyển con trỏ xuống, lên"],
          ["Enter", "Mở dòng đang chọn: pod lỗi trong danh sách của nó, các pod của một namespace"],
          [":pods", "Mở danh sách pod (gõ `:` rồi `pods`, rồi `Enter`)"],
          ["Esc", "Quay lại một cấp"],
          ["?", "Phím tắt của màn hình hiện tại"],
          [":guide", "Hướng dẫn này"],
        ],
      },
      { tip: "Không biết làm gì tiếp? Nhấn `?`: nó luôn đúng với màn hình đang mở. Trong hướng dẫn này, `/` để tìm." },
    ],
    children: [
      {
        id: "tasks",
        title: "Việc thường làm",
        summary: "Mỗi màn hình là danh sách một loại đối tượng: mở bằng `:`, đến một dòng, nhấn một chữ cái.",
        blocks: [
          {
            keys: [
              [":pods all", "Mọi pod bạn được xem, ở tất cả namespace"],
              ["/ crash", "Chỉ giữ các dòng có chữ `crash`"],
              ["d", "Vì sao nó lỗi? Describe dòng đó, kèm event"],
              ["l p", "Log của nó, hoặc log của lần chạy đã crash"],
              ["s", "Mở shell trong pod"],
              ["shift-x", "Những gì thuộc về nó ([[related]])"],
              ["shift-j", "Ai là owner của nó: pod, ReplicaSet, Deployment"],
              ["!", "Cụm có khoẻ không? ([[health]])"],
              [":can-i", "Ở đây tôi được làm gì?"],
              ["shift-b", "Lưu màn hình này thành dấu trang"],
              ["a", "Hỏi trợ lý, khi đã bật ([[assistant]])"],
            ],
          },
          { h: "Bạn quen k9s?" },
          {
            list: [
              "`w` hiện thêm cột, không phải `ctrl-w` (trình duyệt dùng nó để đóng tab).",
              "`ctrl-a` đánh dấu mọi dòng đang hiện.",
              "`ctrl-shift-x` đóng shell, còn `:q` không thoát.",
              "`:ctx` chuyển giữa các cluster quản trị viên đã thêm.",
              "`shift-f` tạo một liên kết, không phải cổng trên máy.",
            ],
          },
        ],
      },
      {
        id: "account",
        title: "Đăng nhập",
        summary: "Tên người dùng, mật khẩu và yếu tố thứ hai: mã xác thực hoặc passkey.",
        blocks: [
          { h: "Cách thiết lập tài khoản mới" },
          {
            steps: [
              "Mở liên kết thiết lập (enrollment link) quản trị viên gửi. Liên kết dùng một lần, trong 72 giờ.",
              "Chọn mật khẩu: ít nhất 12 ký tự, không phổ biến hay quá đơn giản, không chứa tên người dùng.",
              "Thiết lập yếu tố thứ hai: ứng dụng xác thực, hoặc passkey (vân tay, khuôn mặt, khoá màn hình, khoá bảo mật).",
              "Cất mã khôi phục: mỗi mã đăng nhập được một lần nếu mất điện thoại hoặc khoá.",
            ],
          },
          { warn: "Liên kết báo đã được dùng mà bạn chưa dùng: hãy báo quản trị viên." },
          {
            keys: [
              [":logout", "Đăng xuất phiên này (cũng là nút `logout` trên header)"],
              [":logout-all", "Đăng xuất mọi nơi; xoá luôn hội thoại trợ lý đã lưu"],
              [":passwd", "Đổi mật khẩu; mọi phiên kết thúc"],
              [":passkeys", "Passkey của tôi ([[security]])"],
              [":sessions", "Bạn đang đăng nhập ở đâu"],
            ],
          },
          { text: "k9w thao tác với Kubernetes dưới danh nghĩa của bạn: bạn chỉ thấy và thay đổi những gì RBAC cho phép. Lỗi 403 nghĩa là Kubernetes từ chối. Đặt lại mật khẩu cũng bằng một liên kết mới. Chế độ dev không có đăng nhập: k9w dùng kubeconfig của server." },
        ],
      },
      {
        id: "security",
        title: "Passkey, phiên và khoá chờ",
        summary: "Bạn được đăng nhập bao lâu, khi nào k9w hỏi lại, và làm gì khi phải chờ.",
        blocks: [
          { h: "Phiên đăng nhập" },
          {
            list: [
              "Phiên kết thúc sau 30 phút không hoạt động và tối đa 12 giờ (quản trị viên đổi được thời gian chờ).",
              "Header đếm ngược và cảnh báo trước 10 phút; đăng nhập lại thì quay về đúng trang.",
              "Trong `:sessions`, `j` `k` chọn phiên, `d` hoặc `ctrl-d` kết thúc nó.",
            ],
          },
          { h: "Xác minh hai lớp lại (step-up)" },
          { text: "Thay đổi, mở shell, xem Secret hay port forward cần mã hoặc passkey trong 15 phút gần nhất; thay đổi tài khoản và quản trị cần 5 phút. Hộp thoại \"Verify it's you\" hỏi rồi thực hiện thao tác." },
          { h: "Passkey" },
          {
            keys: [
              ["a", "Trong `:passkeys`: thêm (đặt tên theo thiết bị); tối đa 10"],
              ["r", "Đổi tên"],
              ["d ctrl-d", "Xoá; các phiên khác của bạn kết thúc"],
            ],
          },
          {
            list: [
              "Passkey phải xác minh bạn (PIN, vân tay hoặc khuôn mặt) thì mới thêm được hay xác nhận thao tác.",
              "Cần HTTPS với tên máy chủ, hoặc `localhost`, và chỉ dùng được ở đúng tên lúc tạo. Với địa chỉ IP hãy dùng ứng dụng xác thực.",
              "Passkey có bộ đếm đi lùi có thể đã bị sao chép: nó bị khoá và các phiên của bạn kết thúc.",
              "Tài khoản bắt đầu bằng passkey không thêm được ứng dụng xác thực. Không xoá được yếu tố thứ hai duy nhất.",
            ],
          },
          { tip: "Hãy thêm passkey thứ hai hoặc giữ ứng dụng: mã khôi phục đăng nhập được nhưng không xác nhận được thay đổi." },
          { h: "Bị khoá chờ" },
          {
            list: [
              "Sai mật khẩu hoặc mã thì phải chờ: 1 phút sau lần thứ ba, 5 phút sau lần thứ tư, sau đó 30 phút. Đăng nhập được là hết chờ.",
              "Thời gian chờ tính theo tài khoản và địa chỉ, nên người khác dò từ nơi khác không khoá được bạn.",
              "Trình duyệt đã đăng nhập đủ hai bước được ghi nhớ 90 ngày, kể cả khi tài khoản đang bị dò.",
              "Đăng nhập xong bạn được báo số lần thử sai. Quản trị viên xoá thời gian chờ bằng `u` ([[users]]).",
            ],
          },
          { tip: "Mất cả yếu tố thứ hai lẫn mã khôi phục? Nhờ đặt lại xác thực hai lớp." },
        ],
      },
    ],
  },
  {
    id: "move",
    title: "Di chuyển",
    summary: "Các phím dùng được ở mọi màn hình.",
    blocks: [
      {
        keys: [
          ["j ↓ / k ↑", "Xuống / lên"],
          ["g Home / G End", "Đầu / cuối"],
          ["ctrl-f pgdn / ctrl-b pgup", "Trang sau / trang trước"],
          ["Enter", "Đi sâu vào hoặc mở"],
          ["Esc", "Đóng thứ trên cùng, nếu không thì quay lại một cấp"],
          [":", "Thanh lệnh ([[commands]])"],
          ["/", "Lọc hoặc tìm kiếm"],
          ["?", "Trợ giúp của màn hình này"],
        ],
      },
      { h: "Esc đóng theo thứ tự" },
      {
        steps: [
          "Bảng trợ giúp, hộp thoại, thanh lệnh hoặc ô lọc.",
          "Bộ lọc hoặc tìm kiếm đang bật, rồi các dòng đã đánh dấu.",
          "Một cấp breadcrumb.",
        ],
      },
      { text: "Màn hình mở bằng `:`, phím namespace `0`-`9` hoặc gõ URL bắt đầu một chồng mới (như k9s): `Esc` không có chỗ quay lại, nhưng nút Back của trình duyệt vẫn dùng được. Chuột cũng dùng được: bấm để chọn, bấm đúp để mở, cuộn để di chuyển con trỏ." },
      { tip: "Phím tắt không chạy khi bạn đang gõ trong ô nhập, terminal hay trình sửa YAML. `Esc` để rời ô nhập." },
      { tip: "Phím gõ lúc hộp thoại đang tải được giữ cho nó: chữ và `Enter` đầu tiên vào ô nhập, `Esc` huỷ." },
      { tip: "Danh sách chọn trong biểu mẫu mở bằng `Enter`, `Space` hoặc `↓`: `j`/`k` hay phím mũi tên để di chuyển, `Enter` để chọn, gõ một chữ để nhảy tới, `/` để lọc. `Esc` đóng danh sách trước, rồi mới đến hộp thoại." },
    ],
    children: [
      {
        id: "commands",
        title: "Thanh lệnh",
        summary: "Nhấn `:`, gõ, nhấn `Enter`. `Tab` hoặc `→` nhận gợi ý màu xám, `↑` `↓` đổi gợi ý.",
        blocks: [
          { h: "Tài nguyên và màn hình" },
          {
            keys: [
              [":<resource>", "Mở danh sách: `:pods`, `:svc`, `:deploy`, `:no`, `:cm`, mọi custom resource"],
              [":<resource> <ns>", "Trong namespace `<ns>`; `all` hoặc `-A` cho mọi namespace"],
              [":ns", "Danh sách namespace"],
              [":ns <name>", "Đổi namespace, giữ loại tài nguyên"],
              [":ctx", "Bộ chọn cluster ([[multicluster]])"],
              [":ctx <id>", "Chuyển sang cluster đó"],
              [":helm", "Helm release ([[helm]])"],
              [":pf", "Các port forward của bạn ([[portforward]])"],
              [":pulses [ns|all]", "Bảng tổng quan cụm ([[health]])"],
              [":bm", "Dấu trang ([[filters]])"],
              [":rbac", "Các ClusterRole; `:rbac <clusterrole>` hoặc `:rbac <ns>/<role>` xem quy tắc"],
              [":xray <res> [ns|all]", "Cây XRay của pod, workload, job, cronjob hoặc service"],
              [":can-i [ns]", "Bạn được làm gì ([[related]])"],
            ],
          },
          { h: "Ứng dụng và tài khoản" },
          {
            keys: [
              [":theme", "Chọn giao diện ([[themes]])"],
              [":help", "Bảng trợ giúp"],
              [":guide", "Hướng dẫn này"],
              [":about", "Phiên bản, giấy phép và kho mã"],
              [":logout", "Đăng xuất; `:logout-all` đăng xuất mọi nơi"],
              [":sessions", "Bạn đang đăng nhập ở đâu"],
              [":passwd", "Đổi mật khẩu"],
              [":passkeys", "Passkey của tôi"],
              [":ai", "Trợ lý toàn màn hình (khi đã bật)"],
              [":aikeys", "Khoá API của tôi cho trợ lý"],
              [":q", "Chỉ nhắc đóng tab"],
            ],
          },
          { h: "Quản trị" },
          {
            keys: [
              [":admin", "Bảng quản trị ([[admin]]); `:admin <section>` mở một mục"],
              [":users", "Users"],
              [":audit", "Audit log"],
              [":settings", "Security"],
              [":aiadmin", "AI"],
              [":stats", "Statistics"],
              [":backup", "Backup"],
            ],
          },
          { text: "Có thể gõ tài nguyên ở dạng số nhiều (`deployments`), kind (`deployment`), tên ngắn (`deploy`) hoặc `resource.group` khi hai group trùng tên." },
          { tip: "Thanh địa chỉ đi theo màn hình, nên có thể đánh dấu trang hoặc gửi cho đồng nghiệp." },
        ],
      },
      {
        id: "multicluster",
        title: "Nhiều cluster",
        summary: "`:ctx` giống màn hình contexts của k9s, cho các cluster quản trị viên đã thêm.",
        blocks: [
          { h: "Cách chuyển cluster" },
          {
            steps: [
              "Nhấn `:` rồi gõ `ctx`, hoặc bấm nút `⇄` cạnh tên cluster trên header.",
              "Di chuyển bằng `j` `k`; `/` để lọc. Mỗi dòng cho biết trạng thái và phiên bản.",
              "Nhấn `Enter` để chuyển, `Esc` để đóng. `:ctx prod` chuyển ngay. Cluster mới mở ra ở trang tổng quan của nó.",
            ],
          },
          {
            list: [
              "Cluster nằm trong địa chỉ (`/c/<id>/...`): mỗi tab xem một cluster, dấu trang cũng giữ nó.",
              "Nhãn ngắn và màu (nếu quản trị viên đặt) giúp phân biệt production với cụm thử nghiệm: hiện trên header, trong bảng chọn và `:about`. `/` trong bảng chọn cũng tìm theo nhãn.",
              "Vai trò của bạn có thể khác nhau giữa các cluster và namespace; cluster không được cấp thì không hiện.",
            ],
          },
        ],
      },
      {
        id: "health",
        title: "Tổng quan, Pulses và tình trạng cụm",
        summary: "Trang k9w mở ra, bảng tổng quan theo loại, và một dòng chẩn đoán trên header.",
        blocks: [
          { h: "Tổng quan cụm" },
          { text: "k9w mở ra ở trang này, khi chuyển cluster cũng vậy; `:overview` hoặc bấm tên cluster để quay lại. Bốn khối: những gì cần chú ý (crash loop, lỗi kéo image, OOM kill, pod Pending lâu, workload thiếu bản sao, node, PVC đang chờ, Job lỗi), mỗi namespace một dòng, cụm và các node, sự kiện Warning và thay đổi trong một giờ qua. Trang được đọc lại mỗi 10 giây, bằng quyền của bạn: nếu bạn chỉ có quyền ở vài namespace thì chỉ các namespace đó được tính." },
          {
            keys: [
              [":overview", "Mở trang (cũng là `:ov`, `:home`)"],
              ["1-4", "Đến một khối; `Tab` và `shift-Tab` cũng được"],
              ["j k", "Di chuyển trong khối"],
              ["Enter", "Mở dòng: đối tượng trong danh sách của nó với con trỏ ở đó, các pod của một namespace, các node"],
              ["d", "Describe đối tượng của dòng"],
              ["/", "Lọc khối"],
              ["Esc", "Xóa bộ lọc, nếu không thì quay lại"],
            ],
          },
          { h: "Pulses" },
          {
            keys: [
              [":pulses", "Mỗi loại một ô với số tốt và xấu, kèm CPU và bộ nhớ"],
              ["n", "Chọn namespace (`:pulses <ns>` cũng được)"],
              ["0-9", "Mở danh sách của ô"],
              ["Tab", "Ô tiếp theo; phím mũi tên cũng được"],
              ["Enter", "Mở ô đang chọn"],
              ["Esc", "Quay lại"],
            ],
          },
          { h: "Chẩn đoán cụm" },
          { text: "Header hiện `● Healthy`, hoặc `▲` kèm điều đang sai: node, pod lỗi, sự kiện Warning trong 15 phút, API server và metrics-server. Đọc bằng quyền của bạn, phần không được đọc ghi \"no access\"." },
          {
            keys: [
              ["!", "Mở chi tiết (hoặc bấm vào dòng)"],
              ["j k", "Đi qua các phát hiện, nặng nhất trước"],
              ["Tab", "Chuyển giữa tóm tắt và phát hiện"],
              ["Enter", "Mở đối tượng"],
              ["a", "Hỏi trợ lý về các phát hiện"],
              ["r", "Đọc lại"],
              ["Esc", "Đóng"],
            ],
          },
          { tip: "Cửa sổ hẹp thì dòng chẩn đoán ẩn cùng biểu đồ; `!` vẫn dùng được." },
        ],
      },
    ],
  },
  {
    id: "lists",
    title: "Danh sách tài nguyên",
    summary: "Sắp xếp, xem và thao tác trên các dòng.",
    blocks: [
      {
        keys: [
          ["/", "Lọc dòng ([[filters]])"],
          ["shift-n shift-a shift-s shift-r shift-t", "Sắp xếp theo Name, Age, Status, Ready, Restarts; nhấn lại để đảo"],
          ["shift-c shift-m", "Pod và node: sắp theo CPU hoặc bộ nhớ (cần metrics-server)"],
          ["w", "Hiện thêm cột (wide)"],
          ["d / y", "Describe / YAML ([[text]])"],
          ["l p", "Log, log lần chạy trước (pod và container)"],
          ["shift-l", "Log của mọi container trong pod"],
          ["s", "Shell vào pod hoặc container"],
          ["shift-f", "Port forward pod, container hoặc Service"],
          ["shift-j", "Nhảy tới owner của dòng"],
          ["shift-x", "XRay của pod, workload hoặc service"],
          ["shift-b", "Đánh dấu trang danh sách này"],
          ["space", "Đánh dấu dòng ([[bulk]])"],
          ["e ctrl-d", "Sửa, xoá (khi bạn được ghi)"],
          ["0-9", "Phím tắt namespace"],
          ["!", "Chẩn đoán cụm"],
          ["a", "Trợ lý"],
        ],
      },
      { h: "Phím tắt namespace" },
      { text: "`0` là mọi namespace, `1` là `default`, `2`-`9` là các namespace bạn mở gần đây trên trình duyệt này. Header liệt kê chúng." },
      { h: "Những gì bạn thấy" },
      {
        list: [
          "Events mới nhất trước, có cột COUNT.",
          "Màn hình hẹp giữ NAME, STATUS, READY và những gì còn vừa; `w` hiện mọi cột.",
          "`[stale 12s]` nghĩa là cụm không trả lời: dòng bị làm mờ, k9w tự thử lại.",
          "`[RO]` trên header: vai trò của bạn chỉ được đọc; không gợi ý phím ghi và shell.",
          "Ký tự ẩn hoặc đổi chiều chữ được vẽ thành dấu như `‹U+202E›`.",
          "Volume có `USED` và `%USED` khi quản trị viên bật thống kê volume; `n/a` khi không có số liệu (cluster khác luôn vậy).",
        ],
      },
    ],
    children: [
      {
        id: "filters",
        title: "Lọc, sắp xếp và dấu trang",
        summary: "Nhấn `/` rồi gõ; bộ lọc và thứ tự sắp xếp nằm trong địa chỉ.",
        blocks: [
          {
            keys: [
              ["/web", "Các dòng chứa `web` (không phân biệt hoa thường)"],
              ["/!web", "Các dòng không chứa"],
              ["/^(web|db)", "Biểu thức chính quy: dùng khi chuỗi có `^ $ * + ? | ( ) [ ] { }` hoặc `\\`"],
              ["/-r web.1", "Ép dùng biểu thức chính quy"],
              ["/-l app=web,tier!=db", "Theo label, lọc ở server (có `in (..)`, `notin (..)`, `k`, `!k`)"],
              ["/-f wb7", "So khớp mờ theo tên; chữ khớp được đánh dấu"],
              ["Esc", "Xoá bộ lọc"],
            ],
          },
          {
            list: [
              "Lọc label áp dụng khi gõ xong (`Enter` hoặc bấm ra ngoài); chỉ cho tài nguyên Kubernetes.",
              "Biểu thức sai hoặc không hỗ trợ (back-reference, lookaround, quá 200 ký tự) được giải thích và so như chữ thường.",
              "Dòng không có số CPU hay bộ nhớ xếp cuối.",
            ],
          },
          { h: "Dấu trang" },
          {
            keys: [
              ["shift-b", "Đặt tên và giữ màn hình này: cụm, tài nguyên, namespace, bộ lọc, thứ tự"],
              [":bm", "Liệt kê dấu trang"],
              ["Enter", "Mở"],
              ["r", "Đổi tên"],
              ["ctrl-d", "Xoá"],
            ],
          },
          { tip: "Dấu trang nằm trong trình duyệt này, mỗi tài khoản một danh sách, tối đa 100." },
        ],
      },
      {
        id: "bulk",
        title: "Đánh dấu và thao tác hàng loạt",
        summary: "Đánh dấu dòng như k9s, rồi một phím ghi tác động lên tất cả.",
        blocks: [
          {
            keys: [
              ["space", "Đánh dấu hoặc bỏ dấu"],
              ["ctrl-space", "Đánh dấu từ dòng đã đánh dấu gần nhất tới con trỏ"],
              ["ctrl-a", "Đánh dấu mọi dòng đang hiện (khi lọc: các dòng khớp)"],
              ["ctrl-\\", "Bỏ mọi dấu (`Esc` cũng được, khi không còn bộ lọc)"],
              ["ctrl-click shift-click", "Chuột: một dòng, hoặc cả đoạn"],
              ["ctrl-d", "Xoá mọi dòng đã đánh dấu"],
              ["ctrl-k s r", "Kill pod, scale, restart mọi dòng đã đánh dấu"],
              ["c u", "Node: cordon, uncordon mọi node đã đánh dấu"],
            ],
          },
          { h: "Cách xoá nhiều đối tượng" },
          {
            steps: [
              "Lọc danh sách, đánh dấu bằng `space` hoặc `ctrl-a`; tiêu đề đếm số dấu.",
              "Nhấn `ctrl-d`. Hộp thoại liệt kê đối tượng, namespace và số đang bị bộ lọc ẩn.",
              "Chọn propagation và gõ số lượng đối tượng.",
              "Theo dõi kết quả từng cái; `<Stop>`, `Esc` hoặc bấm ra ngoài dừng trước cái tiếp theo.",
            ],
          },
          { h: "Propagation khi xoá" },
          {
            table: [
              ["Background", "Mặc định: xoá đối tượng ngay, đối tượng con xoá sau"],
              ["Foreground", "Đối tượng con trước, đối tượng chính sau cùng"],
              ["Orphan", "Đối tượng con tiếp tục chạy"],
            ],
          },
          {
            list: [
              "Xoá và kill bắt gõ số lượng; thao tác khác hỏi khi hơn 5 đối tượng, hoặc có namespace hệ thống hay được bảo vệ.",
              "Mỗi đối tượng được kiểm tra và ghi audit riêng. Một cái bị từ chối không dừng cái khác; từ chối xác minh hai lớp hoặc hết phiên thì dừng.",
              "`e` `d` `y` `l` vẫn tác động lên dòng dưới con trỏ. Drain, set image, trigger, suspend chỉ làm một đối tượng.",
            ],
          },
        ],
      },
      {
        id: "related",
        title: "Đối tượng liên quan và quyền",
        summary: "Đi sâu, tới owner, xem cây, và kiểm tra bạn được làm gì.",
        blocks: [
          { h: "Enter mở gì" },
          {
            table: [
              ["Pods", "Các container của pod"],
              ["Containers", "Log của container đó"],
              ["Namespaces", "Các pod trong namespace đó"],
              ["Services", "Các pod mà service chọn"],
              ["Nodes", "Các pod trên node"],
              ["Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs", "Các pod của chúng"],
              ["CronJobs", "Các Job nó quản lý"],
              ["CustomResourceDefinitions", "Các đối tượng nó định nghĩa"],
              ["Role, ClusterRole", "Quy tắc của role (`d` và `y` vẫn dùng được)"],
              ["Loại khác", "Describe"],
            ],
          },
          { h: "Owner và XRay" },
          {
            keys: [
              ["shift-j", "Danh sách của owner, con trỏ đặt ở owner"],
              ["shift-x", "Cây XRay; hoặc `:xray <resource> [namespace|all]`, ví dụ `:xray deploy`"],
              ["Enter", "Trong XRay: container, log hoặc describe"],
              ["d y l p s", "Thao tác trên dòng"],
              ["/", "Lọc cây"],
            ],
          },
          { text: "Cây đi từ workload tới ReplicaSet hoặc Job, pod, container, kèm tên ServiceAccount, ConfigMap, Secret và claim của mỗi pod. Chỉ đọc, bằng quyền của bạn; namespace được bảo vệ bị bỏ ra." },
          { h: "Quy tắc và can-i" },
          {
            keys: [
              [":rbac", "Role và quy tắc: ✓ được phép, × không"],
              ["r", "Trên RoleBinding hoặc ClusterRoleBinding: role mà nó trỏ tới"],
              [":can-i [ns]", "Quyền của bạn trong namespace, cùng dạng bảng (hoặc `:cani`)"],
              [":can-i <verb> <resource>", "Kiểm tra một việc, trả lời yes hoặc no, ví dụ `:can-i delete deploy -n team`"],
            ],
          },
          { tip: "Thành viên `k9w:super-admin` thêm `--as <user>` để xem tài khoản khác; lần kiểm tra được ghi audit." },
        ],
      },
    ],
  },
  {
    id: "text",
    title: "Describe và YAML",
    summary: "Đọc một đối tượng: mô tả kèm event, hoặc YAML.",
    blocks: [
      {
        keys: [
          ["d / y", "Describe / YAML, từ danh sách"],
          ["/", "Tìm; kết quả tô sáng khi gõ"],
          ["n / shift-n", "Kết quả tiếp / trước"],
          ["w", "Bật/tắt xuống dòng"],
          ["h ← / l →", "Cuộn ngang"],
          ["e", "Sửa đối tượng ([[editor]])"],
          ["x", "Giải mã Secret (khi cho phép xem)"],
          ["a", "Hỏi trợ lý về nó"],
          ["Esc", "Xoá tìm kiếm, nếu không thì quay lại"],
        ],
      },
      {
        list: [
          "Giá trị Secret hiện là `********`. Giá trị đã giải mã bị ẩn lại sau 60 giây không thao tác hoặc khi chuyển tab.",
          "Describe do k9w tạo nên đôi chỗ khác `kubectl describe`.",
          "Đối tượng bị xoá khi bạn đang đọc được ghi `[deleted]`.",
        ],
      },
    ],
  },
  {
    id: "logsshell",
    title: "Log và shell",
    summary: "Đọc những gì container in ra, mở terminal bên trong, hoặc kết nối tới cổng của nó.",
    blocks: [{ text: "Cả ba thao tác dưới danh nghĩa bạn nên RBAC quyết định, và đều được ghi audit: [[logs]], [[shell]], [[portforward]]." }],
    children: [
      {
        id: "logs",
        title: "Log",
        summary: "`l` theo dõi log của pod, container hoặc cả workload.",
        blocks: [
          {
            keys: [
              ["l", "Theo dõi log (pod, container, workload, Service)"],
              ["p", "Lần chạy trước của container"],
              ["shift-l", "Mọi container của pod, gồm init container"],
              ["1-9", "Trong hộp chọn container: chọn; mục cuối là tất cả"],
            ],
          },
          { h: "Trong màn hình log" },
          {
            keys: [
              ["0", "200 dòng cuối rồi theo dõi (mặc định)"],
              ["1", "Từ đầu"],
              ["2 3 4 5 6", "1m, 5m, 15m, 30m, 1h gần nhất"],
              ["s", "Bật/tắt tự cuộn"],
              ["t", "Thời gian"],
              ["w", "Xuống dòng"],
              ["f", "Toàn màn hình"],
              ["shift-l", "Khoá cột: giữ vị trí cuộn ngang"],
              ["p", "Nhiều pod: hiện hoặc ẩn tiền tố `pod/container`"],
              ["/", "Lọc dòng: chữ hoặc biểu thức chính quy, `!` đảo"],
              ["m", "Chèn dòng đánh dấu kèm thời gian"],
              ["c", "Sao chép các dòng đang hiện"],
              ["ctrl-s", "Lưu thành file .log"],
              ["shift-c", "Xoá màn hình"],
              ["esc", "Thoát toàn màn hình, xoá bộ lọc, hoặc quay lại"],
            ],
          },
          { text: "Trên Deployment, StatefulSet, DaemonSet, ReplicaSet, Job hoặc Service, `l` gộp mọi pod, mỗi dòng có tiền tố màu. Tối đa 20 container; pod mới được thêm, pod mất được đánh dấu." },
          { tip: "Cuộn lên để đọc thì tự cuộn dừng; `G` về cuối và theo dõi tiếp." },
          { warn: "Màn hình giữ 5.000 dòng. Sau khi mất kết nối, dòng có thể lặp hoặc thiếu, và có dấu báo." },
        ],
      },
      {
        id: "shell",
        title: "Shell",
        summary: "`s` trên pod hoặc container mở terminal (bash, không có thì sh).",
        blocks: [
          {
            keys: [
              ["s", "Mở shell"],
              ["ctrl-shift-x", "Đóng và quay lại"],
              ["exit / ctrl-d", "Thoát từ bên trong"],
            ],
          },
          {
            list: [
              "Mọi phím đều vào container, kể cả `Esc` và `:`, nên vim và less dùng bình thường.",
              "Shell mở từ liên kết hoặc khi tải lại trang sẽ hỏi trước.",
              "Đóng sau 15 phút không nhập, tối đa 4 giờ, và sớm sau khi quyền của bạn bị gỡ.",
              "Mặc định tối đa 8 shell cùng lúc.",
            ],
          },
          { warn: "Server cần `--feature-exec`. Khi đóng, k9w gửi Ctrl-C và kết thúc đầu vào; chương trình toàn màn hình có thể vẫn chạy." },
        ],
      },
      {
        id: "portforward",
        title: "Port forward",
        summary: "Tới một cổng của pod qua liên kết do k9w tạo (trình duyệt không mở được cổng trên máy).",
        blocks: [
          { h: "Cách mở trang web của pod" },
          {
            steps: [
              "Nhấn `shift-f` trên pod, container hoặc Service.",
              "Chọn cổng (hoặc gõ) và xác nhận bằng yếu tố thứ hai.",
              "Dùng `<Open>` để mở tab mới hoặc `<Copy>`. Liên kết chỉ hiện lúc này.",
            ],
          },
          { h: "Cách kết nối cơ sở dữ liệu (TCP)" },
          {
            steps: [
              "Chọn `Type: TCP` trong hộp thoại.",
              "Trên máy của bạn chạy lệnh được hiện: `k9w port-forward --local-port 5432`.",
              "Dán liên kết khi được hỏi (hoặc `K9W_PF_LINK`, `--link-file`; `--ca-file` tin CA riêng).",
              "Cho client kết nối tới `127.0.0.1`.",
            ],
          },
          {
            keys: [
              ["shift-f", "Tạo forward mới"],
              [":pf", "Các forward của bạn: pod, cổng, loại, thời gian rảnh, byte, tuổi"],
              ["enter", "Trong `:pf`: hiện lại liên kết (chỉ cùng tab)"],
              ["ctrl-d / Delete", "Trong `:pf`: dừng"],
            ],
          },
          { h: "Giới hạn" },
          {
            list: [
              "Cần `--feature-port-forward` và quyền `create` trên `pods/portforward`.",
              "5 forward cùng lúc; kết thúc sau 15 phút rảnh, 12 giờ, khi đăng xuất, xác minh hai lớp mới, hoặc mất quyền.",
              "Liên kết chỉ HTTP và WebSocket, chạy sandbox không cookie: ứng dụng có đăng nhập riêng hay đường dẫn tuyệt đối như `/static/app.js` thường lỗi.",
              "TCP: tải chương trình `k9w` ở trang releases của dự án trên GitHub (hộp thoại có liên kết; các bản sau 0.1.0), hoặc tự build bằng `go build ./cmd/k9w`; 16 kết nối mỗi forward; proxy đòi đăng nhập riêng sẽ chặn.",
            ],
          },
          { warn: "Giữ liên kết như mật khẩu. Với TCP, mọi chương trình và người dùng trên máy bạn đều dùng được cổng đó." },
        ],
      },
    ],
  },
  {
    id: "writes",
    title: "Thay đổi tài nguyên",
    summary: "Sửa, xoá, scale và restart, khi server cho phép ghi.",
    blocks: [
      {
        keys: [
          ["e", "Sửa YAML ([[editor]])"],
          ["ctrl-d", "Xoá; gõ tên, chọn propagation ([[bulk]])"],
          ["ctrl-k", "Kill pod (xoá cưỡng bức)"],
          ["s", "Scale (deployment, statefulset, replicaset); trên pod `s` là shell"],
          ["r", "Rollout restart (deployment, statefulset, daemonset)"],
          ["x", "Giải mã Secret (cần `--feature-secret-reveal`)"],
          ["space", "Đánh dấu dòng để làm hàng loạt ([[bulk]])"],
        ],
      },
      {
        list: [
          "Mặc định k9w chỉ đọc (`--read-only=false` để bật ghi); RBAC của Kubernetes vẫn quyết định.",
          "Thay đổi cần xác minh hai lớp trong 15 phút gần nhất ([[security]]).",
          "Với vai trò viewer, header ghi `[RO]` và `?` ghi các phím đó là không được phép.",
          "Namespace được bảo vệ chỉ quản trị viên mới thay đổi được.",
        ],
      },
      { tip: "Trong hộp thoại, `Enter` xác nhận, `Esc` huỷ. Nút xoá chỉ bật khi tên gõ vào khớp." },
    ],
    children: [
      {
        id: "editor",
        title: "Trình sửa YAML",
        summary: "Trình soạn thảo vim trên đối tượng: `i` để gõ, `Esc` về chế độ normal.",
        blocks: [
          {
            keys: [
              [":w", "Áp dụng và ở lại"],
              [":wq", "Áp dụng rồi quay lại"],
              [":q", "Quay lại; hỏi nếu còn thay đổi chưa áp dụng"],
              ["ctrl-s", "Áp dụng rồi quay lại (mọi chế độ)"],
              ["u ctrl-r", "Hoàn tác, làm lại"],
            ],
          },
          { warn: "Áp dụng thay thế toàn bộ đối tượng, như `kubectl edit`: dòng bạn xoá thì bị xoá. `Esc` không bao giờ rời trình sửa." },
          { h: "Khi đối tượng đã đổi trong lúc đó" },
          {
            table: [
              ["<Reload>", "Lấy đối tượng mới, bỏ sửa đổi của bạn"],
              ["<Diff>", "So đối tượng hiện tại với văn bản của bạn"],
              ["<Keep editing>", "Ở lại; không lưu được cho đến khi tải lại"],
            ],
          },
          { text: "Chỉ đổi status hay số liệu quản lý thì không tính là xung đột, và không có force." },
          { h: "Thay đổi chưa lưu" },
          { text: "Rời trình sửa, hoặc mục Security, Server, AI của bảng quản trị khi còn sửa chưa lưu sẽ được hỏi trước, dù rời bằng cách nào: `<Save>` (`<Apply>`), `<Discard>` hoặc `<Cancel>`. Lưu lỗi thì bạn ở lại. Đóng tab hiện hộp hỏi của trình duyệt." },
          { tip: "Secret mở với giá trị thật và cần tính năng reveal." },
        ],
      },
      {
        id: "operate",
        title: "Node, rollout và CronJob",
        summary: "Các phím chỉ xuất hiện trong danh sách mà chúng tác động.",
        blocks: [
          {
            keys: [
              ["c", "Node: cordon (không nhận pod mới)"],
              ["u", "Node: uncordon"],
              ["r", "Node: drain"],
              ["i", "Đổi image của pod, workload hoặc CronJob"],
              ["h", "Lịch sử rollout (chỉ đọc)"],
              ["r", "Trong lịch sử: rollback về revision đó"],
              ["t", "CronJob: chạy ngay một Job"],
              ["s", "CronJob: suspend hoặc resume"],
            ],
          },
          { h: "Cách drain một node" },
          {
            steps: [
              "Nhấn `r` trên node, đặt grace period, timeout, DaemonSet, dữ liệu emptyDir, pod không có controller.",
              "Đọc kế hoạch: pod sẽ bị evict, pod ở lại, pod chặn.",
              "Nhấn `<Drain>`. Node bị cordon, pod bị evict lần lượt.",
              "Xong việc thì uncordon bằng `u`.",
            ],
          },
          {
            list: [
              "PodDisruptionBudget có thể giữ pod: k9w thử lại đến hết timeout, hiện lần thử và lý do.",
              "`<Stop>`, `Esc` hoặc uncordon dừng drain. Mỗi node một drain tại một thời điểm.",
              "Chỉ `k9w:super-admin` được drain node có pod thuộc namespace được bảo vệ.",
              "Rollback hiện image sẽ đổi trước, áp dụng như `kubectl rollout undo`; `Enter` xem một revision.",
              "Set image có một ô cho mỗi container và init container.",
            ],
          },
        ],
      },
      {
        id: "helm",
        title: "Helm release",
        summary: "`:helm` liệt kê revision mới nhất của mỗi release.",
        blocks: [
          {
            keys: [
              ["r", "Lịch sử release"],
              ["d", "Release notes"],
              ["y", "Manifest (Secret đã che)"],
              ["v", "Values; trong values: của bạn hoặc tất cả (cần `--feature-secret-reveal`)"],
              ["Enter", "Values, sau `Enter` lần hai; trong lịch sử: revision đó"],
              ["ctrl-d", "Gỡ cài đặt (gõ tên)"],
            ],
          },
          { h: "Cách rollback" },
          { steps: ["Nhấn `r` trên release.", "Đến revision muốn dùng.", "Nhấn `r` lần nữa và xác nhận."] },
          { warn: "Values thường chứa mật khẩu. Gỡ cài đặt và rollback cần bật ghi." },
        ],
      },
      {
        id: "assistant",
        title: "Trợ lý AI",
        summary: "Hỏi chuyện gì đang sai: trợ lý đọc cụm bằng quyền của bạn và không tự thay đổi gì.",
        blocks: [
          { h: "Cách hỏi" },
          {
            steps: [
              "Nhấn `a` để mở bảng cạnh màn hình, hoặc `:ai` để toàn màn hình (khi quản trị viên đã bật).",
              "Xem dòng trên cùng: nhà cung cấp nào nhận dữ liệu, bộ lọc bí mật bật hay tắt.",
              "Xem chip ngữ cảnh trên ô nhập: nó được gửi kèm câu hỏi; `x` để bỏ.",
              "Hỏi, ví dụ vì sao pod cứ khởi động lại. Ở hội thoại mới, `alt-1` đến `alt-6` điền câu gợi ý.",
            ],
          },
          { warn: "Bộ lọc bí mật chỉ cố gắng tối đa. Đừng dán bí mật vào câu hỏi." },
          {
            keys: [
              ["enter", "Gửi (`shift-enter`: xuống dòng)"],
              ["1-4", "Trả lời bằng một lựa chọn (ô nhập trống)"],
              ["y n", "Xác nhận hoặc từ chối đề xuất (ô nhập không focus)"],
              ["f", "Force apply sau khi xung đột field"],
              ["ctrl-c", "Dừng trả lời; nếu không thì xoá ô nhập, rồi đóng"],
              ["m ctrl-o", "Chọn model"],
              ["shift-tab", "Model tiếp theo"],
              ["z ctrl-e", "Panel hoặc toàn màn hình"],
              ["ctrl-l", "Hội thoại mới"],
              ["esc", "Rời ô nhập (không bao giờ đóng)"],
              ["i", "Về lại ô nhập"],
              ["tab", "Ô tiếp theo: màn hình, trợ lý"],
              ["t", "Chi tiết mọi lần đọc"],
              ["q", "Trích đoạn đã bôi đen"],
              ["/", "Lệnh gạch chéo ([[aimore]])"],
            ],
          },
          { h: "Đề xuất thay đổi" },
          {
            list: [
              "Thẻ hiện dữ kiện và diff lấy từ cụm; lời của trợ lý được ghi là k9w không kiểm tra.",
              "Dòng \"caution\" (namespace hệ thống, scale quá lớn), xoá hoặc rollback bắt gõ tên.",
              "Xác nhận là một thao tác ghi bình thường. Thẻ \"not allowed\" hay \"blocked\" không xác nhận được, thẻ kiểm tra quyền bị lỗi (\"could not check permission\": thử lại) cũng vậy; thẻ hết hạn sau mười phút.",
            ],
          },
          { h: "Những gì trợ lý từ chối, với mọi người" },
          {
            list: [
              "Nâng quyền hay mở rộng truy cập: role, binding, người dùng, token, chứng chỉ, thông tin xác thực, webhook, pod đặc quyền hay truy cập máy chủ, ghim node, tham chiếu Secret mới, danh tính đám mây, mã của workload có quyền RBAC.",
              "Tìm hay khai thác lỗ hổng, và đọc toàn cụm để làm việc đó (mọi Secret, mọi binding).",
              "k9w tự chặn các đề xuất đó (\"blocked by policy\"). Trợ lý vẫn giải thích quyền của bạn; muốn đổi quyền hãy nhờ quản trị viên.",
            ],
          },
        ],
      },
      {
        id: "aimore",
        title: "Trợ lý: lệnh và lịch sử",
        summary: "Lệnh gạch chéo, nhắc tới tài nguyên, trích dẫn, bộ nhớ và khoá API riêng.",
        blocks: [
          {
            keys: [
              ["/help", "Liệt kê lệnh"],
              ["/new", "Hội thoại mới"],
              ["/history", "Mở lại (`Enter`) hoặc xoá (`d`)"],
              ["/stop", "Dừng trả lời"],
              ["/compact", "Tóm tắt các lượt cũ ngay"],
              ["/model [name]", "Chọn model"],
              ["/ns <namespace|all>", "Giới hạn hội thoại trong một namespace"],
              ["/goal <text|clear>", "Ghim mục tiêu, gửi kèm mọi câu hỏi"],
              ["/context [on|off]", "Xem, bỏ hoặc khôi phục chip ngữ cảnh"],
              ["/full /panel", "Đổi kích thước"],
              ["/copy /export", "Chép câu trả lời cuối, tải về Markdown"],
              ["/keys", "Khoá API của tôi"],
              ["/quit", "Đóng (cũng là `/close`, `/q`)"],
            ],
          },
          {
            list: [
              "Gõ `@` để nhắc tới tối đa 5 tài nguyên, ví dụ `@deployment/w9s-test/web`; trợ lý đọc chúng trước.",
              "Bôi đen rồi bấm `Ask about this` (hoặc `q`) để trích, tối đa 3 đoạn.",
              "Bấm vào một dòng đọc để xem công cụ, đối tượng, kết quả, thời gian; dữ liệu không được hiện.",
              "`context 9%` là mức đầy cửa sổ của model; `used` là số token đã tính phí. Gần 75% các lượt cũ được tóm tắt.",
              "Hội thoại lưu mã hoá, chỉ bạn đọc được: giữ 10 cái, 7 ngày không dùng. Đăng xuất mọi nơi sẽ xoá.",
              "Toàn màn hình thì lịch sử nằm bên trái (`Tab`, `j` `k`, `Enter`, `/`).",
            ],
          },
          { h: "Cách dùng khoá riêng" },
          { steps: ["Gõ `:aikeys` (khi quản trị viên cho phép).", "Dán khoá vào ô ẩn rồi nhấn `Enter`.", "Chọn model ghi `own`. Khoá được lưu mã hoá và không hiện lại."] },
          { tip: "Kéo đường chia để đổi độ rộng bảng; bấm đúp để về mặc định." },
        ],
      },
    ],
  },
  {
    id: "admin",
    title: "Bảng quản trị",
    summary: "Cho thành viên `k9w:super-admin`, và k9w cluster admin cho các cluster của mình: `:admin` hoặc nút Admin.",
    blocks: [
      {
        keys: [
          ["1", "Users ([[users]])"],
          ["2", "Audit log ([[audit]])"],
          ["3", "Security ([[server]])"],
          ["4", "Server"],
          ["5", "AI ([[ai]])"],
          ["6", "Clusters ([[clusters]])"],
          ["7", "Statistics ([[stats]])"],
          ["8", "Backup ([[backup]])"],
          ["Tab", "Thanh bên hoặc nội dung"],
          ["j k", "Trong thanh bên: chọn; `Enter` mở"],
          ["?", "Mọi phím của mục"],
        ],
      },
      { h: "Super-admin và k9w cluster admin" },
      { text: "`k9w:super-admin` (trước đây là `k9w:admin`) quản trị toàn bộ k9w. k9w cluster admin là tài khoản có vai trò `cluster-admin` trong bảng quyền truy cập của một cluster; đó không phải ClusterRole `cluster-admin` của Kubernetes." },
      { text: "Trên cluster của mình, k9w cluster admin có ClusterRole `admin` ở mọi nơi trừ `kube-system` và các namespace được bảo vệ, và đọc được node, namespace và volume. Trong bảng quản trị nó được:" },
      {
        list: [
          "Tạo tài khoản với `viewer` hoặc `editor` trong các namespace được liệt kê của cluster đó.",
          "Đặt lại, khoá, đăng xuất hoặc xoá tài khoản mà mọi quyền đều nằm trên các cluster của nó.",
          "Thêm, sửa, bỏ dòng `viewer` và `editor` của người dùng trong các namespace được liệt kê.",
          "Đổi tên, gắn nhãn, đổi màu và kiểm tra các cluster của mình; xem sự kiện audit và thống kê của chúng.",
          "Mọi việc khác (cài đặt, AI, sao lưu, nhóm, thông tin xác thực, các dòng khác) chỉ dành cho `k9w:super-admin`.",
        ],
      },
      { tip: "Khi chạy trong cụm, Security và Server chỉ đọc (là giá trị Helm), còn công cụ nhóm cần chế độ local." },
    ],
    children: [
      {
        id: "users",
        title: "Users",
        summary: "Tài khoản và nhóm; mỗi thay đổi cần xác minh hai lớp trong 5 phút gần nhất.",
        blocks: [
          {
            keys: [
              ["a", "Thêm người dùng; hiện liên kết thiết lập một lần"],
              ["e", "Sửa nhóm"],
              ["s", "Khoá hoặc mở"],
              ["p", "Liên kết mới để đặt mật khẩu"],
              ["t", "Đặt lại hai lớp: ứng dụng, passkey, mã khôi phục"],
              ["u", "Xoá thời gian chờ đăng nhập (hoặc `k9w user unlock`)"],
              ["x", "Đăng xuất người đó mọi nơi"],
              ["Ctrl-d", "Xoá"],
              ["v", "Cây hoặc danh sách phẳng"],
              ["h l", "Thu gọn, mở nhóm"],
              ["n", "Nhóm mới"],
              ["m", "Thêm thành viên vào nhóm; trong đó `a` tạo user mới"],
              ["i", "Mỗi nhóm và vai trò làm được gì, các cảnh báo nghĩa là gì"],
              ["-", "Gỡ khỏi nhóm"],
              ["D", "Xoá nhóm tự tạo còn trống"],
              ["/", "Lọc"],
            ],
          },
          { h: "Cách thêm một người" },
          {
            steps: [
              "Nhấn `a`, gõ tên và chọn nhóm.",
              "Gửi liên kết qua kênh an toàn: dùng một lần, trong 72 giờ, và bạn không bao giờ biết mật khẩu.",
              "Kiểm tra đúng người đã dùng nó.",
            ],
          },
          { h: "Cách thêm nhóm (chế độ local)" },
          { steps: ["Nhấn `n`.", "Đặt tên (ví dụ `team-a:dev`), chọn view, edit, admin hoặc cluster-admin, và phạm vi.", "k9w tạo RBAC binding; thêm người bằng `m`."] },
          {
            list: [
              "Nhóm có sẵn (`k9w:viewer`, `k9w:editor`, `k9w:super-admin`) không xoá được, mỗi người còn ít nhất một nhóm, và bạn không sửa được tài khoản của chính mình ở đây.",
              "Có cảnh báo sau khi đổi tên máy chủ: những người đó đăng nhập bằng mã rồi thêm lại passkey.",
              "`k9w user` trên máy chủ làm được việc tương tự từ dòng lệnh.",
              "Khi được thêm quyền, tài khoản bị đăng xuất; nếu chưa đăng ký xong, hệ thống tạo link mới để gửi lại.",
            ],
          },
        ],
      },
      {
        id: "audit",
        title: "Audit log",
        summary: "Ai làm gì, mới nhất trước.",
        blocks: [
          {
            keys: [
              ["/", "Tìm"],
              ["u c o", "Lọc theo người dùng, hành động, kết quả"],
              ["x", "Xoá bộ lọc"],
              ["Enter", "Xem đầy đủ sự kiện"],
              ["m", "Sự kiện cũ hơn"],
            ],
          },
          {
            list: [
              "Trang đầu làm mới mỗi 5 giây khi đang ở đầu; dòng ghi chú trên bảng cho biết bạn đang xem gì.",
              "Trong cụm có một replica và volume thì là tệp audit; không thì là 5000 sự kiện gần nhất trong bộ nhớ.",
              "Nhiều replica thì là sự kiện gần đây của một replica. Log đầy đủ ở đầu ra của pod hoặc `audit.webhook.url`.",
            ],
          },
        ],
      },
      {
        id: "server",
        title: "Security và Server",
        summary: "Các cài đặt server đổi được trên web.",
        blocks: [
          {
            keys: [
              ["j k", "Chọn cài đặt"],
              ["Enter Space", "Sửa hoặc bật tắt"],
              ["r", "Bỏ giá trị đặt từ web"],
              ["u", "Hoàn tác dòng này"],
              ["s", "Lưu (k9w khởi động lại)"],
              ["d", "Bỏ sửa đổi"],
              ["Shift-c", "Xác nhận cài đặt mạng"],
            ],
          },
          { warn: "Sau khi đổi listen, external-url hoặc trusted-proxies, nhấn Confirm trong 60 giây, nếu không k9w quay về cũ. Đổi external-url thì đăng nhập ở địa chỉ mới rồi xác nhận ở đó." },
          { text: "Mỗi dòng cho thấy giá trị và nguồn (default, env, flag, web). Lưu sẽ hiện bản tóm tắt và hỏi xác minh hai lớp." },
        ],
      },
      {
        id: "ai",
        title: "AI",
        summary: "`:aiadmin`: nhà cung cấp, model, khoá dùng chung, ai được dùng trợ lý, và giới hạn.",
        blocks: [
          {
            keys: [
              ["a", "Thêm nhà cung cấp"],
              ["m", "Thêm model"],
              ["L A", "Tải danh sách model, thêm tất cả"],
              ["c", "Kiểm tra model"],
              ["Enter", "Sửa dòng"],
              ["l u", "Giới hạn theo nhóm hoặc người dùng (0 hoặc trống: không giới hạn)"],
              ["w W", "Đặt hoặc xoá khoá dùng chung (áp dụng ngay)"],
              ["Ctrl-d", "Xoá dòng"],
              ["s d", "Lưu, bỏ"],
              ["r", "Quay về tệp `--ai-config`"],
            ],
          },
          {
            list: [
              "Sửa đổi có hiệu lực khi lưu, không cần khởi động lại; cấu hình đã lưu thay cho tệp.",
              "Mức dùng hôm nay là một số đếm chung cho mọi replica. Đặt giá mỗi model để ước tính chi phí.",
              "Nếu báo trợ lý đang tắt, bật `feature-ai` (Helm `ai.enabled`).",
            ],
          },
          { warn: "Xoá nhà cung cấp sẽ xoá khoá dùng chung và khoá cá nhân của nó khi lưu." },
        ],
      },
      {
        id: "clusters",
        title: "Clusters",
        summary: "`:admin clusters`: thêm cluster và quyết định ai được dùng.",
        blocks: [
          {
            keys: [
              ["a", "Thêm cluster"],
              ["e", "Sửa"],
              ["x", "Bảng quyền truy cập"],
              ["t", "Kiểm tra kết nối"],
              ["m", "Nhãn và màu trên header (cũng có trong form thêm và sửa; từ dòng lệnh: `k9w cluster look <id> --label PROD --color red`)"],
              ["y", "RBAC YAML để áp dụng ở đó"],
              ["Ctrl-d", "Xoá (gõ id)"],
              ["r", "Đọc lại"],
              ["Enter", "Mở cluster"],
            ],
          },
          { h: "Cách thêm cluster" },
          {
            steps: [
              "Nhấn `a`; đặt id (thành `/c/<id>/`) và tên.",
              "Dán kubeconfig rồi chọn context, hoặc nhập token hay chứng chỉ khách kèm URL server và CA.",
              "Nhấn `Test`, rồi `Save` (hoặc `Save anyway`).",
              "Áp dụng RBAC YAML (`y`) lên cluster đó bằng quyền quản trị của nó.",
              "Mở bảng quyền (`x`), cấp vai trò và namespace cho người dùng hoặc nhóm.",
            ],
          },
          { h: "Bảng quyền truy cập" },
          {
            list: [
              "Vai trò: `viewer`, `editor`, `admin`, `cluster-admin`, trên mọi namespace hoặc một danh sách. Dòng mới là `none` đến khi bạn chọn. k9w cluster admin chỉ cấp `viewer` và `editor` trong các namespace được liệt kê.",
              "`k9w:super-admin` là admin mọi nơi trừ khi dòng của nó được đổi; `cluster-admin` biến một tài khoản thành k9w cluster admin của cluster đó.",
              "Người không có tên thì không thấy cluster. `out of date` nghĩa là: áp dụng lại manifest rồi bấm `Applied`.",
            ],
          },
          { warn: "Dòng trên mọi namespace gồm cả `kube-system`. `insecure` chỉ dành cho cụm thử nghiệm." },
          {
            list: [
              "Thông tin xác thực phải `impersonate` được người dùng của k9w và các nhóm; chúng không bao giờ hiện lại.",
              "Từ chối plugin `exec` và `auth-provider`, đường dẫn tệp, `proxy-url`, path trong URL, địa chỉ nội bộ (`SSRF protection`) và chính cụm k9w đang chạy.",
              "Thêm, sửa, kiểm tra cần xác minh hai lớp; 5 lần mỗi phút. Cluster ngừng hay hoạt động lại được ghi audit.",
              "Dòng `default` (cụm của k9w) sửa kubeconfig, xác nhận trong 60 giây. `k9w cluster` làm tương tự từ dòng lệnh.",
              "Thêm cluster hay đổi kết nối của nó cần `k9w:super-admin`; k9w cluster admin được đổi tên, gắn nhãn và kiểm tra cluster của mình.",
            ],
          },
        ],
      },
      {
        id: "stats",
        title: "Statistics",
        summary: "`:stats`: biểu đồ sử dụng: trợ lý, đăng nhập và hành động được kiểm toán (UTC).",
        blocks: [
          {
            keys: [
              ["d w m", "24 giờ, 7 ngày, 30 ngày"],
              ["r", "Đọc lại"],
              ["j k", "Cuộn"],
              ["Esc", "Quay lại"],
            ],
          },
          { text: "Rê chuột lên cột để xem số chính xác. Chi phí là ước tính theo giá đặt cho từng model ([[ai]]). Chỉ giữ số đếm và tên, không giữ nội dung hay secret, trong 90 ngày; không có volume hay cụm thì mất khi khởi động lại." },
        ],
      },
      {
        id: "backup",
        title: "Backup",
        summary: "`:backup`: toàn bộ trạng thái trong một tệp mã hoá. Chỉ `k9w:super-admin`.",
        blocks: [
          {
            keys: [
              ["e", "Xuất bản sao lưu"],
              ["i", "Nhập và khôi phục"],
              ["n", "Sao lưu lên object storage ngay"],
              ["j k", "Di chuyển trong danh sách của bucket"],
              ["Enter", "Khôi phục bản dưới con trỏ"],
              ["r", "Đọc lại bucket"],
              ["c", "Cài đặt object storage"],
              ["Esc", "Đóng, quay lại"],
            ],
          },
          { h: "Cách xuất" },
          {
            steps: [
              "Nhấn `e` và xác minh.",
              "Gõ passphrase hai lần: ít nhất 16 ký tự, trong đó 6 ký tự khác nhau.",
              "Chọn có kèm hội thoại AI không, và cất tệp tách khỏi passphrase.",
            ],
          },
          { h: "Cách khôi phục" },
          {
            steps: [
              "Nhấn `i`, chọn tệp, nhập passphrase và đọc bản xem trước (chưa ghi gì).",
              "Gõ tên namespace (`restore` ở chế độ local) và xác minh lại.",
              "Giữ bản sao lưu an toàn tải về trước, đến khi đã kiểm tra kết quả.",
              "Mọi người bị đăng xuất; đăng nhập lại.",
            ],
          },
          { warn: "Khôi phục thay thế mọi thứ và ngắt shell, log, forward. Chỉ khôi phục tệp bạn tin cậy. Mất passphrase là không mở được tệp." },
          {
            list: [
              "Tài khoản và thông tin xác thực quay về như cũ: thu hồi lại những gì đã thu hồi từ đó.",
              "Khác external URL thì passkey không dùng được: đăng nhập bằng mã rồi thêm lại.",
              "Hội thoại chỉ khôi phục nếu được kèm; nếu không, hội thoại đang lưu bị xoá. Giá trị Helm chỉ hiển thị, không áp dụng.",
              "Tệp trên 64 MiB cần `k9w restore`.",
            ],
          },
          { h: "Sao lưu theo lịch" },
          { text: "Khi đặt `backup.objectStorage.*`, bản sao lưu lên kho tương thích S3, mã hoá bằng khoá công khai age. Khôi phục thì dán khoá bí mật (`AGE-SECRET-KEY-1…`); khoá không được lưu." },
          { h: "Cài đặt lưu trữ" },
          {
            steps: [
              "Nhấn `c` (chỉ `k9w:super-admin`): endpoint, bucket, prefix, lịch, số bản giữ lại, khoá công khai age, access key.",
              "Sửa như Security và Server: Enter để sửa, `r` bỏ giá trị web, `u` hoàn tác, `d` huỷ.",
              "Nhấn `t` để thử các giá trị trên màn hình: một object nhỏ được ghi, liệt kê rồi xoá.",
              "Nhấn `s` để lưu; k9w khởi động lại trong giây lát. Secret key được lưu mã hoá và không bao giờ hiện lại.",
            ],
          },
          { text: "Trong cụm, trang này chỉ đọc: giá trị lấy từ Helm chart, và trang hiện các giá trị Helm để sao chép." },
          { warn: "Giữ khoá bí mật age ngoài cụm, hai khoá ở hai nơi: thiếu khoá thì không mở được bản nào." },
          { warn: "`helm uninstall` xoá mọi dữ liệu k9w lưu trong cụm (tài khoản, khoá, cụm đã thêm, hội thoại, thống kê, volume của nó). Hãy sao lưu trước, hoặc đặt `uninstall.keepData=true` bằng `helm upgrade` trước khi gỡ." },
        ],
      },
    ],
  },
  {
    id: "themes",
    title: "Giao diện",
    summary: "Giao diện tối và sáng, được nhớ trong trình duyệt này.",
    blocks: [
      {
        keys: [
          [":theme", "Bộ chọn: `j` `k` xem trước, `/` lọc, `Enter` giữ, `Esc` quay lại"],
          ["a", "Trong bộ chọn: dùng cho Auto (tối hoặc sáng)"],
          [":theme dracula", "Đặt trực tiếp"],
          [":theme auto", "Theo hệ điều hành (mặc định)"],
          [":theme auto dracula solarized-light", "Auto với giao diện tối và sáng bạn chọn"],
        ],
      },
    ],
  },
  {
    id: "faq",
    title: "Câu hỏi thường gặp",
    summary: "Trả lời ngắn cho những câu hỏi đầu tiên.",
    blocks: [
      { h: "Tôi mới dùng, bắt đầu từ đâu?" },
      { text: "[[tasks]], rồi nhấn `?` ở mỗi màn hình." },
      { h: "Vì sao tôi không đăng nhập được?" },
      { text: "Chờ như màn hình báo, hoặc nhờ quản trị viên xoá. Qua `http://` thường, Safari không giữ phiên đăng nhập: dùng HTTPS, Chrome hoặc Firefox." },
      { h: "Vì sao tôi không thấy một cluster hay namespace?" },
      { text: "Bảng quyền truy cập không cấp cho bạn. Kiểm tra bằng `:can-i` rồi nhờ quản trị viên." },
      { h: "Vì sao header thiếu một phím?" },
      { text: "Server đã tắt, vai trò của bạn là `[RO]`, hoặc tài nguyên không hỗ trợ. `?` cho biết lý do." },
      { h: "Vì sao Esc báo không có gì để quay lại?" },
      { text: "Màn hình bắt đầu một chồng mới. Dùng nút Back của trình duyệt hoặc `:`." },
      { h: "Thoát thế nào?" },
      { text: "Đóng tab. `:logout` kết thúc phiên." },
      { h: "k9w chạy nhiều replica thì có khác gì không?" },
      { text: "Hầu như không: đăng nhập, khoá chờ, forward, thống kê, hạn mức và hội thoại đều dùng chung. Chỉ câu trả lời đang viết mới mất nếu replica đó dừng." },
      { h: "Vì sao dùng w thay vì ctrl-w?" },
      { text: "Trình duyệt dùng `ctrl-w` để đóng tab." },
      { h: "CPU và MEM hiện n/a?" },
      { text: "Chưa có metrics-server, hoặc bạn không được đọc số liệu node." },
      { h: "Đây là phiên bản nào?" },
      { text: "`:about` cho biết phiên bản, giấy phép và kho mã; `s` ở đó để mở." },
    ],
  },
];
