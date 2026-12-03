#!/usr/bin/env python3
# Copyright (C) 2023-2026 QuantumNous
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU Affero General Public License as
# published by the Free Software Foundation, either version 3 of the
# License, or (at your option) any later version.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
# GNU Affero General Public License for more details.
#
# You should have received a copy of the GNU Affero General Public License
# along with this program. If not, see <https://www.gnu.org/licenses/>.
#
# For commercial licensing, please contact support@quantumnous.com

"""Export user bills as CSV. The totals follow the bill page."""

import argparse
import csv
import json
import math
import os
import sqlite3
import sys
from datetime import datetime, timedelta

LOG_TYPE_CONSUME = 2
LOG_TYPE_REFUND = 6
DEFAULT_QUOTA_PER_UNIT = 500_000.0
DEFAULT_USD_EXCHANGE_RATE = 7.3
CSV_HEADER = [
    "用户",
    "令牌",
    "分组",
    "模型",
    "输入 Token",
    "输出 Token",
    "缓存读取",
    "缓存写入",
    "缓存写入5min",
    "缓存写入30min",
    "缓存写入1h",
    "缓存写入12h",
    "费用",
]


def main():
    parser = argparse.ArgumentParser(
        description="导出用户账单为 CSV。费用按站点的额度展示设置换算成数字，最后一行是合计。\n"
        "输入 Token 是未计入缓存的输入。缓存写入是没有时长标记的写入。\n"
        "缺省时间范围是本月 1 日 0 点到现在。\n"
        "PostgreSQL 需要 pip install 'psycopg[binary]'，MySQL 需要 pip install pymysql。",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    parser.add_argument("-all", "--all", action="store_true", help="导出时间范围内有消费或退款的全部用户")
    parser.add_argument("-user", "--user", action="append", default=[], help="用户 ID 或用户名，可重复")
    parser.add_argument("-start", "--start", default="", help="开始时间：Unix 秒、YYYY-MM-DD、YYYY-MM-DD HH:MM:SS 或 RFC3339")
    parser.add_argument("-end", "--end", default="", help="结束时间，格式同 -start；只写日期时包含当天")
    parser.add_argument("-o", "--output", default="", help="把所有用户写入同一个文件，缺省写到标准输出")
    parser.add_argument("-dir", "--dir", default="", help="每个用户写入这个文件夹里的一个 CSV")
    args = parser.parse_args()
    if args.output not in ("", "-") and args.dir != "":
        print("-o 和 -dir 不能同时使用", file=sys.stderr)
        return 2
    if args.all == (len(args.user) > 0):
        if args.all:
            print("-user 和 -all 不能同时使用", file=sys.stderr)
        else:
            parser.print_help(sys.stderr)
        return 2

    load_env_file(".env")
    start, end = resolve_range(args.start, args.end, datetime.now().astimezone())
    if start > end:
        print("开始时间晚于结束时间", file=sys.stderr)
        return 2

    main_db = connect_database(os.environ.get("SQL_DSN", ""), sqlite_default=True)
    log_dsn = os.environ.get("LOG_SQL_DSN", "")
    log_db = main_db if log_dsn == "" else connect_database(log_dsn, sqlite_default=False)
    try:
        display = load_quota_display(main_db)
        users = resolve_users(main_db, log_db, args.all, args.user, start, end)
        rows = []
        for user in users:
            logs = load_logs(log_db, user["id"], start, end)
            names = load_token_names(main_db, user["id"], token_ids_from_logs(logs))
            rows.extend(rows_from_logs(user["name"], logs, names))
        sort_rows(rows)
        if args.dir != "":
            files = write_user_files(args.dir, users, rows, display)
        else:
            files = [args.output or "-"]
            write_bill_csv(args.output, rows, display)
    finally:
        log_db.close()
        if log_db is not main_db:
            main_db.close()
    print(
        "已导出 %d 个文件、%d 行，时间范围 %s 至 %s"
        % (
            len(files),
            len(rows),
            datetime.fromtimestamp(start).astimezone().isoformat(),
            datetime.fromtimestamp(end).astimezone().isoformat(),
        ),
        file=sys.stderr,
    )
    return 0


def load_env_file(path):
    if not os.path.exists(path):
        return
    with open(path, encoding="utf-8") as handle:
        for line in handle:
            line = line.strip()
            if line == "" or line.startswith("#") or "=" not in line:
                continue
            key, value = line.split("=", 1)
            key = key.strip()
            if key == "" or key in os.environ:
                continue
            value = value.strip()
            if len(value) >= 2 and value[0] == value[-1] and value[0] in ("'", '"'):
                value = value[1:-1]
            os.environ[key] = value


def resolve_range(start_text, end_text, now):
    month_start = now.replace(day=1, hour=0, minute=0, second=0, microsecond=0)
    start = int(month_start.timestamp())
    end = int(now.timestamp())
    if start_text.strip() != "":
        start = parse_time(start_text, False, now.tzinfo)
    if end_text.strip() != "":
        end = parse_time(end_text, True, now.tzinfo)
    return start, end


def parse_time(value, date_is_end, tzinfo):
    value = value.strip()
    if value.lstrip("-").isdigit():
        return int(value)
    try:
        parsed = datetime.strptime(value, "%Y-%m-%d")
    except ValueError:
        parsed = None
    if parsed is not None:
        parsed = parsed.replace(tzinfo=tzinfo)
        if date_is_end:
            parsed += timedelta(days=1) - timedelta(seconds=1)
        return int(parsed.timestamp())
    try:
        parsed = datetime.strptime(value, "%Y-%m-%d %H:%M:%S").replace(tzinfo=tzinfo)
        return int(parsed.timestamp())
    except ValueError:
        pass
    text = value[:-1] + "+00:00" if value.endswith("Z") else value
    try:
        return int(datetime.fromisoformat(text).timestamp())
    except ValueError as exc:
        raise SystemExit("时间无效: %s" % value) from exc


class QueryDatabase:
    def __init__(self, connection, placeholder, quote):
        self.connection = connection
        self.placeholder = placeholder
        self.quote = quote

    def query(self, sql, params=()):
        sql = sql.replace("?", self.placeholder)
        cursor = self.connection.cursor()
        try:
            cursor.execute(sql, params)
            return cursor.fetchall()
        finally:
            cursor.close()

    def close(self):
        self.connection.close()

    def quoted(self, name):
        return self.quote + name + self.quote


def connect_database(dsn, sqlite_default):
    dsn = dsn.strip()
    lower = dsn.lower()
    if lower.startswith("clickhouse://") or lower.startswith("clickhouse:"):
        raise SystemExit("这个脚本不支持 ClickHouse 日志库")
    if lower.startswith("postgres://") or lower.startswith("postgresql://"):
        return connect_postgres(dsn)
    if dsn == "" or lower.startswith("local"):
        if not sqlite_default and dsn == "":
            raise SystemExit("LOG_SQL_DSN 为空")
        path = os.environ.get("SQLITE_PATH", "one-api.db")
        path = path.split("?", 1)[0]
        if path == "":
            path = "one-api.db"
        connection = sqlite3.connect("file:%s?mode=ro" % path, uri=True)
        return QueryDatabase(connection, "?", '"')
    return connect_mysql(dsn)


def connect_postgres(dsn):
    connection = None
    error = None
    try:
        import psycopg

        connection = psycopg.connect(dsn)
    except ImportError:
        error = ImportError
    except Exception:
        raise
    if connection is None:
        try:
            import psycopg2

            connection = psycopg2.connect(dsn)
        except ImportError as exc:
            raise SystemExit("连接 PostgreSQL 需要先安装驱动：pip install 'psycopg[binary]'") from exc
        except Exception:
            if error is not None:
                raise
            raise
    if hasattr(connection, "set_session"):
        connection.set_session(readonly=True, autocommit=True)
    else:
        connection.autocommit = True
        connection.read_only = True
    return QueryDatabase(connection, "%s", '"')


def connect_mysql(dsn):
    if "@tcp(" not in dsn:
        raise SystemExit("无法识别 MySQL DSN，需要 user:password@tcp(host:port)/database 这种格式")
    userinfo, rest = dsn.split("@tcp(", 1)
    user, separator, password = userinfo.partition(":")
    if separator == "":
        raise SystemExit("无法识别 MySQL DSN，需要 user:password@tcp(host:port)/database 这种格式")
    hostport, separator, path = rest.partition(")")
    if separator == "":
        raise SystemExit("无法识别 MySQL DSN，需要 user:password@tcp(host:port)/database 这种格式")
    host, separator, port = hostport.partition(":")
    database = path.lstrip("/").split("?", 1)[0]
    try:
        import pymysql
    except ImportError as exc:
        raise SystemExit("连接 MySQL 需要先安装驱动：pip install pymysql") from exc
    connection = pymysql.connect(
        host=host or "127.0.0.1",
        port=int(port or "3306"),
        user=user,
        password=password,
        database=database,
        charset="utf8mb4",
    )
    connection.autocommit(True)
    cursor = connection.cursor()
    cursor.execute("SET SESSION TRANSACTION READ ONLY")
    cursor.close()
    return QueryDatabase(connection, "%s", "`")


def load_quota_display(db):
    rows = db.query("SELECT key, value FROM options WHERE key IN (?, ?)", ("general_setting", "USDExchangeRate"))
    display = {
        "type": "USD",
        "usd_rate": DEFAULT_USD_EXCHANGE_RATE,
        "custom_rate": 1.0,
        "quota_per_unit": DEFAULT_QUOTA_PER_UNIT,
    }
    quota_rows = db.query("SELECT value FROM options WHERE key = ?", ("QuotaPerUnit",))
    if quota_rows:
        try:
            quota_per_unit = float(str(quota_rows[0][0]).strip())
        except ValueError:
            quota_per_unit = 0
        if quota_per_unit > 0:
            display["quota_per_unit"] = quota_per_unit
    for key, value in rows:
        text = "" if value is None else str(value).strip()
        if key == "USDExchangeRate":
            try:
                rate = float(text)
            except ValueError:
                continue
            if rate > 0:
                display["usd_rate"] = rate
            continue
        if key != "general_setting" or text == "":
            continue
        try:
            setting = json.loads(text)
        except json.JSONDecodeError as exc:
            raise SystemExit("general_setting 不是合法的 JSON") from exc
        if not isinstance(setting, dict):
            continue
        kind = setting.get("quota_display_type")
        if isinstance(kind, str) and kind != "":
            display["type"] = kind
        rate = setting.get("custom_currency_exchange_rate")
        if isinstance(rate, (int, float)) and not isinstance(rate, bool) and rate > 0:
            display["custom_rate"] = float(rate)
    return display


def fee_text(quota, display):
    if display["type"] == "TOKENS":
        return str(int(quota))
    rate = 1.0
    if display["type"] == "CNY":
        rate = display["usd_rate"]
    elif display["type"] == "CUSTOM":
        rate = display["custom_rate"]
    if rate <= 0:
        rate = 1.0
    amount = float(quota) / display["quota_per_unit"] * rate
    return "%.6f" % amount


def resolve_users(main_db, log_db, all_users, queries, start, end):
    if all_users:
        id_rows = log_db.query(
            "SELECT DISTINCT user_id FROM logs WHERE created_at >= ? AND created_at <= ? AND type IN (?, ?)",
            (start, end, LOG_TYPE_CONSUME, LOG_TYPE_REFUND),
        )
        ids = [row[0] for row in id_rows]
        names = {}
        if ids:
            marks = ", ".join("?" for _ in ids)
            found = main_db.query("SELECT id, username FROM users WHERE id IN (%s)" % marks, tuple(ids))
            names = {row[0]: row[1] or "" for row in found}
        users = [{"id": user_id, "name": display_name(user_id, names.get(user_id, ""))} for user_id in ids]
    else:
        users = []
        seen = set()
        for query in queries:
            user = find_user(main_db, query)
            if user["id"] in seen:
                continue
            seen.add(user["id"])
            users.append(user)
    users.sort(key=lambda user: (user["name"], user["id"]))
    return users


def find_user(db, query):
    query = query.strip()
    if query == "":
        raise SystemExit("用户不能为空")
    if query.lstrip("-").isdigit():
        rows = db.query("SELECT id, username FROM users WHERE id = ?", (int(query),))
    else:
        rows = db.query("SELECT id, username FROM users WHERE username = ?", (query,))
    if not rows:
        raise SystemExit("找不到用户 %s" % query)
    return {"id": rows[0][0], "name": display_name(rows[0][0], rows[0][1] or "")}


def display_name(user_id, username):
    if username.strip() == "":
        return str(user_id)
    return username


def load_logs(db, user_id, start, end):
    group = db.quoted("group")
    rows = db.query(
        "SELECT id, created_at, type, model_name, token_name, token_id, %s, quota, prompt_tokens, completion_tokens, other "
        "FROM logs WHERE user_id = ? AND created_at >= ? AND created_at <= ? AND type IN (?, ?)" % group,
        (user_id, start, end, LOG_TYPE_CONSUME, LOG_TYPE_REFUND),
    )
    logs = []
    for row in rows:
        logs.append(
            {
                "id": row[0] or 0,
                "created_at": row[1] or 0,
                "type": row[2] or 0,
                "model_name": row[3] or "",
                "token_name": row[4] or "",
                "token_id": row[5] or 0,
                "group": row[6] or "",
                "quota": row[7] or 0,
                "prompt_tokens": row[8] or 0,
                "completion_tokens": row[9] or 0,
                "other": row[10] if isinstance(row[10], str) else ("" if row[10] is None else str(row[10])),
            }
        )
    return logs


def token_ids_from_logs(logs):
    return sorted({log["token_id"] for log in logs if log["token_id"] > 0})


def load_token_names(db, user_id, token_ids):
    if not token_ids:
        return {}
    marks = ", ".join("?" for _ in token_ids)
    rows = db.query(
        "SELECT id, name FROM tokens WHERE user_id = ? AND id IN (%s)" % marks,
        (user_id, *token_ids),
    )
    return {row[0]: row[1] or "" for row in rows}


def rows_from_logs(username, logs, current_names):
    newest = {}
    buckets = {}
    for log in logs:
        observe_token_name(newest, log)
        parsed = parse_bill_other(log)
        sign = -1 if log["type"] == LOG_TYPE_REFUND else 1
        adjustment = is_unscoped_refund(log)
        if adjustment:
            key = ("adjustment",)
        elif log["token_id"] > 0:
            key = ("token", log["token_id"], log["group"], log["model_name"])
        else:
            key = ("name", log["token_name"], log["group"], log["model_name"])
        bucket = buckets.get(key)
        if bucket is None:
            bucket = empty_bucket(username, adjustment, log)
            buckets[key] = bucket
        add_usage(bucket, log, parsed, sign)
    merged = {}
    for key, bucket in buckets.items():
        if key[0] == "token":
            bucket["token"] = resolved_token_name(key[1], bucket["token"], current_names, newest)
            merge_key = ("row", bucket["token"], bucket["group"], bucket["model"])
        elif key[0] == "name":
            merge_key = ("row", bucket["token"], bucket["group"], bucket["model"])
        else:
            bucket["token"] = ""
            bucket["group"] = ""
            bucket["model"] = ""
            merge_key = ("adjustment",)
        current = merged.get(merge_key)
        if current is None:
            merged[merge_key] = bucket
            continue
        for field in ("input", "output", "cache_read", "cache_write", "write5m", "write30m", "write1h", "write12h", "quota"):
            current[field] += bucket[field]
    return list(merged.values())


def empty_bucket(username, adjustment, log):
    return {
        "user": username,
        "token": "" if adjustment else log["token_name"],
        "group": "" if adjustment else log["group"],
        "model": "" if adjustment else log["model_name"],
        "adjustment": adjustment,
        "input": 0,
        "output": 0,
        "cache_read": 0,
        "cache_write": 0,
        "write5m": 0,
        "write30m": 0,
        "write1h": 0,
        "write12h": 0,
        "quota": 0,
    }


def add_usage(bucket, log, parsed, sign):
    bucket["input"] += sign * parsed["uncached"]
    bucket["output"] += sign * int(log["completion_tokens"])
    bucket["cache_read"] += sign * parsed["cache_read"]
    bucket["cache_write"] += sign * parsed["write_other"]
    bucket["write5m"] += sign * parsed["write5m"]
    bucket["write30m"] += sign * parsed["write30m"]
    bucket["write1h"] += sign * parsed["write1h"]
    bucket["write12h"] += sign * parsed["write12h"]
    bucket["quota"] += sign * int(log["quota"])


def observe_token_name(newest, log):
    if log["token_id"] <= 0 or log["token_name"] == "":
        return
    current = newest.get(log["token_id"])
    if current is not None and (
        log["created_at"] < current["created_at"] or (log["created_at"] == current["created_at"] and log["id"] <= current["id"])
    ):
        return
    newest[log["token_id"]] = {"name": log["token_name"], "created_at": log["created_at"], "id": log["id"]}


def resolved_token_name(token_id, fallback, current_names, newest):
    current = current_names.get(token_id, "")
    if current != "":
        return current
    observed = newest.get(token_id)
    if observed is not None and observed["name"] != "":
        return observed["name"]
    return fallback


def is_unscoped_refund(log):
    return (
        log["type"] == LOG_TYPE_REFUND
        and log["model_name"] == ""
        and log["token_name"] == ""
        and log["token_id"] == 0
        and log["group"] == ""
    )


def parse_bill_other(log):
    fields = {}
    text = log["other"].strip()
    if text != "":
        try:
            decoded = json.loads(text)
        except json.JSONDecodeError:
            decoded = {}
        if isinstance(decoded, dict):
            fields = decoded
    cache_read = json_non_negative(fields.get("cache_tokens")) or 0
    write5m = json_non_negative(fields.get("cache_creation_tokens_5m")) or 0
    write1h = json_non_negative(fields.get("cache_creation_tokens_1h")) or 0
    write12h = json_non_negative(fields.get("cache_creation_tokens_12h")) or 0
    write_total = json_non_negative(fields.get("cache_write_tokens"))
    if write_total is None:
        write_total = json_non_negative(fields.get("cache_creation_tokens"))
    split = write5m + write1h + write12h
    if write_total is None:
        write_total = split
    unlabeled = write_total - split if write_total > split else 0
    write30m = 0
    write_other = unlabeled
    if write12h > 0 and write5m == 0 and write1h == 0:
        write30m = unlabeled
        write_other = 0
    total_input = json_non_negative(fields.get("input_tokens_total"))
    prompt = total_input if total_input is not None else int(log["prompt_tokens"])
    if prompt < 0:
        prompt = 0
    uncached = prompt - cache_read - write_total
    if uncached < 0:
        uncached = 0
    return {
        "uncached": uncached,
        "cache_read": cache_read,
        "write5m": write5m,
        "write30m": write30m,
        "write1h": write1h,
        "write12h": write12h,
        "write_other": write_other,
    }


def json_non_negative(value):
    if value is None or isinstance(value, bool):
        return None
    if isinstance(value, str):
        try:
            value = float(value.strip())
        except ValueError:
            return None
    if isinstance(value, float) and (math.isnan(value) or math.isinf(value)):
        return None
    if not isinstance(value, (int, float)) or value < 0 or value >= 2**63 - 1:
        return None
    return int(value)


def sort_rows(rows):
    rows.sort(key=lambda row: (row["user"], row["adjustment"], row["token"], row["group"], row["model"]))


def write_user_files(directory, users, rows, display):
    os.makedirs(directory, exist_ok=True)
    grouped = {}
    for row in rows:
        grouped.setdefault(row["user"], []).append(row)
    paths = []
    for user in users:
        path = os.path.join(directory, user_csv_name(user["id"], user["name"]))
        write_bill_csv(path, grouped.get(user["name"], []), display)
        paths.append(path)
    return paths


def user_csv_name(user_id, username):
    safe = []
    for char in username:
        if char in '\\/:*?"<>|' or ord(char) < 32:
            safe.append("_")
        else:
            safe.append(char)
    name = "".join(safe).strip(" .")
    if name == "":
        name = str(user_id)
    return "%s_%s.csv" % (user_id, name)


def write_bill_csv(path, rows, display):
    handle = sys.stdout if path in ("", "-") else open(path, "w", encoding="utf-8", newline="")
    try:
        handle.write("\ufeff")
        writer = csv.writer(handle, lineterminator="\r\n")
        writer.writerow(CSV_HEADER)
        total = empty_bucket("", False, {"token_name": "", "group": "", "model_name": ""})
        total["user"] = "合计"
        for row in rows:
            writer.writerow(record(row, display))
            for field in ("input", "output", "cache_read", "cache_write", "write5m", "write30m", "write1h", "write12h", "quota"):
                total[field] += row[field]
        writer.writerow(record(total, display))
    finally:
        if handle is not sys.stdout:
            handle.close()


def record(row, display):
    return [
        row["user"],
        row["token"],
        row["group"],
        row["model"],
        str(row["input"]),
        str(row["output"]),
        str(row["cache_read"]),
        str(row["cache_write"]),
        str(row["write5m"]),
        str(row["write30m"]),
        str(row["write1h"]),
        str(row["write12h"]),
        fee_text(row["quota"], display),
    ]


if __name__ == "__main__":
    sys.exit(main())
