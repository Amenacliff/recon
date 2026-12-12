"""The reconciliation agent's tools (its guardrails) and its loop, driven by a
scripted fake model. Needs a throwaway, migrated Postgres in TEST_DATABASE_URL."""

import json
import os
import uuid
from decimal import Decimal
from types import SimpleNamespace

import psycopg
import pytest

from recon.agent import AgentBusy, _start_run, run_agent
from recon.tools import SCHEMAS, Tools, open_items

pytestmark = pytest.mark.skipif(
    not os.environ.get("TEST_DATABASE_URL"), reason="TEST_DATABASE_URL not set")


def test_schemas_are_strict():
    for s in SCHEMAS:
        p = s["parameters"]
        assert s["strict"] and p["additionalProperties"] is False
        assert set(p["required"]) == set(p["properties"]), s["name"]


@pytest.fixture
def conn():
    with psycopg.connect(os.environ["TEST_DATABASE_URL"], autocommit=True) as c:
        yield c


@pytest.fixture
def books(conn):
    """A user with a bank and a card statement, an invoice, its credit note and a
    packing slip. Returns (user_id, ids by name)."""
    user = conn.execute("INSERT INTO users (email, password_hash) VALUES (%s, 'x') "
                        "RETURNING id::text", (f"recon-{uuid.uuid4()}@example.com",)).fetchone()[0]
    ids = {}

    def doc(name, data, total=None, ref=None):
        d = conn.execute(
            """INSERT INTO documents (user_id, storage_key, original_filename, content_hash)
               VALUES (%s, %s, %s, %s) RETURNING id::text""",
            (user, f"k/{name}", name, uuid.uuid4().hex)).fetchone()[0]
        e = conn.execute(
            """INSERT INTO extractions (document_id, model, prompt_version, vendor_name,
                   total_amount, currency, reference_no, data)
               VALUES (%s, 'm', 'p', %s, %s, 'USD', %s, %s) RETURNING id::text""",
            (d, data.get("vendor_name"), total, ref, json.dumps(data))).fetchone()[0]
        ids[name] = d
        return e

    def line(extraction, name, amount, direction, narration):
        ids[name] = conn.execute(
            """INSERT INTO transactions (extraction_id, user_id, txn_date, amount, direction,
                   narration) VALUES (%s, %s, '2026-03-10', %s, %s, %s) RETURNING id::text""",
            (extraction, user, amount, direction, narration)).fetchone()[0]

    bank = doc("bank", {"doc_type": "bank_statement"})
    card = doc("card", {"doc_type": "card_statement"})
    line(bank, "pay", "100", "debit", "ACME SUPPLIES")
    line(bank, "fee", "5", "debit", "MONTHLY FEE")
    line(bank, "to_card", "50", "debit", "VISA PAYMENT")
    line(bank, "deposit", "900", "credit", "SQUARE DEPOSIT")
    line(card, "card_in", "50", "credit", "PAYMENT THANK YOU")
    doc("inv", {"doc_type": "invoice", "vendor_name": "Acme", "checks": []}, 120, "A-1")
    doc("cn", {"doc_type": "credit_note", "vendor_name": "Acme", "applies_to_invoice": "A-1",
               "checks": []}, 20, "CN-1")
    doc("slip", {"doc_type": "unknown"})
    yield user, ids
    conn.execute("DELETE FROM users WHERE id = %s", (user,))


def pay(tools, ids, allocations, kind="payment"):
    return tools.call("record_match", {
        "transaction_id": ids["pay"], "kind": kind, "allocations": allocations,
        "related_transaction_id": None, "confidence": 0.9, "reason": "test"})


def alloc(doc, amount, applies_to=None):
    return {"document_id": doc, "amount": amount, "applies_to_invoice_id": applies_to}


