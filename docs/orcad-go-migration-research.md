# Thay `orcad` Node bằng Go trong Gorca

**Ngày nghiên cứu:** 2026-12-02. **Kết luận:** Nên làm daemon Go trong `gorca/`, giữ Rust tại repo Orca, và chuyển mặc định sau khi chứng minh tương thích từ bản cài. Không dùng Bun làm bước trung gian: nó thay Node nhưng không bỏ runtime JavaScript.

## Phạm vi và kiến trúc

Phạm vi là backend Gorca phân phối trên macOS ARM và Windows x64. Không thay mã nguồn Orca Electron hay backend mà các host Orca độc lập đang chạy. Không bảo đảm các CLI, plugin hay MCP server do người dùng cài riêng không dùng Node. Ưu tiên hợp đồng và hành vi của hai checkout đang dùng; dùng tài liệu chính thức của Go, SQLite, Git, Microsoft và nhà cung cấp agent để kiểm tra khả năng thay thế. Đây là nghiên cứu tĩnh, chưa có kết quả thử nghiệm daemon Go.

| Thành phần | Chủ sở hữu đề xuất |
|---|---|
| UI MyGo | `gorca/cmd/gorca` và `gorca/internal/ui`, tiếp tục qua `internal/orcarpc`. |
| Daemon Go độc lập với UI | `gorca/cmd/orcad` và `gorca/internal/orcadserver`. `internal/orcad` hiện tại giữ vai trò supervisor, khám phá và khởi chạy daemon. Supervisor hiện gọi `node orcad.js`, nên phải đổi cơ chế nhận diện, khởi chạy và đóng gói executable. |
| PTY và filesystem watcher | `orca-dacsang97/native/orca-terminal-host` và `native/orca-sidecar` vẫn là nguồn duy nhất. Orca CI phát hành artifact theo OS/arch, ghim phiên bản và SHA-256; Gorca chỉ lấy binary đã xác minh. Không vendor crate, không thay watcher bằng Go, không viết lại PTY. |
| CLI và provider relay | Phải có đường chạy không cần Node nếu Gorca phân phối hoặc tự khởi chạy chúng. `orca` CLI Node vẫn hữu ích làm client đối chứng trong CI, không nằm trong installer cuối. Relay giữ vòng đời tách khỏi UI nếu cần giữ turn hoặc tool front đang chạy qua restart. |

