# Copyright (C) 2023-2026 QuantumNous
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU Affero General Public License as
# published by the Free Software Foundation, either version 3 of the
# License, or (at your option) any later version.

import csv
import io
import os
import tempfile
import unittest
from datetime import datetime

import export_user_bill
from export_user_bill import fee_text, parse_time, resolve_range, rows_from_logs, user_csv_name, write_bill_csv, write_user_files


def log(other, prompt=1000, quota=0, token_id=0, token_name="", model="m", group="g", created_at=1, log_id=1, log_type=2, completion=0):
    return {
        "id": log_id,
        "created_at": created_at,
        "type": log_type,
        "model_name": model,
        "token_name": token_name,
        "token_id": token_id,
        "group": group,
        "quota": quota,
        "prompt_tokens": prompt,
        "completion_tokens": completion,
        "other": other,
    }


class ExportUserBillTest(unittest.TestCase):
    def test_cache_splits_match_the_bill_page(self):
        cases = [
            (
                '{"cache_tokens":100,"cache_creation_tokens_5m":50,"cache_creation_tokens_1h":20,"cache_creation_tokens_12h":10,"cache_write_tokens":90}',
                (810, 100, 10, 50, 0, 20, 10),
            ),
            (
                '{"cache_creation_tokens":7000,"cache_write_tokens":7000,"cache_creation_tokens_12h":4000}',
                (0, 0, 0, 0, 3000, 0, 4000),
            ),
            (
                '{"cache_creation_tokens":3000,"cache_write_tokens":3000}',
                (0, 0, 3000, 0, 0, 0, 0),
            ),
        ]
        for other, expected in cases:
            rows = rows_from_logs("alice", [log(other, token_name="trial")], {})
            self.assertEqual(
                (
                    rows[0]["input"],
                    rows[0]["cache_read"],
                    rows[0]["cache_write"],
                    rows[0]["write5m"],
                    rows[0]["write30m"],
                    rows[0]["write1h"],
                    rows[0]["write12h"],
                ),
                expected,
            )

    def test_renamed_token_uses_the_current_name_and_refunds_sum_into_the_fee(self):
        rows = rows_from_logs(
            "alice",
            [
                log('{"group_ratio":1}', quota=500000, token_id=3, token_name="old", model="claude", group="default", created_at=1, log_id=1, completion=2),
                log('{"group_ratio":1}', quota=250000, token_id=3, token_name="new", model="claude", group="default", created_at=2, log_id=2, prompt=0),
                log("", quota=100000, log_type=6, prompt=0, model="", group="", token_name=""),
            ],
            {3: "trial"},
        )
        self.assertEqual(["trial"], [row["token"] for row in rows if not row["adjustment"]])
        self.assertEqual(750000, rows[0]["quota"])
        refunds = [row for row in rows if row["adjustment"]]
        self.assertEqual(-100000, refunds[0]["quota"])

    def test_csv_summary_uses_the_display_currency(self):
        rows = rows_from_logs("alice", [log("{}", quota=500000, token_name="trial", model="claude", group="default")], {})
        buffer = io.StringIO()
        original = export_user_bill.sys.stdout
        export_user_bill.sys.stdout = buffer
        try:
            write_bill_csv("", rows, {"type": "USD", "usd_rate": 7.3, "custom_rate": 1, "quota_per_unit": 500000})
        finally:
            export_user_bill.sys.stdout = original
        records = list(csv.reader(io.StringIO(buffer.getvalue().lstrip("\ufeff"))))
        self.assertEqual(
            ["用户", "令牌", "分组", "模型", "输入 Token", "输出 Token", "缓存读取", "缓存写入", "缓存写入5min", "缓存写入30min", "缓存写入1h", "缓存写入12h", "费用"],
            records[0],
        )
        self.assertEqual("1.000000", records[1][-1])
        self.assertEqual("合计", records[2][0])
        self.assertEqual("1.000000", records[2][-1])
        self.assertEqual("7.300000", fee_text(500000, {"type": "CNY", "usd_rate": 7.3, "custom_rate": 1, "quota_per_unit": 500000}))

    def test_each_user_is_written_to_its_own_file(self):
        alice = rows_from_logs("alice", [log("{}", quota=500000, token_name="trial", model="claude", group="default")], {})
        bob = rows_from_logs("bob/a", [log("{}", quota=250000, token_name="other", model="gpt", group="vip")], {})
        with tempfile.TemporaryDirectory() as directory:
            paths = write_user_files(directory, [{"id": 4, "name": "alice"}, {"id": 8, "name": "bob/a"}], alice + bob, {"type": "USD", "usd_rate": 7.3, "custom_rate": 1, "quota_per_unit": 500000})
            self.assertEqual([os.path.join(directory, "4_alice.csv"), os.path.join(directory, "8_bob_a.csv")], paths)
            with open(paths[0], encoding="utf-8-sig", newline="") as handle:
                records = list(csv.reader(handle))
            self.assertEqual("alice", records[1][0])
            self.assertEqual("合计", records[-1][0])
            self.assertEqual("1.000000", records[-1][-1])
            with open(paths[1], encoding="utf-8-sig", newline="") as handle:
                records = list(csv.reader(handle))
            self.assertEqual("0.500000", records[-1][-1])
        self.assertEqual("9_ok.csv", user_csv_name(9, "ok"))

    def test_date_range_includes_the_end_day(self):
        now = datetime(2026, 12, 3, 16, 0, 0).astimezone()
        start, end = resolve_range("", "", now)
        self.assertEqual(int(datetime(2026, 12, 1, 0, 0, 0).astimezone().timestamp()), start)
        self.assertEqual(int(now.timestamp()), end)
        self.assertEqual(int(datetime(2026, 11, 2, 23, 59, 59).astimezone().timestamp()), parse_time("2026-11-02", True, now.tzinfo))


if __name__ == "__main__":
    unittest.main()