def test_payment_must_match_what_is_owed(conn, books):
    user, ids = books
    tools = Tools(conn, user)
    assert "has 120" in pay(tools, ids, [alloc(ids["inv"], 100)])["error"]
    # With the credit note applied in the same call, 100 settles it.
    out = pay(tools, ids, [alloc(ids["inv"], 100), alloc(ids["cn"], 20, ids["inv"])])
    assert out == {"ok": True, "open_balances_now": {ids["inv"]: "0.0000", ids["cn"]: "0.0000"}}
    assert open_items(conn, user) == []
    # Recording the same line again replaces it (idempotent), not doubles it.
    assert pay(tools, ids, [alloc(ids["inv"], 100), alloc(ids["cn"], 20, ids["inv"])])["ok"]
    assert conn.execute("SELECT count(*) FROM matches WHERE user_id = %s",
                        (user,)).fetchone()[0] == 2


def test_partial_payment_leaves_balance_open(conn, books):
    user, ids = books
    tools = Tools(conn, user)
    assert pay(tools, ids, [alloc(ids["inv"], 100)], kind="partial_payment")["ok"]
    [item] = open_items(conn, user)
    assert item["open_balance"] == Decimal("20.0000")


def test_guardrails(conn, books):
    user, ids = books
    tools = Tools(conn, user)
    assert "not a financial document" not in str(pay(tools, ids, [alloc(ids["slip"], 100)]))
    assert "only invoices and receipts" in pay(tools, ids, [alloc(ids["slip"], 100)])["error"]
    assert "takes no documents" in pay(tools, ids, [alloc(ids["inv"], 100)], "bank_fee")["error"]
    assert "no statement line" in tools.call("record_match", {
        "transaction_id": str(uuid.uuid4()), "kind": "bank_fee", "allocations": [],
        "related_transaction_id": None, "confidence": 0.9, "reason": "x"})["error"]
    deposit = tools.call("record_match", {
        "transaction_id": ids["deposit"], "kind": "payment",
        "allocations": [alloc(ids["inv"], 120)], "related_transaction_id": None,
        "confidence": 0.9, "reason": "x"})
    assert "money in can't pay" in deposit["error"]
    assert "bad arguments" in tools.call("record_match", {"transaction_id": ids["pay"]})["error"]


def test_confirmed_line_cannot_be_overridden(conn, books):
    user, ids = books
    conn.execute("""INSERT INTO matches (user_id, transaction_id, kind, method, reason, status)
                    VALUES (%s, %s, 'missing_document', 'manual', 'checked', 'confirmed')""",
                 (user, ids["pay"]))
    assert "confirmed" in pay(Tools(conn, user), ids, [alloc(ids["inv"], 120)])["error"]


def test_transfer_pairs_both_lines(conn, books):
    user, ids = books
    tools = Tools(conn, user)
    args = {"transaction_id": ids["to_card"], "kind": "transfer", "allocations": [],
            "confidence": 0.9, "reason": "card bill"}
    assert "related_transaction_id" in tools.call(
        "record_match", {**args, "related_transaction_id": ids["fee"]})["error"]
    assert tools.call("record_match", {**args, "related_transaction_id": ids["card_in"]})["ok"]
    unresolved = tools.call("list_statement_lines", {"only_unresolved": True})
    assert {x["id"] for x in unresolved["lines"]} == {ids["pay"], ids["fee"], ids["deposit"]}


def fee(tools, ids, kind="bank_fee"):
    return tools.call("record_match", {
        "transaction_id": ids["fee"], "kind": kind, "allocations": [],
        "related_transaction_id": None, "confidence": 0.9, "reason": "test"})


def test_person_rejection_is_shown_and_respected(conn, books):
    user, ids = books
    tools = Tools(conn, user)
    assert fee(tools, ids)["ok"]
    conn.execute("UPDATE matches SET status = 'rejected', note = 'that is the card rental' "
                 "WHERE transaction_id = %s", (ids["fee"],))

    [line] = [x for x in tools.call("list_statement_lines", {"only_unresolved": True})["lines"]
              if x["id"] == ids["fee"]]
    assert line["recorded"] is None  # a rejection doesn't resolve the line
    assert line["rejected_by_person"] == [
        {"kind": "bank_fee", "document_id": None, "persons_note": "that is the card rental"}]

    assert "rejected bank_fee" in fee(tools, ids)["error"]
    assert fee(tools, ids, "missing_document")["ok"]  # something else is fine


