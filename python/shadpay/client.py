"""ShadPay merchant API client (the /v1 surface).

Thin, dependency-free wrapper over the standard response envelope and error codes. All amounts
are integer Rial — never floats; convert to Toman for display in your own code.
"""

from __future__ import annotations

import json
import random
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from typing import Any, Generic, Optional, TypeVar

DEFAULT_TIMEOUT = 30.0

#: Sent as the User-Agent. Without it every SDK request is indistinguishable from curl
#: server-side, so nobody can tell which clients merchants run or warn a version with a bug.
VERSION = "0.1.0"

#: Extra attempts a transient failure gets. Zero disables retrying.
DEFAULT_RETRIES = 2
_USER_AGENT = f"shadpay-python/{VERSION}"

# Stable error codes returned by the API (see docs/api-design.md).
CODE_VALIDATION = "VALIDATION_ERROR"
CODE_UNAUTHENTICATED = "UNAUTHENTICATED"
CODE_IP_NOT_ALLOWED = "IP_NOT_ALLOWED"
CODE_FORBIDDEN = "FORBIDDEN"
CODE_NOT_FOUND = "NOT_FOUND"
CODE_INVALID_STATE = "INVALID_STATE"
CODE_DUPLICATE_REF = "DUPLICATE_REF"
CODE_PAYMENT_NOT_PAYABLE = "PAYMENT_NOT_PAYABLE"
# Nothing on this payment can be refunded through ShadPay: it is not verified, or no Shad wallet
# paid any of it. A card's share is refunded at the PSP.
CODE_PAYMENT_NOT_REFUNDABLE = "PAYMENT_NOT_REFUNDABLE"
# The refund asks for more than the payer's wallets paid and have not already been given back.
CODE_REFUND_EXCEEDS_REFUNDABLE = "REFUND_EXCEEDS_REFUNDABLE"
# The payment's PSP has no reverse before verify. ShadPay hides which PSP carried a payment, so
# a merchant cannot predict this — which is why it has to be reachable from here.
CODE_REVERSE_NOT_SUPPORTED = "REVERSE_NOT_SUPPORTED"
# The payment's PSP has no reverse before verify. ShadPay hides which PSP carried a payment,
# so a merchant cannot predict this — which is why it has to be reachable from here.
REVERSE_NOT_SUPPORTED = "REVERSE_NOT_SUPPORTED"
CODE_RATE_LIMITED = "RATE_LIMITED"
CODE_PSP_ERROR = "PSP_ERROR"
CODE_INTERNAL = "INTERNAL_ERROR"

T = TypeVar("T")


class ApiError(Exception):
    """A non-2xx response mapped to the standard error envelope."""

    def __init__(
        self,
        code: str,
        message: str,
        status: int,
        details: Optional[list[dict]] = None,
        retry_after: float = 0.0,
    ):
        super().__init__(f"shadpay: {message} ({code}, http {status})")
        self.code = code
        self.message = message
        self.status = status
        self.details = details or []
        #: What the server asked for on a 429, in seconds. Zero when it sent nothing.
        self.retry_after = retry_after


@dataclass
class Payment:
    id: str
    merchant_ref: str
    amount_rial: int
    state: str
    created_at: str
    settled_amount_rial: Optional[int] = None

    @classmethod
    def from_dict(cls, d: dict) -> "Payment":
        return cls(
            id=d["id"],
            merchant_ref=d.get("merchant_ref", ""),
            amount_rial=d.get("amount_rial", 0),
            state=d.get("state", ""),
            created_at=d.get("created_at", ""),
            settled_amount_rial=d.get("settled_amount_rial"),
        )


@dataclass
class CreateResult(Payment):
    redirect_url: str = ""

    @classmethod
    def from_dict(cls, d: dict) -> "CreateResult":
        p = Payment.from_dict(d)
        return cls(**p.__dict__, redirect_url=d.get("redirect_url", ""))


@dataclass
class Refund:
    """Money returned to the Shad wallets that paid for a payment.

    ``status`` is PENDING while it is on its way back and SUCCEEDED once every wallet has it. A
    pending refund completes on its own, so read it again rather than refunding again.
    """

    id: str
    payment_id: str
    merchant_refund_ref: str
    amount_rial: int
    status: str
    created_at: str
    reason: str = ""
    completed_at: Optional[str] = None

    @classmethod
    def from_dict(cls, d: dict) -> "Refund":
        return cls(
            id=d["id"],
            payment_id=d.get("payment_id", ""),
            merchant_refund_ref=d.get("merchant_refund_ref", ""),
            amount_rial=d.get("amount_rial", 0),
            status=d.get("status", ""),
            created_at=d.get("created_at", ""),
            reason=d.get("reason", ""),
            completed_at=d.get("completed_at"),
        )


