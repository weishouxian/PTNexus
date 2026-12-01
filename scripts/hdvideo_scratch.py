#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""HDvideo 刮刮乐批量执行与收支汇总。

服务端「任务刮刮乐」的实现见 server/internal/service/sitetask/scratch.go，
这个脚本是它的命令行版本：直接打站点接口，把一轮 N 次的收支统计出来，
用来调参（次数/间隔）、核对站点返回结构，或临时手动补一轮。

⚠️ 每刮一次真扣站点电影票，默认 100 次 = 10000 电影票。

用法：
    python scripts/hdvideo_scratch.py                  # 刮 100 次，间隔 5 秒（约 12 分钟）
    python scripts/hdvideo_scratch.py -n 10            # 刮 10 次
    python scripts/hdvideo_scratch.py -n 100 -i 3      # 间隔 3 秒
    python scripts/hdvideo_scratch.py --cookie '...'   # 手工指定 Cookie（默认读生产库）
    python scripts/hdvideo_scratch.py --dry-run        # 只校验配置，不发请求

站点有每日上限（100 次/天），返回
{"ok":false,"error":"今天的刮卡次数已用完（每日上限 100 次），明天再来。"} 时直接结束调用。

Cookie 默认按 PTN_DB_HOST / PTN_DB_PORT / PTN_DB_USER / PTN_DB_PASSWORD / PTN_DB_NAME
连库读 sites.cookie，也可以用 --db-* 参数覆盖；不想连库就直接 --cookie。
"""

import argparse
import gzip
import json
import os
import re
import sys
import time
import urllib.error
import urllib.request
from collections import Counter
from datetime import datetime

SITE = "hdvideo"
ENDPOINT = "https://hdvideo.top/games/scratch/"
ORIGIN = "https://hdvideo.top"
UA = (
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:161.0) "
    "Gecko/20100101 Firefox/161.0"
)

# 生产库连接默认值走环境变量：脚本会进公开仓库，凭据别写死在代码里。
DEFAULT_DB = {
    "host": os.environ.get("PTN_DB_HOST", "127.0.0.1"),
    "port": int(os.environ.get("PTN_DB_PORT", "3306")),
    "user": os.environ.get("PTN_DB_USER", "root"),
    "password": os.environ.get("PTN_DB_PASSWORD", ""),
    "database": os.environ.get("PTN_DB_NAME", "pt_nexus"),
}

# 与服务端 scratchNumberPattern 同口径：从 "电影票 +500" / "上传量 +50.00 GB" 里取数值。
NUMBER_RE = re.compile(r"[-+]?\d[\d,]*(?:\.\d+)?")


def reward_value(text):
    """解析 reward 文案里的数值，取不到返回 None。"""
    match = NUMBER_RE.search(text or "")
    if not match:
        return None
    try:
        return float(match.group(0).replace(",", ""))
    except ValueError:
        return None


def fmt(value):
    """金额格式化：最多两位小数、去尾零、整数部分补千分位（对齐 Go 的 formatScratchAmount）。"""
    text = "%.2f" % value
    text = text.rstrip("0").rstrip(".")
    if text in ("", "-"):
        text = "0"
    negative = text.startswith("-")
    body = text[1:] if negative else text
    if "." in body:
        int_part, frac_part = body.split(".", 1)
        frac_part = "." + frac_part
    else:
        int_part, frac_part = body, ""
    grouped = ""
    for index, char in enumerate(int_part):
        if index > 0 and (len(int_part) - index) % 3 == 0:
            grouped += ","
        grouped += char
    return ("-" if negative else "") + grouped + frac_part


def load_cookie(args):
    """取站点 Cookie：优先命令行，其次生产库。"""
    if args.cookie:
        return args.cookie.strip()
    try:
        import pymysql
    except ImportError:
        sys.exit("缺少 pymysql（或改用 --cookie 手工传）：pip install pymysql")
    conn = pymysql.connect(
        host=args.db_host,
        port=args.db_port,
        user=args.db_user,
        password=args.db_password,
        database=args.db_name,
        charset="utf8mb4",
    )
    try:
        with conn.cursor() as cur:
            cur.execute("select cookie, base_url from sites where site=%s", (SITE,))
            row = cur.fetchone()
    finally:
        conn.close()
    if not row or not row[0]:
        sys.exit("库里 %s 没有 cookie，请先用 --cookie 手工指定" % SITE)
    cookie = row[0].strip()
    try:
        cookie.encode("latin-1")
    except UnicodeEncodeError:
        sys.exit("Cookie 含非 latin-1 字符，无法放进请求头，请检查站点凭据")
    return cookie


def draw_once(cookie):
    """刮一次，返回 (HTTP 状态码, 原始响应字节)。"""
    request = urllib.request.Request(
        ENDPOINT,
        data=b"action=buy",
        method="POST",
        headers={
            "Cookie": cookie,
            "User-Agent": UA,
            "Accept": "*/*",
            "Accept-Language": "zh-CN,zh;q=0.9,zh-TW;q=0.8,en-US;q=0.6,en;q=0.5",
            "Referer": ENDPOINT,
            "Origin": ORIGIN,
            # 表单请求必须声明，否则 PHP 侧收不到 action=buy。
            "Content-Type": "application/x-www-form-urlencoded",
            "X-Requested-With": "XMLHttpRequest",
        },
    )
    try:
        with urllib.request.urlopen(request, timeout=30) as response:
            raw = response.read()
            status = response.status
            if response.headers.get("Content-Encoding") == "gzip":
                raw = gzip.decompress(raw)
            return status, raw
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read() or b""


def looks_like_login_page(text):
    lowered = text.lower()
    return "takelogin.php" in lowered or (
        'name="password"' in lowered and "登录" in text
    )


def snippet(body, limit=160):
    text = body.decode("utf-8", "replace") if isinstance(body, bytes) else str(body)
    text = " ".join(text.split())
    return text[:limit]


def run(args, cookie):
    """主循环：返回统计字典。"""
    stats = {
        "draws": 0,
        "spent": 0.0,
        "bonus": 0.0,
        "upload": 0.0,
        "miss": 0,
        "bonus_n": 0,
        "upload_n": 0,
        "other_n": 0,
        "delta_sum": 0.0,
        "first_balance": None,
        "last_balance": None,
        "stopped": "",
        "records": [],
        "names": Counter(),
    }
    started = time.time()

    for index in range(args.draws):
        if index > 0 and args.interval > 0:
            time.sleep(args.interval)

        status, raw = draw_once(cookie)

        if status in (429, 503):
            stats["stopped"] = "站点限流（HTTP %d），提前结束" % status
            break
        if status < 200 or status >= 300:
            if stats["draws"] == 0:
                sys.exit("站点返回 HTTP %d：%s" % (status, snippet(raw)))
            stats["stopped"] = "站点返回 HTTP %d，提前结束" % status
            break

        trimmed = raw.strip()
        if not trimmed or trimmed[:1] != b"{":
            if looks_like_login_page(raw.decode("utf-8", "replace")):
                if stats["draws"] == 0:
                    sys.exit("Cookie 已失效（站点返回登录页）")
                stats["stopped"] = "Cookie 已失效，提前结束"
                break
            if stats["draws"] == 0:
                sys.exit("接口没有返回 JSON：%s" % snippet(raw))
            stats["stopped"] = "接口返回非 JSON，提前结束"
            break

        try:
            payload = json.loads(trimmed.decode("utf-8", "replace"))
        except ValueError as exc:
            if stats["draws"] == 0:
                sys.exit("返回解析失败：%s" % exc)
            stats["stopped"] = "返回解析失败，提前结束"
            break

        if not payload.get("ok"):
            # 站点拒绝时的原因字段是 error（部分情况用 msg/reward），要按顺序都试。
            reason = (
                payload.get("error")
                or payload.get("msg")
                or payload.get("reward")
                or payload.get("name")
                or "站点未说明原因"
            )
            reason = str(reason).strip() or "站点未说明原因"
            if stats["draws"] == 0:
                # 一次都没刮成：站点侧限制（最常见是每日上限），结束调用即可，不算执行错误。
                stats["stopped"] = "站点拒绝刮奖（%s）" % reason[:100]
                break
            stats["stopped"] = "站点拒绝继续刮（%s）" % reason[:60]
            break

        cost = float(payload.get("cost") or 0)
        delta = float(payload.get("delta") or 0)
        balance = float(payload.get("balance") or 0)
        reward = payload.get("reward") or ""
        kind = str(payload.get("type") or "").strip().lower()

        stats["draws"] += 1
        stats["spent"] += cost
        stats["delta_sum"] += delta
        if balance > 0:
            stats["last_balance"] = balance
            if stats["first_balance"] is None:
                # 第一次响应的 balance 已经扣过本次成本，回推刮奖前余额。
                stats["first_balance"] = balance - delta
        stats["names"][payload.get("name") or reward or "未知"] += 1

        if kind == "bonus":
            stats["bonus_n"] += 1
            value = reward_value(reward)
            if value is not None:
                stats["bonus"] += value
        elif kind == "upload":
            stats["upload_n"] += 1
            value = reward_value(reward)
            if value is not None:
                stats["upload"] += value
        elif kind == "none":
            stats["miss"] += 1
        else:
            stats["other_n"] += 1

        stats["records"].append(
            {
                "index": index + 1,
                "name": payload.get("name"),
                "type": kind,
                "reward": reward,
                "cost": cost,
                "delta": delta,
                "balance": balance,
            }
        )

        if args.progress and stats["draws"] % args.progress == 0:
            elapsed = time.time() - started
            print(
                "  [%3d/%d] 消耗 %s | 得票 %s | 得上传 %s GB | 余额 %s | 用时 %.0fs"
                % (
                    stats["draws"],
                    args.draws,
                    fmt(stats["spent"]),
                    fmt(stats["bonus"]),
                    fmt(stats["upload"]),
                    fmt(stats["last_balance"] or 0),
                    elapsed,
                ),
                flush=True,
            )

    stats["elapsed"] = time.time() - started
    return stats


def report(stats, args):
    """打印汇总，返回汇总文案（与服务端日志同一句话）。"""
    if stats["draws"] == 0:
        print("刮刮乐未执行：%s" % (stats["stopped"] or "没有成功调用"))
        return "刮刮乐未执行：" + (stats["stopped"] or "没有成功调用")

    net = stats["bonus"] - stats["spent"]
    net_text = fmt(net)
    if net > 0:
        net_text = "+" + net_text

    parts = [
        "刮了 %d 次" % stats["draws"],
        "消耗电影票 %s" % fmt(stats["spent"]),
        "获得电影票 %s（中奖 %d 次）" % (fmt(stats["bonus"]), stats["bonus_n"]),
        "获得上传量 %s GB（中奖 %d 次）" % (fmt(stats["upload"]), stats["upload_n"]),
    ]
    if stats["miss"] > 0:
        parts.append("谢谢惠顾 %d 次" % stats["miss"])
    if stats["other_n"] > 0:
        parts.append("其他类型 %d 次" % stats["other_n"])
    parts.append("净收益 %s 电影票" % net_text)
    if stats["last_balance"]:
        parts.append("余额 %s" % fmt(stats["last_balance"]))
    summary = "，".join(parts)
    if stats["stopped"]:
        summary += "；" + stats["stopped"]

    print()
    print("─" * 68)
    print("汇总说明（写进执行日志的那句话）")
    print("─" * 68)
    print(summary)
    print()
    print("─" * 68)
    print("明细")
    print("─" * 68)
    print("  实际刮奖次数      %d / %d" % (stats["draws"], args.draws))
    print("  消耗电影票        %s" % fmt(stats["spent"]))
    print(
        "  获得电影票        %s（中奖 %d 次，命中率 %.1f%%）"
        % (
            fmt(stats["bonus"]),
            stats["bonus_n"],
            stats["bonus_n"] * 100.0 / stats["draws"],
        )
    )
    print(
        "  获得上传量        %s GB（中奖 %d 次，命中率 %.1f%%）"
        % (
            fmt(stats["upload"]),
            stats["upload_n"],
            stats["upload_n"] * 100.0 / stats["draws"],
        )
    )
    print("  谢谢惠顾          %d 次（%.1f%%）" % (stats["miss"], stats["miss"] * 100.0 / stats["draws"]))
    print("  净收益            %s 电影票" % net_text)
    if stats["first_balance"] is not None and stats["last_balance"] is not None:
        real_change = stats["last_balance"] - stats["first_balance"]
        real_text = fmt(real_change)
        if real_change > 0:
            real_text = "+" + real_text
        print("  余额              %s → %s（实际变化 %s）" % (
            fmt(stats["first_balance"]), fmt(stats["last_balance"]), real_text))
        drift = abs((stats["first_balance"] + stats["delta_sum"]) - stats["last_balance"])
        print("  对账              sum(delta)=%s，与余额变化偏差 %s" % (
            fmt(stats["delta_sum"]), fmt(drift)))
    print("  用时              %.1f 秒（平均 %.2f 秒/次）" % (
        stats["elapsed"], stats["elapsed"] / max(stats["draws"], 1)))

    stopped = stats["stopped"] or ""
    if stopped and ("上限" in stopped or "次数已用完" in stopped):
        print()
        print("  提示：站点每日刮卡次数已用完，不是故障；这条限制是站点侧的，明天再跑即可。")

    print()
    print("─" * 68)
    print("奖项分布")
    print("─" * 68)
    for name, count in stats["names"].most_common():
        print("  %-24s %3d 次（%.1f%%）" % (name[:24], count, count * 100.0 / stats["draws"]))
    return summary


def save_records(stats, path):
    """把每次的原始响应落盘，便于事后核对。"""
    os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
    payload = {
        "site": SITE,
        "generated_at": datetime.now().strftime("%Y-%m-%d %H:%M:%S"),
        "summary": {
            key: (dict(value) if isinstance(value, Counter) else value)
            for key, value in stats.items()
            if key != "records"
        },
        "records": stats["records"],
    }
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(payload, handle, ensure_ascii=False, indent=1)
    return path


def build_args(argv):
    parser = argparse.ArgumentParser(
        description="HDvideo 刮刮乐批量执行与收支汇总（每刮一次真扣电影票）"
    )
    parser.add_argument("-n", "--draws", type=int, default=100, help="刮奖次数，默认 100")
    parser.add_argument(
        "-i", "--interval", type=float, default=5.0, help="两次刮奖间隔（秒），默认 5"
    )
    parser.add_argument("--cookie", default="", help="站点 Cookie（默认按 PTN_DB_* 连库读）")
    parser.add_argument("--progress", type=int, default=10, help="每 N 次打印一次进度，0 关闭")
    parser.add_argument(
        "--json-out",
        default="",
        help="明细落盘路径，默认 .tmp/hdvideo_scratch_<时间戳>.json",
    )
    parser.add_argument("--dry-run", action="store_true", help="只校验配置，不发请求")
    parser.add_argument("--db-host", default=DEFAULT_DB["host"])
    parser.add_argument("--db-port", type=int, default=DEFAULT_DB["port"])
    parser.add_argument("--db-user", default=DEFAULT_DB["user"])
    parser.add_argument("--db-password", default=DEFAULT_DB["password"])
    parser.add_argument("--db-name", default=DEFAULT_DB["database"])
    return parser.parse_args(argv)


def main(argv):
    args = build_args(argv)
    if args.draws <= 0:
        sys.exit("--draws 必须大于 0")

    cookie = load_cookie(args)
    print("站点      %s" % SITE)
    print("接口      %s" % ENDPOINT)
    print("次数      %d 次（预计消耗 %s 电影票；站点每日上限 100 次）" % (args.draws, fmt(args.draws * 100)))
    # 每次请求实测约 2 秒，估算里带上它，否则 100 次 × 5 秒会被低估成 8 分钟。
    print(
        "间隔      %.1f 秒（预计用时约 %.0f 分钟）"
        % (args.interval, args.draws * (args.interval + 2) / 60)
    )
    print("Cookie    %s…（%d 字符）" % (cookie[:18], len(cookie)))
    print()

    if args.dry_run:
        print("--dry-run：只做配置校验，未发送任何请求。")
        return 0

    stats = run(args, cookie)
    report(stats, args)

    path = args.json_out or os.path.join(
        ".tmp", "hdvideo_scratch_%s.json" % datetime.now().strftime("%Y%m%d%H%M%S")
    )
    print()
    print("明细已写入 %s" % save_records(stats, path))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