def transfer(tools, ids, a, b):
    return tools.call("record_match", {
        "transaction_id": ids[a], "kind": "transfer", "allocations": [],
        "related_transaction_id": ids[b], "confidence": 0.9, "reason": "test"})


def test_rejected_transfer_blocks_only_that_pairing(conn, books):
    user, ids = books
    tools = Tools(conn, user)
    card = conn.execute("SELECT extraction_id FROM transactions WHERE id = %s",
                        (ids["card_in"],)).fetchone()[0]
    ids["card_in2"] = conn.execute(
        """INSERT INTO transactions (extraction_id, user_id, txn_date, amount, direction,
               narration) VALUES (%s, %s, '2026-03-11', 50, 'credit', 'PAYMENT')
           RETURNING id::text""",
        (card, user)).fetchone()[0]
    assert transfer(tools, ids, "to_card", "card_in")["ok"]
    conn.execute("UPDATE matches SET status = 'rejected', note = 'the other card payment' "
                 "WHERE kind = 'transfer' AND user_id = %s", (user,))

    assert "rejected this transfer pairing" in transfer(tools, ids, "to_card", "card_in")["error"]
    assert "rejected this transfer pairing" in transfer(tools, ids, "card_in", "to_card")["error"]
    assert transfer(tools, ids, "to_card", "card_in2")["ok"]


def test_rerecording_a_line_drops_its_old_transfer_partner(conn, books):
    user, ids = books
    tools = Tools(conn, user)
    assert transfer(tools, ids, "to_card", "card_in")["ok"]
    # The agent changes its mind about the card line: the bank line's mirrored
    # transfer row must go too, or it could later be confirmed on its own.
    assert tools.call("record_match", {
        "transaction_id": ids["card_in"], "kind": "income", "allocations": [],
        "related_transaction_id": None, "confidence": 0.9, "reason": "refund"})["ok"]
    assert conn.execute("SELECT count(*) FROM matches WHERE transaction_id = %s",
                        (ids["to_card"],)).fetchone()[0] == 0


def test_dismissed_flag_survives_runs_and_is_not_readded(conn, books):

    user, ids = books
    tools = Tools(conn, user)
    flag = {"document_id": ids["inv"], "kind": "duplicate_document", "detail": "looks like A-1",
            "related_document_id": None}
    assert tools.call("flag_document", flag)["ok"]
    conn.execute("UPDATE document_flags SET status = 'dismissed', note = 'two real invoices' "
                 "WHERE document_id = %s", (ids["inv"],))

    run_id, since = _start_run(conn, user, "m")  # a new run, raising it again
    out = Tools(conn, user, run_id, since).call("flag_document", flag)
    assert out == {"skipped": "a person already looked at this and dismissed it",
                   "persons_note": "two real invoices"}
    assert conn.execute("SELECT status FROM document_flags WHERE user_id = %s",
                        (user,)).fetchall() == [("dismissed",)]
    # ...and a dismissed duplicate_document flag no longer hides the invoice.
    assert [i["id"] for i in open_items(conn, user)] == [ids["inv"]]


# --- the loop, with a scripted model --------------------------------------


class Item(SimpleNamespace):
    def model_dump(self, **_):
        return dict(vars(self))


def call(name, **args):
    return Item(type="function_call", name=name, arguments=json.dumps(args),
                call_id=f"c-{uuid.uuid4().hex[:6]}")


