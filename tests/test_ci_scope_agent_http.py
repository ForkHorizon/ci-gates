"""ci-scope plumbing: the HTTP request helper."""

import json
import socket
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from scripts.ci_agent import ci_scope_http as srv

SECRET = "never-print-this-token"


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/moved":
            self.send_response(302)
            self.send_header("location", "/200")
            self.end_headers()
            return
        status = int(self.path.strip("/").split("/")[0] or 200)
        if self.path.endswith("/slow"):
            time.sleep(1)
        bodies = {"html": b"<html>not json</html>", "list": b"[1, 2]"}
        body = bodies.get(self.path.rsplit("/", 1)[-1]) or json.dumps({"seen": self.headers.get("x-h")}).encode()
        self.send_response(status)
        self.send_header("content-type", "application/json")
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):
        length = int(self.headers.get("content-length") or 0)
        sent = json.loads(self.rfile.read(length))
        self.send_response(201)
        self.end_headers()
        self.wfile.write(json.dumps({"sent": sent, "method": self.command}).encode())

    def log_message(self, *_args):
        return


class HttpRequestTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        # Join handler threads on close and stay quiet about clients that hung up (the timeout test): a late
        # traceback would land in whatever stderr a later test has redirected.
        cls.server.daemon_threads = False
        cls.server.handle_error = lambda *_args: None
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        cls.base = f"http://127.0.0.1:{cls.server.server_port}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.server.server_close()

    def test_every_status_comes_back_with_its_body(self):
        for status in (200, 201, 202, 400, 401, 404, 409, 429, 503):
            with self.subTest(status=status):
                self.assertEqual(srv.http_request(f"{self.base}/{status}", "x-h", "tok"), (status, {"seen": "tok"}))

    def test_body_that_is_not_json(self):
        self.assertEqual(srv.http_request(f"{self.base}/200/html", "x-h", "t"), (200, None))
        self.assertEqual(srv.http_request(f"{self.base}/503/html", "x-h", "t"), (503, None))
        self.assertEqual(srv.http_request(f"{self.base}/200/list", "x-h", "t"), (200, None))

    def test_a_redirect_is_returned_not_followed(self):
        self.assertEqual(srv.http_request(f"{self.base}/moved", "x-h", SECRET)[0], 302)

    def test_post_sends_the_body(self):
        status, body = srv.http_request(f"{self.base}/x", "x-h", "t", {"a": 1})
        self.assertEqual((status, body), (201, {"sent": {"a": 1}, "method": "POST"}))

    def test_a_reply_that_is_not_http_is_unreachable(self):
        listener = socket.create_server(("127.0.0.1", 0))
        self.addCleanup(listener.close)

        def answer():
            connection, _address = listener.accept()
            with connection:
                connection.recv(65536)
                connection.sendall(b"garbage\r\n\r\n")

        threading.Thread(target=answer, daemon=True).start()
        with self.assertRaises(srv.ServerUnavailableError) as caught:
            srv.http_request(f"http://127.0.0.1:{listener.getsockname()[1]}/", "x-h", SECRET, timeout=2)
        self.assertNotIn(SECRET, str(caught.exception))

    def test_an_error_reply_cut_off_mid_body_keeps_its_status(self):
        listener = socket.create_server(("127.0.0.1", 0))
        self.addCleanup(listener.close)

        def answer():
            connection, _address = listener.accept()
            with connection:
                connection.recv(65536)
                connection.sendall(b'HTTP/1.1 503 Busy\r\nTransfer-Encoding: chunked\r\n\r\n64\r\n{"a":1')

        threading.Thread(target=answer, daemon=True).start()
        url = f"http://127.0.0.1:{listener.getsockname()[1]}/"
        self.assertEqual(srv.http_request(url, "x-h", SECRET, timeout=2), (503, None))

    def test_timeout_and_unreachable_raise_without_the_token(self):
        with self.assertRaises(srv.ServerUnavailableError) as caught:
            srv.http_request(f"{self.base}/200/slow", "x-h", SECRET, timeout=0.2)
        self.assertNotIn(SECRET, str(caught.exception))
        self.assertIsNone(caught.exception.__cause__)
        with self.assertRaises(srv.ServerUnavailableError) as caught:
            srv.http_request("http://127.0.0.1:9/", "x-h", SECRET, timeout=2)
        self.assertNotIn(SECRET, str(caught.exception))


if __name__ == "__main__":
    unittest.main()
