"""Locust workloads for experiment E2 (throughput and latency scaling).

Two workloads, selected by user class on the command line:

  LowContentionUser   bids spread uniformly over AUCTION_COUNT auctions
  HighContentionUser  every bid targets one hot auction

Example (single process):

  RUN_ID=demo locust -f loadtest/locustfile.py --host http://<alb-dns-name> \
      --headless -u 200 -r 50 -t 3m --csv results/e2/demo-low LowContentionUser

Environment:
  RUN_ID         Names this run's auctions. Must be the same on the master and
                 every worker in distributed mode (experiments/e2/run_e2.sh
                 sets it). Defaults to the local start time.
  AUCTION_COUNT  Auctions for the low-contention workload (default 1000).
  THINK_TIME     Seconds each user waits between bids (default 0: closed loop).

Response handling:
  200                accepted bid (success)
  409 bid_too_low    expected under contention; counted as a success because
                     the API answered correctly, and tallied separately
  anything else      failure (5xx, timeouts, unexpected 4xx)

Accept/reject tallies are reported as extra rows with Type "OUTCOME" and
response time 0. analyze_e2.py excludes them from throughput and latency.
"""

import os
import random
import time
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta, timezone

import requests
from locust import FastHttpUser, constant, events, task
from locust.runners import WorkerRunner

RUN_ID = os.environ.get("RUN_ID") or datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%S")
AUCTION_COUNT = int(os.environ.get("AUCTION_COUNT", "1000"))
THINK_TIME = float(os.environ.get("THINK_TIME", "0"))

HOT_AUCTION_ID = f"e2-{RUN_ID}-hot"
LOW_AUCTION_IDS = [f"e2-{RUN_ID}-low-{i:05d}" for i in range(AUCTION_COUNT)]

# Bid amounts come from a microsecond clock so they keep increasing across
# users, processes and machines without coordination. Each auction uses a
# 1-cent increment, so a bid is rejected only when a higher bid committed
# first: exactly the contention E2 is meant to expose.
_AMOUNT_EPOCH_US = 1_767_225_600_000_000  # 2026-01-01T00:00:00Z


def next_amount_cents() -> int:
    return time.time_ns() // 1000 - _AMOUNT_EPOCH_US + random.randint(0, 999)


def _create_auction(session: requests.Session, host: str, auction_id: str) -> None:
    response = session.post(
        f"{host}/auctions",
        json={
            "auction_id": auction_id,
            "seller_id": "e2-locust",
            "starting_price_cents": 0,
            "min_increment_cents": 1,
            "end_time": (datetime.now(timezone.utc) + timedelta(hours=24)).isoformat().replace("+00:00", "Z"),
        },
        timeout=15,
    )
    if response.status_code == 409 and "already_exists" in response.text:
        return
    if response.status_code != 201:
        raise RuntimeError(f"create {auction_id}: HTTP {response.status_code} {response.text[:200]}")


@events.test_start.add_listener
def create_auctions(environment, **_kwargs):
    """Create the auctions once, on the master (or the only) process."""
    if isinstance(environment.runner, WorkerRunner):
        return
    host = environment.host.rstrip("/")
    selected = {cls.__name__ for cls in environment.user_classes}
    auction_ids = []
    if "HighContentionUser" in selected:
        auction_ids.append(HOT_AUCTION_ID)
    if "LowContentionUser" in selected:
        auction_ids.extend(LOW_AUCTION_IDS)

    started = time.monotonic()
    with requests.Session() as session, ThreadPoolExecutor(max_workers=32) as pool:
        list(pool.map(lambda auction_id: _create_auction(session, host, auction_id), auction_ids))
    print(f"[e2] run_id={RUN_ID} created {len(auction_ids)} auctions in {time.monotonic() - started:.1f}s")


class _BidUser(FastHttpUser):
    abstract = True
    wait_time = constant(THINK_TIME)

    def pick_auction(self) -> str:
        raise NotImplementedError

    def _outcome(self, name: str) -> None:
        self.environment.events.request.fire(
            request_type="OUTCOME", name=name, response_time=0, response_length=0,
            exception=None, context={},
        )

    @task
    def bid(self):
        auction_id = self.pick_auction()
        with self.client.post(
            f"/auctions/{auction_id}/bids",
            json={"bidder_id": f"u{id(self) % 100000}", "amount_cents": next_amount_cents()},
            name="POST /auctions/[id]/bids",
            catch_response=True,
        ) as response:
            if response.status_code == 200:
                response.success()
                self._outcome("bid_accepted")
            elif response.status_code == 409 and "bid_too_low" in (response.text or ""):
                response.success()
                self._outcome("bid_too_low")
            else:
                response.failure(f"HTTP {response.status_code}: {(response.text or '')[:120]}")


class LowContentionUser(_BidUser):
    """Bids land on a random auction out of AUCTION_COUNT."""

    def pick_auction(self) -> str:
        return random.choice(LOW_AUCTION_IDS)


class HighContentionUser(_BidUser):
    """Every bid targets the same auction: one hot DynamoDB item."""

    def pick_auction(self) -> str:
        return HOT_AUCTION_ID