class ScriptedModel:
    """Plays back one list of tool calls per turn and records what it was sent."""

    def __init__(self, turns):
        self.turns = list(turns)
        self.sent = []
        self.responses = self

    def create(self, **kw):
        self.sent.append(kw["input"][:])
        output = self.turns.pop(0)
        return SimpleNamespace(output=output, output_text="",
                               usage=SimpleNamespace(input_tokens=1000, output_tokens=100))


def no_doc(txn, kind, related=None):
    return call("record_match", transaction_id=txn, kind=kind, allocations=[],
                related_transaction_id=related, confidence=0.9, reason=kind)


def test_agent_loop_records_and_finishes(conn, books):
    user, ids = books
    model = ScriptedModel([
        [call("list_statement_lines", only_unresolved=True)],
        [call("finish", summary="too early")],  # refused: lines still open
        [call("record_match", transaction_id=ids["pay"], kind="payment",
              allocations=[alloc(ids["inv"], 100), alloc(ids["cn"], 20, ids["inv"])],
              related_transaction_id=None, confidence=0.95, reason="A-1 less CN-1"),
         no_doc(ids["fee"], "bank_fee"), no_doc(ids["deposit"], "income"),
         no_doc(ids["to_card"], "transfer", ids["card_in"])],
        [call("finish", summary="all done")],
    ])
    r = run_agent(conn, user, model="gpt-6-luna", client=model)

    assert (r.status, r.summary, r.usage.turns, r.usage.tool_calls) == (
        "finished", "all done", 4, 7)
    assert (r.usage.input_tokens, r.usage.output_tokens) == (4000, 400)
    assert r.usage.cost_usd == Decimal("0.0006")
    # The refused finish came back to the model as an error it could act on.
    assert "still have nothing recorded" in model.sent[2][-1]["output"]
    kinds = conn.execute("SELECT kind, run_id IS NOT NULL FROM matches WHERE user_id = %s "
                         "ORDER BY kind", (user,)).fetchall()
    assert kinds == [("bank_fee", True), ("credit_applied", True), ("income", True),
                     ("payment", True), ("transfer", True), ("transfer", True)]
    assert conn.execute("SELECT status, turns, cost_usd FROM recon_runs WHERE id = %s",
                        (r.run_id,)).fetchone() == ("finished", 4, Decimal("0.000600"))


def decide_every_line(ids, confidence=0.95):
    """One turn of record_match calls that settles every line in books."""
    return [call("record_match", transaction_id=ids["pay"], kind="payment",
                 allocations=[alloc(ids["inv"], 100), alloc(ids["cn"], 20, ids["inv"])],
                 related_transaction_id=None, confidence=confidence, reason="A-1 less CN-1"),
            no_doc(ids["fee"], "bank_fee"), no_doc(ids["deposit"], "income"),
            no_doc(ids["to_card"], "transfer", ids["card_in"])]


def proposals(conn, user):
    return conn.execute(
        "SELECT t.narration, m.kind, m.run_id::text FROM matches m "
        "JOIN transactions t ON t.id = m.transaction_id "
        "WHERE m.user_id = %s ORDER BY t.narration, m.kind", (user,)).fetchall()


def test_agent_stops_at_turn_limit_and_keeps_what_it_decided(conn, books, monkeypatch):
    user, ids = books
    monkeypatch.setattr("recon.agent.MAX_TURNS", 2)
    model = ScriptedModel([[no_doc(ids["fee"], "bank_fee")],
                           [call("list_statement_lines", only_unresolved=True)]])
    r = run_agent(conn, user, model="gpt-6-luna", client=model)
    assert r.status == "gave_up"
    assert conn.execute("SELECT count(*) FROM matches WHERE user_id = %s",
                        (user,)).fetchone()[0] == 1


