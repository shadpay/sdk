"""Every route the merchant API exposes is called by this client, and no others.

The contract is generated in the backend repository from its swaggo spec and copied to
contract/merchant-v1.json here. Five clients can agree with each other and still be wrong; what
they have to agree with is the backend. A route the API gains that this client never calls fails
here, rather than surfacing as a merchant who cannot reach half the surface.
"""

import json
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

from shadpay import Client, client as client_module

CONTRACT = json.loads(
    (Path(__file__).resolve().parents[2] / "contract" / "merchant-v1.json").read_text("utf-8")
)

_SEEN: list[str] = []


class _Recorder(BaseHTTPRequestHandler):
    def log_message(self, *args):  # silence
        pass

    def _serve(self):
        length = int(self.headers.get("Content-Length", 0))
        if length:
            self.rfile.read(length)
        # The id is put back as the template so the two sides are comparable.
        path = self.path.split("?")[0].replace("PID", "{id}")
        _SEEN.append(f"{self.command} {path}")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        # A minimally valid payment: this client parses what it receives, so an empty object
        # would fail on the shape rather than on the contract, which is not what is being tested.
        payment = {
            "id": "p1",
            "merchant_ref": "ref",
            "amount_rial": 1,
            "state": "CREATED",
            "created_at": "2026-01-01T00:00:00Z",
            "payment_id": "p1",
            "merchant_refund_ref": "R1",
            "status": "SUCCEEDED",
            "settleable_rial": 0,
            "settled_rial": 0,
        }
        # A list route is answered with a list; this client parses what it receives, and a shape
        # mismatch would fail on the parsing rather than on the contract.
        listing = self.command == "GET" and path in (
            "/v1/payments",
            "/v1/settlements",
            "/v1/ledger",
            "/v1/payments/{id}/refunds",
        )
        data = [] if listing else payment
        self.wfile.write(
            json.dumps({"data": data, "meta": {"pagination": {"has_more": False}}}).encode()
        )

    do_GET = _serve
    do_POST = _serve


class ContractTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = HTTPServer(("127.0.0.1", 0), _Recorder)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        host, port = cls.server.server_address
        cls.base = f"http://{host}:{port}"

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()

    def test_calls_every_contract_route_and_no_others(self):
        self.assertTrue(CONTRACT["routes"], "the contract lists no routes; this would pass vacuously")
        _SEEN.clear()
        c = Client(self.base, "tok")

        c.create_payment("ref", 1, "https://m/cb")
        c.get_payment("PID")
        c.verify("PID")
        c.reverse("PID")
        c.refund("PID", "R1", 1)
        c.list_refunds("PID")
        c.list_payments()
        c.list_settlements()
        c.list_ledger()
        c.balance()

        self.assertEqual(sorted(set(_SEEN)), sorted(CONTRACT["routes"]))

    def test_has_a_name_for_every_error_code(self):
        # By constant, not by literal: a code the contract gains that this module has not defined
        # cannot be listed here without defining it.
        known = {
            client_module.CODE_VALIDATION,
            client_module.CODE_UNAUTHENTICATED,
            client_module.CODE_IP_NOT_ALLOWED,
            client_module.CODE_FORBIDDEN,
            client_module.CODE_NOT_FOUND,
            client_module.CODE_INVALID_STATE,
            client_module.CODE_DUPLICATE_REF,
            client_module.CODE_PAYMENT_NOT_PAYABLE,
            client_module.CODE_PAYMENT_NOT_REFUNDABLE,
            client_module.CODE_REFUND_EXCEEDS_REFUNDABLE,
            client_module.CODE_REVERSE_NOT_SUPPORTED,
            client_module.CODE_RATE_LIMITED,
            client_module.CODE_PSP_ERROR,
            client_module.CODE_INTERNAL,
        }
        missing = sorted(set(CONTRACT["error_codes"]) - known)
        self.assertEqual(missing, [], "codes the API can return that this client cannot name")


if __name__ == "__main__":
    unittest.main()
