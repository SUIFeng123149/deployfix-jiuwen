"""mini-api —— 一个**故意写坏**的小服务（DeployFix 一键体验的样例）。

坏在哪：下面 `class Handler` 继承了 `SimpleHTTPRequestHandler`，但文件头只 import 了
`BaseHTTPRequestHandler` ⇒ 一启动就 `NameError: name 'SimpleHTTPRequestHandler' is not defined`。
修法不止一条（补 import，或换成已经 import 进来的基类），所以不用担心「只有一条路能修」。
"""
import argparse
from http.server import BaseHTTPRequestHandler, HTTPServer


class Handler(SimpleHTTPRequestHandler):
    def do_GET(self):
        body = b"mini-api ok\n"
        self.send_response(200)
        self.send_header("Content-Type", "text/plain; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


def main():
    parser = argparse.ArgumentParser(description="mini-api")
    parser.add_argument("--port", type=int, default=18099)
    args = parser.parse_args()
    server = HTTPServer(("127.0.0.1", args.port), Handler)
    print(f"mini-api listening on http://127.0.0.1:{args.port}/", flush=True)
    server.serve_forever()


if __name__ == "__main__":
    main()