def test_rerun_keeps_earlier_proposals_until_each_line_is_decided(conn, books):
    user, ids = books
    first = run_agent(conn, user, model="gpt-6-luna", client=ScriptedModel(
        [decide_every_line(ids), [call("finish", summary="done")]]))
    before = proposals(conn, user)
    assert len(before) == 6 and {r[2] for r in before} == {first.run_id}

    # The next run starts: nothing is cleared, but every line is undecided
    # for it and carries what the last run proposed.
    model = ScriptedModel([
        [call("list_statement_lines", only_unresolved=True)],
        [call("finish", summary="nothing to do")],  # refused: earlier work isn't a decision
        [no_doc(ids["fee"], "bank_fee")],
        [],  # stops talking without finish
    ])
    second = run_agent(conn, user, model="gpt-6-luna", client=model)

    listed = json.loads(model.sent[1][-1]["output"])
    assert listed["count"] == 5
    by_line = {line["id"]: line for line in listed["lines"]}
    assert by_line[ids["fee"]]["earlier_proposal"][0]["kind"] == "bank_fee"
    assert all(line["recorded"] is None for line in listed["lines"])
    assert "still have nothing recorded" in model.sent[2][-1]["output"]

    # Only the line it re-decided changed hands; the rest still show last run's
    # proposals, because this run never had its finish accepted.
    after = proposals(conn, user)
    assert len(after) == 6
    assert [r for r in after if r[2] == second.run_id] == [("MONTHLY FEE", "bank_fee",
                                                           second.run_id)]


def test_rerun_sees_earlier_payments_as_owed_and_withdraws_them_when_reused(conn, books):
    user, ids = books
    assert pay(Tools(conn, user), ids, [alloc(ids["inv"], 100),
                                        alloc(ids["cn"], 20, ids["inv"])])["ok"]

    run_id, since = _start_run(conn, user, "m")
    tools = Tools(conn, user, run_id, since)
    inv = tools.call("find_documents", {"text": "A-1", "amount": None, "doc_type": "invoice"})
    assert inv["documents"][0]["open_balance"] == Decimal("120")  # last run's payment ignored
    # The person still sees it paid until it's replaced.
    assert Tools(conn, user)._docs()[ids["inv"]]["open_balance"] == Decimal("0")

    # The agent now thinks the card payment line paid part of A-1 instead.
    assert tools.call("record_match", {
        "transaction_id": ids["to_card"], "kind": "partial_payment",
        "allocations": [alloc(ids["inv"], 50)], "related_transaction_id": None,
        "confidence": 0.7, "reason": "quotes A-1"})["ok"]
    rows = conn.execute("SELECT transaction_id::text FROM matches WHERE user_id = %s",
                        (user,)).fetchall()
    assert rows == [(ids["to_card"],)]  # the earlier claim on A-1 (and its credit) is gone
    assert Tools(conn, user)._docs()[ids["inv"]]["open_balance"] == Decimal("70")


def test_finished_rerun_clears_flags_it_did_not_raise_again(conn, books):
    user, ids = books
    tools = Tools(conn, user)
    for doc, kind in ((ids["slip"], "not_a_financial_document"), (ids["cn"], "other"),
                      (ids["inv"], "total_mismatch")):
        assert tools.call("flag_document", {"document_id": doc, "kind": kind, "detail": "x",
                                            "related_document_id": None})["ok"]
    conn.execute("UPDATE document_flags SET status = 'dismissed' WHERE document_id = %s",
                 (ids["inv"],))

    model = ScriptedModel([
        [call("flag_document", document_id=ids["slip"], kind="not_a_financial_document",
              detail="packing slip", related_document_id=None)],
        decide_every_line(ids),
        [call("finish", summary="done")],
    ])
    run_agent(conn, user, model="gpt-6-luna", client=model)
    flags = conn.execute("SELECT kind, status, detail FROM document_flags WHERE user_id = %s "
                         "ORDER BY kind", (user,)).fetchall()
    assert flags == [("not_a_financial_document", "open", "packing slip"),
                     ("total_mismatch", "dismissed", "x")]