Giữ hai lớp giao thức riêng: (1) RPC UI/CLI qua local owner NDJSON (Unix socket / Windows named pipe) và WebSocket E2EE v2 với `terminal.multiplex` khi client cần; (2) IPC terminal host xác thực theo phiên bản, `binary-v1`, và NDJSON stdin/stdout cho watcher. Không tái sử dụng một framing cho cả hai lớp. Go client, các codec và test hiện có là tài sản tái sử dụng; chúng **không** có sẵn handler phía server, phân quyền hay quản lý vòng đời. Xem [client](../internal/orcarpc/client.go), [terminal frames](../internal/orcarpc/termframe.go), [supervisor](../internal/orcad/supervisor.go#L196), [Rust PTY](../../orca-dacsang97/native/orca-terminal-host/README.md) và [Rust watcher](../../orca-dacsang97/native/orca-sidecar/README.md).

## Phần nào dễ và phần nào quyết định cutover

| Miền | Hướng thay thế và điều kiện tương thích |
|---|---|
| RPC, Git, worktree, file | Dùng [`net/http`](https://pkg.go.dev/net/http), WebSocket lib Go hiện có, [`go-winio`](https://pkg.go.dev/github.com/Microsoft/go-winio) cho pipe với ACL giới hạn owner. Dùng [`os/exec`](https://pkg.go.dev/os/exec) gọi Git trực tiếp và parse [`--porcelain -z`](https://git-scm.com/docs/git-status). Lấy bảng method chuẩn từ [RPC catalog](../../orca-dacsang97/src/shared/rpc-contract/rpc-params-catalog.generated.ts), nhưng kiểm cả response, lỗi, quyền, thứ tự sự kiện và hủy subscription; catalog params không chứng minh parity. |
| Terminal và watcher | Tích hợp binary đã có. Windows hiện giữ PTY Node; để bỏ Node trên Windows thì **PTY Rust là điều kiện phát hành**, không phải tính năng tùy chọn. Kiểm PowerShell/cmd/WSL, resize, reattach, Unicode/VT và teardown trên OS hỗ trợ; [Microsoft](https://learn.microsoft.com/en-us/windows/console/closepseudoconsole) ghi nhận `ClosePseudoConsole` có hành vi khác trước/sau Windows 11 24H2. Trên macOS kiểm bản đã ký khi update và truy cập tài nguyên được TCC bảo vệ. Không để supervisor tự xóa endpoint của daemon khác; [Orca đã ghi rõ invariant sở hữu endpoint](../../orca-dacsang97/src/main/daemon/AGENTS.md). |
| Dữ liệu, pairing và secret | Ban đầu dùng profile Go riêng; giữ đúng ID và semantics cần cho import. [`modernc.org/sqlite`](https://pkg.go.dev/modernc.org/sqlite) là ứng viên để giữ `CGO_ENABLED=0`, không phải bằng chứng tương thích schema, mất điện, WAL hay khóa. Import từ snapshot bằng [SQLite Backup API](https://www.sqlite.org/backup.html) hoặc export đã hỗ trợ; không copy riêng `.sqlite` khi WAL còn hoạt động. Không cho Go và Node cùng làm chủ một profile. Chốt riêng journals, keychain và pairing/khôi phục quyền; không chép token thô. |
| Structured agent, SSH/mobile, CLI | Đây không chỉ là đổi transport: hiện có journal, resume, approval và relay tách vòng đời. Codex có [app-server stdio JSONL](https://developers.openai.com/codex/app-server) và schema theo phiên bản CLI, phù hợp cho adapter Go. Claude có [CLI stream-json](https://code.claude.com/docs/en/headless) nhưng [Orca dùng Agent SDK](../../orca-dacsang97/src/main/claude/claude-stream-json-connection.ts); streaming stdout không chứng minh parity cho permission callback, MCP, hủy và resume. Lập ma trận tương thích riêng cho CLI, SSH/remote, mobile, automation, provider/agent và browser. Tính năng chưa port phải báo unsupported rõ, không trả thành công giả hay tự ẩn việc khởi động Node. |

Nếu chép hoặc dịch trực tiếp phần đáng kể từ upstream, giữ thông báo bản quyền/giấy phép theo [MIT của Orca](../../orca-dacsang97/LICENSE). Không có căn cứ để hứa giảm RAM hoặc startup chỉ vì đổi ngôn ngữ; đo trên cùng workload khi có executable.

## Các bước và tiêu chí nghiệm thu

1. **Đóng băng baseline.** Chụp request/response/event đã lọc bí mật từ Gorca và CLI trên `orcad` hiện tại, đánh dấu method nào release bắt buộc. Tái dùng [Gorca E2E và bằng chứng spike](phase-01-spike-report.md); viết harness chạy cùng ca với backend Node và Go, gồm cả permission denied, reconnect và phiên bản không tương thích.
2. **Chứng minh phần rủi ro nhất trên hai OS.** Một `gorca/cmd/orcad` chạy trên profile riêng phải báo ready, gọi `status.get`, mở shell qua Rust, truyền input/output, restart daemon Go rồi gắn vào **cùng PID shell**, khôi phục snapshot và scrollback. Supervisor chỉ disconnect khi dừng để không giết PTY đang sống. Watcher phải phát cập nhật workspace lẫn `.git` và phục hồi đúng sau overflow. Nếu Windows fail, sửa crate tại Orca; không viết PTY thứ hai trong Gorca.
3. **Port các miền còn lại theo hợp đồng.** File/Git/worktree và settings trước; sau đó pairing, SSH/mobile, agent relay và CLI theo ma trận ở bước 1. Thử import trên bản sao dữ liệu thật đã làm sạch; chạy kill/restart giữa ghi và đối chiếu khôi phục. Giữ Node làm backend đối chứng và rollback với profile riêng trong giai đoạn chuyển đổi, không dùng dual-write.
4. **Đổi mặc định khi installer chứng minh không cần Node/Bun.** Test bản cài trên máy sạch không có Node/Bun: không có chúng trong bundle, không có tiến trình Node/Bun do Gorca khởi động trong các luồng được hỗ trợ, và không tải runtime JS ở startup. Chạy lại ma trận trên hai OS và kiểm nâng cấp/rollback. Chỉ sau khi qua mới bỏ Node khỏi installer và đường mặc định. Node có thể tiếp tục chạy trong CI làm oracle so sánh và build upstream; điều đó không ảnh hưởng cam kết runtime Gorca.

## Câu hỏi còn mở

- Danh sách bắt buộc để gọi là thay thế hoàn toàn: chỉ những luồng Gorca đang hiển thị, hay cả CLI, mobile, SSH remote, plugin, bot và provider upstream? Chưa thể tuyên bố tương thích 100% nếu chưa chốt ma trận này.
- Có cần mở lại session/credential cũ trực tiếp, hay import có hướng dẫn là đủ? Phương án an toàn mặc định là không cho hai runtime đồng sở hữu dữ liệu.
- Chưa có bằng chứng cho ConPTY/WSL parity của Rust terminal host trong **bản Gorca cài trên Windows**; đây là gate cho bản Windows không Node.
