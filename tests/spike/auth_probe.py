"""Probe cho spike S4a/S4b — ghi lại nguyên văn request MediaMTX gửi tới auth hook.

Tồn tại vì plan khẳng định hook gửi {user, password, token, ip, action, path, query}
mà chưa ai kiểm chứng. Probe này trả 401 cho MỌI request, nên nó đồng thời trả lời
câu hỏi quan trọng hơn: edge nào THỰC SỰ hỏi hook, và edge nào bỏ qua.

Edge nào vẫn phục vụ nội dung trong khi probe từ chối tất cả => edge đó không được
auth hook bảo vệ.

Chạy: python auth_probe.py    (lắng nghe :9099, log ra stdout)
"""

import json
from http.server import BaseHTTPRequestHandler, HTTPServer

PORT = 9099


class Handler(BaseHTTPRequestHandler):
    def do_POST(self):
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length).decode("utf-8", "replace") if length else ""

        try:
            parsed = json.dumps(json.loads(raw), sort_keys=True)
        except ValueError:
            parsed = repr(raw)

        print(f"HOOK-CALLED path={self.path} body={parsed}", flush=True)

        # Từ chối mọi thứ. Bất kỳ nội dung nào vẫn phục vụ được sau đây
        # nghĩa là edge đó không hỏi hook.
        self.send_response(401)
        self.end_headers()

    def do_GET(self):
        print(f"HOOK-CALLED-GET path={self.path}", flush=True)
        self.send_response(401)
        self.end_headers()

    def log_message(self, *args):
        pass  # log riêng ở trên, tắt log mặc định cho gọn


if __name__ == "__main__":
    print(f"auth_probe listening on :{PORT} — từ chối mọi request", flush=True)
    HTTPServer(("0.0.0.0", PORT), Handler).serve_forever()