def test_one_run_per_user_at_a_time(conn, books):
    user, _ = books
    with psycopg.connect(os.environ["TEST_DATABASE_URL"], autocommit=True) as other:
        other.execute("SELECT pg_advisory_lock(hashtext('recon:' || %s))", (user,))
        with pytest.raises(AgentBusy):
            run_agent(conn, user, model="m", client=ScriptedModel([]))


class BrokenModel:
    responses = SimpleNamespace(create=lambda **kw: (_ for _ in ()).throw(TimeoutError("slow")))


def test_failed_run_is_recorded_then_raised(conn, books):
    user, _ = books
    with pytest.raises(TimeoutError):
        run_agent(conn, user, model="gpt-6-luna", client=BrokenModel())
    assert conn.execute("SELECT status, summary FROM recon_runs WHERE user_id = %s",
                        (user,)).fetchone() == ("failed", "TimeoutError: slow")


# --- the live feed -------------------------------------------------------


def test_agent_steps_reach_the_live_feed(conn, books):
    """Each tool call sends one readable step on recon_events, for the web app."""
    user, ids = books
    with psycopg.connect(os.environ["TEST_DATABASE_URL"], autocommit=True) as listener:
        listener.execute("LISTEN recon_events")
        model = ScriptedModel([
            [call("find_documents", text="acme", amount=120, doc_type=None)],
            [call("record_match", transaction_id=ids["pay"], kind="payment",
                  allocations=[alloc(ids["inv"], 100), alloc(ids["cn"], 20, ids["inv"])],
                  related_transaction_id=None, confidence=0.95, reason="A-1 less CN-1"),
             no_doc(ids["fee"], "bank_fee"), no_doc(ids["deposit"], "income"),
             no_doc(ids["to_card"], "transfer", ids["card_in"])],
            [call("flag_document", document_id=ids["slip"], kind="not_a_financial_document",
                  detail="A packing slip.", related_document_id=None)],
            [call("finish", summary="all done")],
        ])
        r = run_agent(conn, user, model="gpt-6-luna", client=model)
        steps = []
        for n in listener.notifies(timeout=1, stop_after=200):
            p = json.loads(n.payload)
            assert p["user_id"] == user
            if p["type"] == "agent_step":
                steps.append(p)

    assert all(s["run_id"] == r.run_id for s in steps)
    summaries = [s["summary"] for s in steps]
    assert summaries[0] == "Searched documents “acme” near 120.00: 1 found"
    assert summaries[1] == ("Proposed payment for 10 Mar ACME SUPPLIES −100.00 → invoice A-1, "
                            "credit note CN-1 (95%)")
    assert steps[1]["line_id"] == ids["pay"]
    assert steps[1]["document_ids"] == [ids["inv"], ids["cn"]]
    assert "transfer between accounts for 10 Mar VISA PAYMENT −50.00 → 10 Mar PAYMENT " \
           "THANK YOU 50.00" in summaries[4]
    assert summaries[5] == "Flagged a document: not a financial document. A packing slip."
    assert summaries[6] == "Finished. all done"
    assert len(steps) == 7


def test_a_broken_feed_does_not_break_the_run(conn, books, monkeypatch):
    user, ids = books

    def boom(*a, **k):
        raise RuntimeError("feed down")

    monkeypatch.setattr("recon.live.describe_step", boom)
    r = run_agent(conn, user, model="gpt-6-luna",
                  client=ScriptedModel([[no_doc(ids["fee"], "bank_fee")],
                                        [call("finish", summary="x")], []]))
    assert r.status == "finished"  # the loop went on despite the feed
    assert conn.execute("SELECT count(*) FROM matches WHERE user_id = %s",
                        (user,)).fetchone()[0] == 1


def test_notify_step_never_raises():
    from recon.live import notify_step

    class Closed:
        def execute(self, *a):
            raise psycopg.OperationalError("connection is closed")

    notify_step(Closed(), "u", "r", {"tool": "x", "summary": "y"})  # no exception
