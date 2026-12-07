# TeleTransfer

Ứng dụng tự lưu trữ để chuyển video từ URL sang Telegram. Backend dùng Go và SQLite, giao diện dùng React.

## Chạy local trên Windows

Yêu cầu Go 64-bit theo phiên bản trong `go.mod`, Node.js, FFmpeg và FFprobe trong PATH. Sao chép `.env.example` thành `.env` nếu chưa có, sau đó điền `APP_ID`, `APP_HASH` và `WEB_PASSWORD`. Lấy API ID và API hash tại https://my.telegram.org/apps. `WEB_PASSWORD` là mật khẩu đăng nhập dashboard do bạn tự đặt.

Trong PowerShell tại thư mục dự án:

```powershell
cd frontend
npm ci
npm run build
cd ..
$env:WEB_DIR = (Resolve-Path frontend/dist).Path
go run ./cmd/teletransfer
```

Mở http://127.0.0.1:8080 và đăng nhập bằng `WEB_PASSWORD`. Trong mục Telegram, đăng nhập bằng số điện thoại, mã xác nhận và mật khẩu 2FA nếu có. Nếu `.env` chỉ định session từ công cụ thử nghiệm trước đó, ứng dụng sẽ chuyển session đó sang định dạng mã hóa.

Nếu máy vẫn dùng Go 32-bit đã cài trước đó, có thể thay lệnh cuối bằng `& "$env:TEMP\teletransfer-toolchain\go\bin\go.exe" run ./cmd/teletransfer` khi thư mục Go 64-bit tạm từ lần kiểm thử còn tồn tại. Với các lần sử dụng lâu dài, cài Go 64-bit và kiểm tra `go env GOARCH` trả về `amd64`.

Giữ riêng `.env`, file session, cơ sở dữ liệu và `DATA_KEY_FILE`. Khóa dữ liệu cần thiết để đọc session và thông tin nguồn đã mã hóa. Xem [hướng dẫn build và triển khai](deploy/README.md) để đóng gói binary Linux và cấu hình VPS.

HLS cần FFmpeg và đủ dung lượng tạm cho các segment cùng file đã ghép. Dashboard hiển thị lưu lượng mạng được ghi nhận trong thời gian ứng dụng đang chạy.

Để phát trực tiếp trong Telegram, chọn **Video** khi tạo tác vụ. Nguồn MPEG-TS và HLS được ghép sang MP4 không mã hóa lại, sau đó xóa file tạm. Chế độ này yêu cầu video H.264 và âm thanh AAC nếu có âm thanh. Nếu nguồn dùng codec khác, tác vụ báo lỗi để bạn biết cần một nguồn tương thích.
