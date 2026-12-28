# clean-macos

Dọn dung lượng ổ đĩa nhanh và an toàn bằng `cleanmind`: một CLI Go tự học, trước mắt hỗ trợ Windows 11.

## cleanmind

`cleanmind/` là CLI viết bằng Go (chỉ dùng thư viện chuẩn) để dọn máy nhanh: nạp kiến thức dạng XML, gợi ý cái nên xóa dựa trên thói quen của bạn, ghi lại lịch sử từng session và học để lần sau tập trung đúng chỗ.

```bash
cd cleanmind
go build -o cleanmind.exe .

./cleanmind.exe                  # quét, hiện gợi ý (đã tick sẵn theo thói quen), xác nhận rồi xóa
./cleanmind.exe suggest --full   # chỉ quét toàn bộ, không xóa gì
./cleanmind.exe history last     # session gần nhất đã xóa gì, giữ gì
./cleanmind.exe knowledge        # đã học được gì: focus, hot spot, thói quen
./cleanmind.exe help
```

Vòng lặp **scan → hỏi → xóa → ghi lại → học**:

| Thành phần | Ở đâu | Nội dung |
|------------|-------|----------|
| Catalog Windows 11 | nhúng trong binary (`cleanmind/internal/knowledge/windows11.xml`) | 29 rule: cache nằm ở đâu, xóa thì mất gì (`safe` / `review` / `danger`), 9 loại build output |
| Kiến thức của bạn | `~/.cache-cleaner/knowledge.xml` | rule tự nạp (`load`), preference (`prefer`), và `<lessons>` do pha học sinh ra |
| Lịch sử | `~/.cache-cleaner/history/session-*.xml` | mỗi session một file: đã đo gì, gợi ý gì, **đã xóa gì**, giữ lại gì, ghi chú |

Pha học gập toàn bộ lịch sử thành bài học (có thể dựng lại bất cứ lúc nào bằng `cleanmind learn`):

- **Thói quen**: chỗ bạn hay xóa được tick sẵn; chỗ bạn hay giữ thì không.
- **Hot spot**: chỗ lớn qua nhiều session, hoặc đầy lại nhanh sau khi xóa (đo tốc độ MB/ngày).
- **Focus**: xếp hạng theo *dung lượng dự kiến × khả năng bạn sẽ xóa × độ an toàn*. Lần chạy sau mặc định là quick scan chỉ đo các chỗ này.

Dạy thêm cho nó:

```bash
./cleanmind.exe prefer cache:CacheDir never --note "chứa runtime tải lâu"   # đừng bao giờ gợi ý
./cleanmind.exe load my-rules.xml             # nạp rule XML tự viết (cùng định dạng với catalog)
./cleanmind.exe load ~/.cache-cleaner/memory.json   # nhập những gì CLI Rust cũ đã học
```

An toàn: không bao giờ tick sẵn mục `danger`; rule tự nạp không được trỏ vào Documents/Desktop/Downloads/OneDrive, thư mục ngay dưới home (`~\.ssh`), thư mục hệ thống, hay pattern kết thúc bằng `*`, và chỉ được tick sẵn sau khi bạn đã tự xóa nó; không đi theo symlink/junction; build output chỉ bị xóa khi file manifest (`package.json`, `Cargo.toml`, ...) còn nằm cạnh nó và project đã idle 30 ngày.

Chưa hỗ trợ trong bản Go: Docker, cache trong WSL, thư mục lớn lâu không dùng, macOS/Linux.

Claude Code dùng CLI này qua skill `.claude/skills/disk-cleanup`.

Dọn nhanh một lệnh (cache Windows, Docker trong WSL, ổ ảo WSL), từ PowerShell:

```powershell
.\.claude\skills\disk-cleanup\scripts\clean-all.cmd          # xem trước, không xóa gì
.\.claude\skills\disk-cleanup\scripts\clean-all.cmd --yes    # dọn
```

Bài học từ các lần dọn trước: [`LESSONS.md`](.claude/skills/disk-cleanup/LESSONS.md).

Trả chỗ trống trong WSL về ổ C: [`compact-wsl.sh`](.claude/skills/disk-cleanup/scripts/compact-wsl.sh)
(Git Bash; từ PowerShell dùng `compact-wsl.cmd` cùng thư mục; `trim` không tắt WSL, `full --yes` tắt WSL rồi nén bằng diskpart).

## Phát triển

```bash
cd cleanmind
go vet ./...
go test ./...
```

Yêu cầu Go 1.22+; không có dependency ngoài thư viện chuẩn.

## Ứng dụng Rust/Tauri trước đây

Repo này từng chứa ứng dụng desktop Rust + Tauri (`cache-cleaner-app/`) và CLI Rust `cache-cleaner-cli`. Chúng đã được gỡ khỏi nhánh chính và thay bằng `cleanmind`; mã nguồn vẫn còn trong lịch sử git (commit `70420e6` trở về trước). Những gì CLI Rust đã học (`~/.cache-cleaner/memory.json`) nhập được bằng `cleanmind load`.

## License

MIT License - see LICENSE file for details