@dataclass
class Balance:
    settleable_rial: int
    settled_rial: int
    updated_at: str = ""

    @classmethod
    def from_dict(cls, d: dict) -> "Balance":
        return cls(d.get("settleable_rial", 0), d.get("settled_rial", 0), d.get("updated_at", ""))


@dataclass
class Settlement:
    id: str
    period_start: str
    period_end: str
    gross_rial: int
    fee_rial: int
    net_rial: int
    status: str
    created_at: str
    reference: str = ""
    settled_at: Optional[str] = None

    @classmethod
    def from_dict(cls, d: dict) -> "Settlement":
        return cls(
            id=d["id"],
            period_start=d.get("period_start", ""),
            period_end=d.get("period_end", ""),
            gross_rial=d.get("gross_rial", 0),
            fee_rial=d.get("fee_rial", 0),
            net_rial=d.get("net_rial", 0),
            status=d.get("status", ""),
            created_at=d.get("created_at", ""),
            reference=d.get("reference", ""),
            settled_at=d.get("settled_at"),
        )


@dataclass
class LedgerEntry:
    """One signed line in the merchant's ledger.

    Amounts are integer Rial: a capture is positive, a fee and a reversal are negative.
    """

    id: str
    entry_type: str
    amount_rial: int
    created_at: str
    payment_id: str = ""
    settlement_id: str = ""

    @classmethod
    def from_dict(cls, d: dict) -> "LedgerEntry":
        return cls(
            id=d["id"],
            entry_type=d.get("entry_type", ""),
            amount_rial=d.get("amount_rial", 0),
            created_at=d.get("created_at", ""),
            payment_id=d.get("payment_id", ""),
            settlement_id=d.get("settlement_id", ""),
        )


@dataclass
class Page(Generic[T]):
    items: list[T] = field(default_factory=list)
    next_cursor: Optional[str] = None
    has_more: bool = False


