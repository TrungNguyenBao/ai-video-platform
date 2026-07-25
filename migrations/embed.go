// Package migrations nhúng các file SQL migration vào binary.
//
// Nhúng thay vì đọc từ đĩa lúc chạy: binary tự chứa đủ để migrate, không phụ
// thuộc thư mục làm việc hay việc ai đó quên copy thư mục migrations khi deploy.
package migrations

import "embed"

// FS chứa mọi file .sql trong thư mục này, đặt tên theo dạng NNNN_mo_ta.sql.
// Thứ tự áp dụng theo thứ tự từ điển của tên file.
//
//go:embed *.sql
var FS embed.FS
