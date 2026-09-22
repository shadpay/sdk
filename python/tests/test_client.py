"""Tests against a local stub HTTP server (dependency-free)."""

import io
import json
import threading
import unittest
import urllib.error
from unittest import mock
from http.server import BaseHTTPRequestHandler, HTTPServer

from shadpay import ApiError, Client

# Set per-test: (status, body dict). The handler echoes captured request state back to the test.
_STATE = {"status": 200, "body": {}, "last": {}}


class _Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):  # silence
        pass

    def _serve(self):
        length = int(self.headers.get("Content-Length", 0))
        raw = self.rfile.read(length) if length else b""
        _STATE["last"] = {
            "method": self.command,
            "path": self.path,
            "token": self.headers.get("X-Token"),
            "body": json.loads(raw) if raw else None,
        }
        self.send_response(_STATE["status"])
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(_STATE["body"]).encode())

    do_GET = _serve
    do_POST = _serve


class ClientTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = HTTPServer(("127.0.0.1", 0), _Handler)
        cls.thread = threading.Thread(target=cls.server.serve_forever, daemon=True)
        cls.thread.start()
        host, port = cls.server.server_address
        cls.client = Client(f"http://{host}:{port}", "tok-123")

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()

    def test_create_payment(self):
        _STATE["status"] = 201
        _STATE["body"] = {"data": {
            "id": "p1", "merchant_ref": "ref-1", "amount_rial": 50000,
            "state": "CREATED", "created_at": "2026-01-01T00:00:00Z",
            "redirect_url": "https://psp/pay/abc",
        }}
        res = self.client.create_payment("ref-1", 50000, "https://m/cb")
        self.assertEqual(res.id, "p1")
        self.assertEqual(res.redirect_url, "https://psp/pay/abc")
        self.assertEqual(_STATE["last"]["token"], "tok-123")
        self.assertEqual(_STATE["last"]["body"]["amount_rial"], 50000)

    def test_verify(self):
        _STATE["status"] = 200
        _STATE["body"] = {"data": {
            "id": "p1", "merchant_ref": "r", "amount_rial": 50000, "state": "VERIFIED",
            "settled_amount_rial": 50000, "created_at": "x",
        }}
        p = self.client.verify("p1")
        self.assertEqual(p.state, "VERIFIED")
        self.assertEqual(p.settled_amount_rial, 50000)

    def test_refund(self):
        _STATE["status"] = 201
        _STATE["body"] = {"data": {
            "id": "r1", "payment_id": "p1", "merchant_refund_ref": "RFD-1", "amount_rial": 500000,
            "status": "SUCCEEDED", "created_at": "2026-01-01T00:00:00Z",
        }}
        r = self.client.refund("p1", "RFD-1", 500000)
        self.assertEqual(r.status, "SUCCEEDED")
        self.assertEqual(_STATE["last"]["method"], "POST")
        self.assertEqual(_STATE["last"]["path"], "/v1/payments/p1/refunds")
        self.assertEqual(_STATE["last"]["body"], {"merchant_refund_ref": "RFD-1", "amount_rial": 500000})

    def test_refund_too_large(self):
        _STATE["status"] = 409
        _STATE["body"] = {"error": {"code": "REFUND_EXCEEDS_REFUNDABLE", "message": "too much"}}
        with self.assertRaises(ApiError) as ctx:
            self.client.refund("p1", "R", 1)
        self.assertEqual(ctx.exception.code, "REFUND_EXCEEDS_REFUNDABLE")

    def test_list_pagination(self):
        _STATE["status"] = 200
        _STATE["body"] = {
            "data": [{"id": "p1", "merchant_ref": "", "amount_rial": 0, "state": "", "created_at": ""},
                     {"id": "p2", "merchant_ref": "", "amount_rial": 0, "state": "", "created_at": ""}],
            "meta": {"pagination": {"next_cursor": "cur2", "has_more": True, "limit": 2}},
        }
        page = self.client.list_payments(limit=2)
        self.assertEqual(len(page.items), 2)
        self.assertEqual(page.next_cursor, "cur2")
        self.assertTrue(page.has_more)
        self.assertIn("limit=2", _STATE["last"]["path"])

    def test_error_maps_to_apierror(self):
        _STATE["status"] = 422
        _STATE["body"] = {"error": {"code": "PAYMENT_NOT_PAYABLE", "message": "payment is not payable"}}
        with self.assertRaises(ApiError) as ctx:
            self.client.verify("p1")
        self.assertEqual(ctx.exception.code, "PAYMENT_NOT_PAYABLE")
        self.assertEqual(ctx.exception.status, 422)


if __name__ == "__main__":
    unittest.main()


class RetryTest(unittest.TestCase):
    """Retrying is safe on every operation this client exposes, so the client does it."""

    def test_transient_failure_is_retried(self):
        calls = {"n": 0}

        def handler(req):
            calls["n"] += 1
            if calls["n"] < 3:
                raise urllib.error.HTTPError(req.full_url, 503, "later", {}, io.BytesIO(
                    b'{"error":{"code":"INTERNAL_ERROR","message":"later"}}'))
            return io.BytesIO(b'{"data":{"id":"p1","state":"VERIFIED"}}')

        with mock.patch("urllib.request.urlopen", side_effect=lambda req, timeout=None: handler(req)):
            with mock.patch("time.sleep"):
                payment = Client("https://x", "t", retries=3).verify("p1")

        self.assertEqual(payment.state, "VERIFIED")
        self.assertEqual(calls["n"], 3)

    def test_a_conflict_is_not_retried(self):
        calls = {"n": 0}

        def handler(req):
            calls["n"] += 1
            raise urllib.error.HTTPError(req.full_url, 409, "no", {}, io.BytesIO(
                b'{"error":{"code":"INVALID_STATE","message":"already reversed"}}'))

        with mock.patch("urllib.request.urlopen", side_effect=lambda req, timeout=None: handler(req)):
            with self.assertRaises(ApiError):
                Client("https://x", "t", retries=3).verify("p1")

        self.assertEqual(calls["n"], 1, "a 409 means the same thing however many times it is sent")