class Client:
    """Client for one ShadPay environment authenticated with one merchant token."""

    def __init__(
        self,
        base_url: str,
        token: str,
        timeout: float = DEFAULT_TIMEOUT,
        retries: int = DEFAULT_RETRIES,
    ):
        self._base = base_url.rstrip("/")
        self._token = token
        self._timeout = timeout
        self._retries = max(0, retries)

    def create_payment(self, merchant_ref: str, amount_rial: int, callback_url: str,
                       shad_identifier: Optional[str] = None) -> CreateResult:
        """Create a payment (idempotent on merchant_ref) and return the payer redirect URL.

        shad_identifier is the paying user's Shad identifier, when you know it. It puts the
        payment into the user's wallet history however they pay, and gives a card payment their
        wallet to fall back on.
        """
        body = {
            "merchant_ref": merchant_ref,
            "amount_rial": amount_rial,
            "callback_url": callback_url,
        }
        if shad_identifier:
            body["shad_identifier"] = shad_identifier
        data = self._request("POST", "/v1/payments", body)["data"]
        return CreateResult.from_dict(data)

    def get_payment(self, payment_id: str) -> Payment:
        data = self._request("GET", f"/v1/payments/{urllib.parse.quote(payment_id)}")["data"]
        return Payment.from_dict(data)

    def verify(self, payment_id: str) -> Payment:
        """Confirm a paid payment against the PSP and capture it. Idempotent."""
        data = self._request("POST", f"/v1/payments/{urllib.parse.quote(payment_id)}/verify")["data"]
        return Payment.from_dict(data)

    def reverse(self, payment_id: str) -> Payment:
        """Return the money to the payer before settlement. Idempotent."""
        data = self._request("POST", f"/v1/payments/{urllib.parse.quote(payment_id)}/reverse")["data"]
        return Payment.from_dict(data)

    def refund(self, payment_id: str, merchant_refund_ref: str, amount_rial: int, reason: str = "") -> Refund:
        """Return part or all of what the payer's Shad wallets paid for a verified payment.

        Each wallet gets back its own share. A card's share is not refunded here; it is returned
        at the PSP. Idempotent on merchant_refund_ref.
        """
        body = {"merchant_refund_ref": merchant_refund_ref, "amount_rial": amount_rial}
        if reason:
            body["reason"] = reason
        data = self._request("POST", f"/v1/payments/{urllib.parse.quote(payment_id)}/refunds", body)["data"]
        return Refund.from_dict(data)

    def list_refunds(self, payment_id: str) -> list[Refund]:
        """A payment's refunds, oldest first."""
        return self._list(f"/v1/payments/{urllib.parse.quote(payment_id)}/refunds", Refund.from_dict, None, 0).items

    def list_payments(self, cursor: Optional[str] = None, limit: int = 0) -> Page[Payment]:
        return self._list("/v1/payments", Payment.from_dict, cursor, limit)

    def list_ledger(self, cursor: Optional[str] = None, limit: int = 0) -> "Page[LedgerEntry]":
        """A page of the merchant's ledger entries, newest first.

        This is the statement behind the balance: what each figure is made of.
        """
        return self._list("/v1/ledger", LedgerEntry.from_dict, cursor, limit)

    def list_settlements(self, cursor: Optional[str] = None, limit: int = 0) -> Page[Settlement]:
        return self._list("/v1/settlements", Settlement.from_dict, cursor, limit)

    def balance(self) -> Balance:
        return Balance.from_dict(self._request("GET", "/v1/balance")["data"])

    def _list(self, path: str, parse, cursor: Optional[str], limit: int) -> Page:
        params = {}
        if cursor:
            params["cursor"] = cursor
        if limit and limit > 0:
            params["limit"] = str(limit)
        if params:
            path = f"{path}?{urllib.parse.urlencode(params)}"
        env = self._request("GET", path)
        page: Page = Page(items=[parse(x) for x in (env.get("data") or [])])
        pg = (env.get("meta") or {}).get("pagination") or {}
        page.next_cursor = pg.get("next_cursor")
        page.has_more = bool(pg.get("has_more"))
        return page

    def _request(self, method: str, path: str, body: Optional[dict] = None) -> dict:
        """Send the request, retrying a transient failure.

        Retrying is safe on every operation this client exposes, and that is a property of the
        API rather than a hope: create is idempotent on merchant_ref, verify and reverse are
        idempotent by state machine and row lock, and reads are reads. Without this every
        integrator writes the loop themselves against a contract they have to infer.
        """
        attempt = 0
        while True:
            try:
                return self._attempt(method, path, body)
            except ApiError as exc:
                if attempt >= self._retries or not _retryable_status(exc.status):
                    raise
                delay = exc.retry_after or _backoff(attempt)
            except urllib.error.URLError:
                # The request may not have arrived at all; every operation here is idempotent.
                if attempt >= self._retries:
                    raise
                delay = _backoff(attempt)
            time.sleep(delay)
            attempt += 1

    def _attempt(self, method: str, path: str, body: Optional[dict] = None) -> dict:
        headers = {"X-Token": self._token, "Accept": "application/json", "User-Agent": _USER_AGENT}
        payload = None
        if body is not None:
            payload = json.dumps(body).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(self._base + path, data=payload, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=self._timeout) as resp:
                raw = resp.read()
        except urllib.error.HTTPError as exc:
            raw = exc.read()
            env = _parse(raw)
            err = (env or {}).get("error") or {"code": CODE_INTERNAL, "message": "request failed"}
            retry_after = 0.0
            try:
                secs = int((exc.headers or {}).get("Retry-After", "0"))
                retry_after = float(secs) if secs > 0 else 0.0
            except (TypeError, ValueError):
                retry_after = 0.0
            raise ApiError(
                err.get("code", CODE_INTERNAL), err.get("message", ""), exc.code,
                err.get("details"), retry_after,
            ) from None
        env = _parse(raw) or {}
        if env.get("error"):
            err = env["error"]
            raise ApiError(err.get("code", CODE_INTERNAL), err.get("message", ""), 200, err.get("details"))
        return env


def _retryable_status(status: int) -> bool:
    """Only 429, 502, 503 and 504.

    Every other 4xx means the same thing however many times it is sent, and retrying it wastes
    the caller's time and ours.
    """
    return status in (429, 502, 503, 504)


def _backoff(attempt: int) -> float:
    """250ms, 500ms, 1s… capped, with jitter.

    A fixed-delay loop from every integrator at once is how a struggling service is kept
    struggling.
    """
    base = min(0.25 * (2 ** attempt), 4.0)
    return base + random.uniform(0, base / 2)


def _parse(raw: bytes) -> Optional[dict[str, Any]]:
    if not raw:
        return None
    try:
        return json.loads(raw.decode("utf-8"))
    except (ValueError, UnicodeDecodeError):
        return None
