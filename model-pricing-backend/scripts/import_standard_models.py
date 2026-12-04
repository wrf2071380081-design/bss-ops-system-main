#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""把《平台标准模型目录与各档售价》xlsx 导入 standard_model 表。

口径（2026-12-01 已拍板）：
  * 人民币目录单价与原币目录单价**都写**：同一计费项两条 price_items（CNY / USD）
  * 档位映射：dimensions.context_tier（匹配条件优先，否则档位名）/ period / valid_from / valid_to，
    解析不了的原文写进 condition
  * 按 official_id 匹配（保留既有 id）；uuid 不入库
  * 状态「未上架」的不导；已下架照导（INACTIVE）
  * 不写 operation_log / standard_model_version

用法：
  python scripts/import_standard_models.py --xlsx <文件> --emit-sql out.sql [--skip-author test] [--include-unlisted]
  python scripts/import_standard_models.py --xlsx <文件> --apply --dsn "host=... user=... dbname=..."   # 需要 psycopg
  python scripts/import_standard_models.py --xlsx <文件> --summary
"""
import argparse
import collections
import csv
import json
import re
import sys
import uuid
from decimal import Decimal
from pathlib import Path

try:
    import openpyxl
except ImportError:
    sys.exit("需要 openpyxl：pip install openpyxl")

# xlsx 模型类型 → 我们 model_type（TEXT / IMAGE / VIDEO / AUDIO）
MODEL_TYPE_MAP = {
    "llm": "TEXT",
    "embedding": "TEXT",
    "rerank": "TEXT",
    "asr": "TEXT",
    "tts": "TEXT",
    "image": "IMAGE",
    "video": "VIDEO",
}
# 展示单位 → (unit_code, unit_quantity)
UNIT_MAP = {
    "M Tokens": ("TOKEN", "1000000"),
    "Tokens": ("TOKEN", "1000000"),
    "K Tokens": ("TOKEN", "1000"),
    "张": ("IMAGE", "1"),
    "每秒": ("SECOND", "1"),
    "千次": ("REQUEST", "1000"),
    "每千字符": ("CHARACTER", "1000"),
}

def to_display_unit(amount: str, source_unit: str, display_unit: str) -> str:
    """把按「原计价单位」计价的金额换算到「展示单位」。

    2026-12-03：这份目录里 K Tokens 只出现在 CNY 的原计价单位上（147 行），
    而人民币目录单价本身已经按展示单位（M Tokens）计价，所以正常路径不需要换算。
    这里只兜底「USD 且原计价单位是 K Tokens」的情形，避免再出现 1000 倍误差。
    """
    if not amount or source_unit == display_unit:
        return amount
    if source_unit == "K Tokens" and display_unit == "M Tokens":
        return dec_str(Decimal(amount) * 1000, 8) or amount
    return amount



COLUMNS = [
    "company", "model_type", "name", "official_id",
    "input_modalities", "output_modalities",
    "capacity", "abilities", "price_items", "api_access", "lifecycle", "sources",
    "checked_at", "status",
]


def dec_str(value, places=8):
    """数值转字符串，禁止 float 中间态。"""
    if value is None or value == "":
        return None
    d = Decimal(str(value)).normalize()
    q = d.quantize(Decimal(1).scaleb(-places))
    s = format(q, "f")
    if "." in s:
        s = s.rstrip("0").rstrip(".")
    return s or "0"


# 我们只支持 TEXT / IMAGE / VIDEO / AUDIO 四种模态：
#   text/image/video/audio → 直映
#   rerank/embedding/asr/tts → 都是文本类，映射 TEXT
#   file（xlsx 有 40 个模型用它做输入模态）→ 无法表达，丢弃（其余模态保留）
MODALITY_MAP = {"text": "TEXT", "image": "IMAGE", "video": "VIDEO", "audio": "AUDIO",
                "rerank": "TEXT", "embedding": "TEXT", "asr": "TEXT", "tts": "TEXT",
                # 向量输出（embedding / rerank）：契约只允许 TEXT/IMAGE/VIDEO/AUDIO 四种模态，
                # 这类模型的输出本质是文本向量，按 TEXT 记，避免整条导入被判「模态非法」。
                "vector": "TEXT"}
MODALITY_DROP = {"file"}

# 平台目录里的测试数据名（test-222 / test test copy 等）。业务确认不导入。
TEST_MODEL_NAME = re.compile(r"^(test|demo|temp|tmp)([\s\-_（(]|$)", re.IGNORECASE)


def parse_json_array(raw):
    if raw is None or str(raw).strip() in ("", "None", "null"):
        return []
    text = str(raw).strip()
    if text.startswith("["):
        try:
            arr = json.loads(text)
            out = []
            for x in arr:
                key = str(x).strip().lower()
                if not key or key in MODALITY_DROP:
                    continue
                out.append(MODALITY_MAP.get(key, key.upper()))
            return out
        except Exception:
            pass
    key = text.lower()
    if key in MODALITY_DROP:
        return []
    return [MODALITY_MAP.get(key, key.upper())]


def sql_str(value):
    if value is None:
        return "NULL"
    return "'" + str(value).replace("'", "''") + "'"


def task_type_for(label, model_type):
    """沿用前端 StandardPriceEditor 的 labelChanged 规则。"""
    if re.search(r"缓存.*存储", label):
        return "CACHE_STORAGE"
    if "缓存" in label:
        return "CACHE_INPUT"
    if "输出" in label:
        return f"{model_type}_OUTPUT"
    if "生成" in label and model_type != "TEXT":
        return f"{model_type}_GENERATION"
    return f"{model_type}_INPUT"


def build_dimensions(row, idx):
    """档位维度：context_tier / period / valid_from / valid_to；解析不了就进 condition。"""
    dims = {}
    tier = str(row.get("匹配条件（原始量值）") or "").strip()
    if not tier or tier in ("None", "[]"):
        tier = str(row.get("价格档位") or "").strip()
    if tier and tier not in ("None", "默认档位", "default"):
        dims["context_tier"] = tier
    period = str(row.get("价格时段") or "").strip()
    if period and period != "None":
        dims["period"] = period
    for src, dst in (("价格生效时间（北京时间）", "valid_from"), ("价格失效时间（北京时间）", "valid_to")):
        raw = row.get(src)
        if raw and str(raw).strip() not in ("", "None"):
            dims[dst] = str(raw).strip()[:10]
    # 档位顺序不是合法 dimension 键（白名单：context_tier/resolution/duration_seconds/
    # quality/cache_type/modality/region/deployment/valid_from/valid_to/period/account_tier），
    # 因此顺序写进 condition 文本，不进 dimensions。
    return dims


def condition_text(row):
    """档位原文：给人看的条件文本。"""
    parts = []
    tier = str(row.get("价格档位") or "").strip()
    raw = str(row.get("匹配条件（原始量值）") or "").strip()
    if tier and tier not in ("None", ""):
        parts.append(tier)
    if raw and raw not in ("None", "[]", "") and raw != tier:
        parts.append(raw)
    order = row.get("档位顺序")
    if order not in (None, "", "None"):
        parts.append(f"第{dec_str(order, 0)}档")
    return " · ".join(parts) or "标准"


def item_key(row, label, model_type):
    key = str(row.get("计费项标识") or "").strip()
    if key and key != "None":
        return key
    base = re.sub(r"[^a-z0-9]+", "_", (label or model_type).lower()).strip("_")
    return f"{model_type.lower()}_{base}"


def load_rows(xlsx_path):
    wb = openpyxl.load_workbook(xlsx_path, data_only=True)
    ws = wb["查询结果"]
    rows = list(ws.iter_rows(values_only=True))
    header = [str(h).strip() for h in rows[0]]
    out = []
    for raw in rows[1:]:
        if all(v is None or str(v).strip() == "" for v in raw):
            continue
        out.append(dict(zip(header, raw)))
    return out


def collect(xlsx_path, skip_authors, include_unlisted, skip_no_price=False):
    rows = load_rows(xlsx_path)
    grouped = collections.OrderedDict()
    skipped = collections.Counter()
    for row in rows:
        if not include_unlisted and str(row.get("状态") or "").strip() == "未上架":
            skipped["未上架"] += 1
            continue
        author = str(row.get("作者") or "").strip()
        if author in skip_authors:
            skipped[f"作者={author}"] += 1
            continue
        # 2026-12-03：排除平台目录里的测试数据（test-222 / test-333 / test-444 /
        # test test / test test copy）。按作者过滤会误伤真模型，所以改成按模型名判定：
        # 以 test/demo/temp/tmp 开头且后面是分隔符或结尾的，才是测试数据。
        # 真实模型里没有以这些词开头的（DeepSeek/通义 等都不匹配）。
        if TEST_MODEL_NAME.match(str(row.get("模型名称") or "").strip()):
            skipped["测试数据"] += 1
            continue
        if skip_no_price and str(row.get("价格状态") or "").strip() == "无生效价格":
            skipped["无生效价格"] += 1
            continue
        mid = str(row.get("标准模型ID") or "").strip()
        grouped.setdefault(mid, []).append(row)
    return grouped, skipped, len(rows)


def build_models(grouped):
    models = []
    for mid, rows in grouped.items():
        head = rows[0]
        name = str(head.get("模型名称") or "").strip()
        official_id = str(head.get("模型调用标识") or "").strip()
        if not name or not official_id:
            continue
        raw_type = str(head.get("模型类型") or "").strip().lower()
        model_type = MODEL_TYPE_MAP.get(raw_type, "TEXT")
        company = str(head.get("作者") or "").strip()
        status = "ACTIVE" if str(head.get("状态") or "").strip() == "已上架" else "INACTIVE"

        input_mods = parse_json_array(head.get("输入模态"))
        output_mods = parse_json_array(head.get("输出模态"))

        # 容量规格：上下文长度
        capacity = []
        ctx = head.get("上下文长度")
        if ctx not in (None, "", "None"):
            capacity.append({"key": "context_window", "value": dec_str(ctx, 0),
                             "disclosure": "DISCLOSED", "label": "上下文长度"})
        scale = head.get("模型规模")
        if scale not in (None, "", "None"):
            capacity.append({"key": "model_scale", "value": str(scale).strip(),
                             "disclosure": "DISCLOSED", "label": "模型规模"})

        # 核心能力：模型分类 / 简介（未披露与未核实要标出来）
        abilities = []
        mtype = str(head.get("模型分类") or "").strip()
        if mtype and mtype != "None":
            abilities.append({"key": "model_category", "state": "SUPPORTED",
                              "description": f"分类：{mtype}"})
        intro = str(head.get("模型简介") or "").strip()
        if intro and intro != "None":
            abilities.append({"key": "model_intro", "state": "SUPPORTED",
                              "description": intro[:500]})
        if "image" in [m.lower() for m in input_mods]:
            abilities.append({"key": "vision", "state": "SUPPORTED", "description": "支持图片输入"})

        # API / 访问条件
        api_access = []
        api_access.append({"key": "openai_compatible", "value": "OpenAI 兼容",
                            "disclosure": "DISCLOSED"})
        reasoning = str(head.get("推理模式") or "").strip()
        if reasoning and reasoning != "None":
            api_access.append({"key": "reasoning_mode", "value": reasoning,
                               "disclosure": "DISCLOSED"})

        # 生命周期
        lifecycle = []
        released = str(head.get("公开日期") or "").strip()
        if released and released != "None":
            lifecycle.append({"key": "released_at", "value": released, "disclosure": "DISCLOSED"})
        sunset = str(head.get("计划下架时间（北京时间）") or "").strip()
        if sunset and sunset != "None":
            lifecycle.append({"key": "deprecated_at", "value": sunset[:10], "disclosure": "DISCLOSED"})

        # 官方来源
        sources = []
        card = str(head.get("模型卡链接") or "").strip()
        # 官方来源：业务口径统一叫「官方来源 N」，不再写「模型卡」。
        # xlsx 只给一条模型卡链接，运营后续可在详情里补第二条、第三条
        # （如 gemini-2.5-pro 有 models/pricing/rate-limits 三份官方文档）。
        if card and card != "None" and card.startswith("http"):
            sources.append({"url": card, "label": "官方来源1", "source_kind": "OFFICIAL_DOCS"})

        # 价格项：**按「价格来源币种」只写一条**。
        #
        # 2026-12-03 修正（线上事故）：原来固定写 CNY(人民币目录单价) + USD(原币目录单价)
        # 两条，等于假设「原币 = 美元」。Kimi K3 的来源币种是 CNY，原币单价 0.1 是
        # 「0.1 元 / K Tokens」，被写成了「0.1 美元 / M Tokens」——既凭空多出美元，
        # 又差 1000 倍。数据核对：这份目录里 687 行中 CNY 394 / USD 230，
        # 「同一模型同一计费项出现两个币种」是 0 例，所以不存在需要二选一的真冲突。
        #
        # 口径：
        #   - 币种以「价格来源币种」为准，不再推断；
        #   - CNY 取「人民币目录单价」（该列已按「展示单位」计价，通常就是 M Tokens）；
        #   - USD 取「原币目录单价」，并按「原计价单位 → 展示单位」换算到 M Tokens；
        #   - 若某模型同一计费项真的同时给了两种币种，优先 USD（业务口径）。
        price_items = []
        used_keys = set()
        for row in rows:
            label = str(row.get("计费项") or "").strip()
            if not label or label == "None":
                continue
            display_unit = str(row.get("展示单位") or "").strip()
            source_unit = str(row.get("原计价单位") or "").strip()
            currency = str(row.get("价格来源币种") or "").strip().upper()
            if currency not in ("CNY", "USD"):
                continue
            if currency == "USD":
                amount = dec_str(row.get("原币目录单价"), 8)
                unit_text = source_unit or display_unit
            else:
                amount = dec_str(row.get("人民币目录单价"), 8)
                unit_text = display_unit or source_unit
            if amount is None:
                continue
            unit_code, unit_qty = UNIT_MAP.get(unit_text, ("TOKEN", "1000000"))
            amount = to_display_unit(amount, unit_text, display_unit)
            base_key = item_key(row, label, model_type)
            cond = condition_text(row)
            dims = build_dimensions(row, None)
            task = task_type_for(label, model_type)
            # item_key 必须唯一（契约 + 下游取价用 item_key 作 map 键）：
            #   同一计费项在不同档位有不同价格（Claude 有 2 个上下文档位）
            #   → key = 标识_档位序号_币种
            tier_no = row.get("档位顺序")
            tier_tag = ""
            if tier_no not in (None, "", "None"):
                # 档位顺序形如 1.0 / 2.0 → 取整数部分做标签（1.0 → 1，不能去小数点变成 10）
                tier_head = str(tier_no).strip().split(".")[0]
                if tier_head.isdigit() and tier_head != "0":
                    tier_tag = "_t" + tier_head
            key = f"{base_key}{tier_tag}_{currency.lower()}"
            if key in used_keys:
                suffix = 2
                while f"{key}_v{suffix}" in used_keys:
                    suffix += 1
                key = f"{key}_v{suffix}"
            used_keys.add(key)
            price_items.append({
                "label": label, "amount": amount, "currency": currency,
                "item_key": key, "condition": cond, "task_type": task,
                "unit_code": unit_code, "dimensions": dims or None,
                "source_url": card if (card and card != "None" and card.startswith("http")) else None,
                "unit_quantity": unit_qty,
            })

        checked = str(head.get("目录更新时间（北京时间）") or "").strip()
        checked_at = checked[:10] if checked and checked != "None" else None

        # 沙箱测试条目（test11 / test-555 / reanker-test 等）一律不入库
        if official_id.lower().startswith("test/") or "test" in official_id.lower():
            continue

        models.append({
            "company": company, "model_type": model_type, "name": name,
            "official_id": official_id,
            "input_modalities": input_mods, "output_modalities": output_mods,
            "capacity": capacity, "abilities": abilities, "price_items": price_items,
            "api_access": api_access, "lifecycle": lifecycle, "sources": sources,
            "checked_at": checked_at, "status": status,
        })
    return models


def emit_sql(models):
    """生成 standard_model + standard_model_version 的 INSERT。

    版本快照是必须的：读适配器要求 VersionNo != 0 且 Revision != 0，
    且列表查询要求 EXISTS(standard_model_version)，否则模型直接不出现。
    """
    lines = []
    lines.append("BEGIN;")
    for m in models:
        cols = ["company", "model_type", "name", "official_id", "input_modalities", "output_modalities",
                "capacity", "abilities", "price_items", "api_access", "lifecycle", "sources",
                "checked_at", "status", "created_at", "updated_at", "created_by", "updated_by", "request_id"]
        vals = [
            sql_str(m["company"]), sql_str(m["model_type"]), sql_str(m["name"]), sql_str(m["official_id"]),
            "ARRAY[" + ",".join(sql_str(x) for x in m["input_modalities"]) + "]::text[]",
            "ARRAY[" + ",".join(sql_str(x) for x in m["output_modalities"]) + "]::text[]",
            sql_str(json.dumps(m["capacity"], ensure_ascii=False)),
            sql_str(json.dumps(m["abilities"], ensure_ascii=False)),
            sql_str(json.dumps(m["price_items"], ensure_ascii=False)),
            sql_str(json.dumps(m["api_access"], ensure_ascii=False)),
            sql_str(json.dumps(m["lifecycle"], ensure_ascii=False)),
            sql_str(json.dumps(m["sources"], ensure_ascii=False)),
            sql_str(m["checked_at"]), sql_str(m["status"]),
            "now()", "now()", "1", "1", sql_str(str(uuid.uuid4())),
        ]
        lines.append("INSERT INTO standard_model (" + ",".join(cols) + ") VALUES (" + ",".join(vals) + ");")
    # 版本快照：每个模型一条 version_no=1 的不可变快照（结构照既有数据）
    for m in models:
        data = {
            "company": m["company"], "model_type": m["model_type"], "name": m["name"],
            "official_id": m["official_id"],
            "input_modalities": m["input_modalities"], "output_modalities": m["output_modalities"],
            # 空列表必须写成 null：Go 侧对该字段的规范形式是 nil，
            # 写成 [] 会让 reflect.DeepEqual(读出的数据, 规范化数据) 为 false，整行降级。
            "capacity": m["capacity"] or None, "abilities": m["abilities"] or None,
            "price_items": m["price_items"] or None,
            "api_access": m["api_access"] or None, "lifecycle": m["lifecycle"] or None,
            "sources": m["sources"] or None,
            "checked_at": m["checked_at"],
        }
        # 快照里的 model.id 必须等于 standard_model.id（读适配器校验），所以用 SQL 侧的真实 id 构造
        data_json = json.dumps(data, ensure_ascii=False)
        lines.append(
            "INSERT INTO standard_model_version (standard_model_id,version_no,snapshot,source,checked_at,created_at,created_by) "
            # 快照 model 层必须齐这 9 个键（少一个读侧就判 inconsistent data → 详情 500）：
            #   id / revision / version_no / verify_status / maintainer_id / status /
            #   created_at / updated_at / checked_by / data
            "SELECT m.id,1,jsonb_build_object('model', jsonb_build_object("
            "'id', m.id::text, 'revision', 1, 'version_no', 1, 'verify_status', 'UNVERIFIED', "
            "'maintainer_id', '1', 'status', m.status, 'checked_by', '', "
            "'created_at', to_jsonb(m.created_at), 'updated_at', to_jsonb(m.updated_at), "
            "'data', " + sql_str(data_json) + "::jsonb)),'',"
            + sql_str(m["checked_at"]) + ",now(),1 "
            "FROM standard_model m WHERE m.official_id=" + sql_str(m["official_id"])
            + " AND m.name=" + sql_str(m["name"]) + " ORDER BY m.id DESC LIMIT 1;")
    lines.append("COMMIT;")
    return "\n".join(lines) + "\n"


def summary(models, skipped, total_rows):
    out = []
    out.append(f"xlsx 总行数: {total_rows}")
    out.append(f"跳过: {dict(skipped)}")
    out.append(f"导入模型数: {len(models)}")
    out.append(f"价格项总数: {sum(len(m['price_items']) for m in models)}")
    out.append("状态分布: " + str(collections.Counter(m["status"] for m in models)))
    out.append("类型分布: " + str(collections.Counter(m["model_type"] for m in models)))
    out.append("公司 top10: " + str(collections.Counter(m["company"] for m in models).most_common(10)))
    with_price = sum(1 for m in models if m["price_items"])
    out.append(f"有价格项的模型: {with_price} / {len(models)}")
    return "\n".join(out)



# ---- 自检：复刻 supply.ValidatePriceItems / validateModelData 的规则，导入前先自查 ----
STABLE_KEY = re.compile(r"^[a-z][a-z0-9_]*$")
CURRENCY = re.compile(r"^[A-Z]{3}$")
UNSIGNED = re.compile(r"^[0-9]+(?:\.[0-9]+)?$")
KNOWN_TASK = {"TEXT_INPUT", "TEXT_OUTPUT", "CACHE_INPUT", "CACHE_STORAGE", "IMAGE_INPUT",
              "IMAGE_OUTPUT", "IMAGE_GENERATION", "VIDEO_INPUT", "VIDEO_OUTPUT",
              "VIDEO_GENERATION", "AUDIO_INPUT", "AUDIO_OUTPUT", "AUDIO_TRANSCRIPTION",
              "AUDIO_RECOGNITION"}
KNOWN_UNIT = {"TOKEN", "TOKEN_HOUR", "IMAGE", "SECOND", "MINUTE", "REQUEST", "CHARACTER"}
KNOWN_DIM = {"context_tier", "resolution", "duration_seconds", "quality", "cache_type",
             "modality", "region", "deployment", "valid_from", "valid_to", "period", "account_tier"}
KNOWN_SOURCE_KIND = {"OFFICIAL_SITE", "OFFICIAL_DOCS", "OFFICIAL_PRICING"}
KNOWN_ABILITY_STATE = {"SUPPORTED", "UNSUPPORTED", "UNDISCLOSED", "UNVERIFIED"}


def public_url(value):
    if not value:
        return False
    if "@" in value:
        return False
    return value.startswith("http://") or value.startswith("https://")


def self_check(models):
    """返回违规清单：[(模型名, 问题)]"""
    problems = []
    for m in models:
        name = m["name"]
        keys, scopes = set(), {}
        for pi in m["price_items"]:
            key = pi["item_key"]
            if not STABLE_KEY.match(key):
                problems.append((name, f"item_key 不符合 ^[a-z][a-z0-9_]*$: {key!r}"))
            if key in keys:
                problems.append((name, f"item_key 重复: {key!r}"))
            keys.add(key)
            if not pi["label"].strip():
                problems.append((name, f"price_items[{key}].label 为空"))
            if pi["task_type"] not in KNOWN_TASK:
                problems.append((name, f"price_items[{key}].task_type 非法: {pi['task_type']}"))
            if not UNSIGNED.match(pi["amount"]):
                problems.append((name, f"price_items[{key}].amount 非法: {pi['amount']!r}"))
            if not CURRENCY.match(pi["currency"]):
                problems.append((name, f"price_items[{key}].currency 非法: {pi['currency']}"))
            if pi["unit_code"] not in KNOWN_UNIT:
                problems.append((name, f"price_items[{key}].unit_code 非法: {pi['unit_code']}"))
            if not UNSIGNED.match(pi["unit_quantity"]):
                problems.append((name, f"price_items[{key}].unit_quantity 非法: {pi['unit_quantity']!r}"))
            if not pi["condition"].strip():
                problems.append((name, f"price_items[{key}].condition 为空"))
            for dk, dv in (pi.get("dimensions") or {}).items():
                if dk not in KNOWN_DIM:
                    problems.append((name, f"price_items[{key}].dimensions 非法键: {dk!r}"))
                if not str(dv).strip():
                    problems.append((name, f"price_items[{key}].dimensions[{dk}] 值为空"))
            if pi.get("source_url") and not public_url(pi["source_url"]):
                problems.append((name, f"price_items[{key}].source_url 非公网 URL"))
            scope = json.dumps([pi["task_type"], pi["label"].strip(), pi["currency"],
                                pi["unit_code"], pi["unit_quantity"], pi["condition"],
                                pi.get("dimensions") or {}], ensure_ascii=False, sort_keys=True)
            if scope in scopes and scopes[scope] != pi["amount"]:
                problems.append((name, f"同条件不同金额（scope 冲突）: {pi['label']} / {pi['currency']}"))
            scopes[scope] = pi["amount"]
        for fact_list, field in ((m["capacity"], "capacity"), (m["api_access"], "api_access"),
                                 (m["lifecycle"], "lifecycle")):
            for fact in fact_list:
                if not STABLE_KEY.match(fact.get("key", "")):
                    problems.append((name, f"{field}.key 不符合 stable_key: {fact.get('key')!r}"))
                if not str(fact.get("value", "")).strip():
                    problems.append((name, f"{field}.value 为空: {fact.get('key')}"))
        seen_ability = set()
        for ab in m["abilities"]:
            if not STABLE_KEY.match(ab.get("key", "")):
                problems.append((name, f"abilities.key 不符合 stable_key: {ab.get('key')!r}"))
            if ab.get("key") in seen_ability:
                problems.append((name, f"abilities.key 重复: {ab.get('key')}"))
            seen_ability.add(ab.get("key"))
            if ab.get("state") not in KNOWN_ABILITY_STATE:
                problems.append((name, f"abilities.state 非法: {ab.get('state')}"))
        for src in m["sources"]:
            if not str(src.get("label", "")).strip():
                problems.append((name, "sources.label 为空"))
            if not public_url(src.get("url")):
                problems.append((name, f"sources.url 非公网 URL: {src.get('url')!r}"))
            if src.get("source_kind") not in KNOWN_SOURCE_KIND:
                problems.append((name, f"sources.source_kind 非法: {src.get('source_kind')}"))
        for mod in (m["input_modalities"] or []) + (m["output_modalities"] or []):
            if mod not in ("TEXT", "IMAGE", "VIDEO", "AUDIO"):
                problems.append((name, f"模态非法: {mod!r}"))
        if m["checked_at"]:
            if not re.match(r"^\d{4}-\d{2}-\d{2}$", m["checked_at"]):
                problems.append((name, f"checked_at 格式非法: {m['checked_at']}"))
            elif m["checked_at"] > "2026-12-01":
                problems.append((name, f"checked_at 是未来日期: {m['checked_at']}"))
    return problems

def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--xlsx", required=True)
    ap.add_argument("--emit-sql")
    ap.add_argument("--emit-json")
    ap.add_argument("--apply", action="store_true")
    ap.add_argument("--apply-api", action="store_true", help="走应用写接口逐个创建（推荐）")
    ap.add_argument("--apply-update", action="store_true",
                    help="走应用写接口逐个【更新】已存在模型：不删除、不动 resource 引用，"
                         "由系统生成新版本快照，是修复存量快照不合契约的唯一安全路径")
    ap.add_argument("--base-url", default="http://127.0.0.1:8080")
    ap.add_argument("--login-id", default="smoke_admin")
    ap.add_argument("--password", default="1234")
    ap.add_argument("--dsn")
    ap.add_argument("--summary", action="store_true")
    # 2026-12-03：默认**不再按作者跳过**。原来默认跳作者=test，但实测「作者=test」下
    # 混着真模型（indextts、Qwen3-VL-Embedding、Qwen3-Reranker、seedream-5-0-flash、
    # DeepSeek-V3.2/V4-Flash、Qwen3.8-27B 等 8 个），按作者过滤会把它们漏掉。
    # 需要临时排除某些作者时显式传 --skip-author。
    ap.add_argument("--skip-author", default="", help="逗号分隔的作者名，跳过这些行（默认不过滤）")
    ap.add_argument("--include-unlisted", action="store_true", help="连「未上架」的一起导")
    ap.add_argument("--skip-no-price", action="store_true", help="跳过「已下架且无生效价格」的目录条目")
    args = ap.parse_args()

    skip_authors = {x.strip() for x in args.skip_author.split(",") if x.strip()}
    grouped, skipped, total = collect(args.xlsx, skip_authors, args.include_unlisted, args.skip_no_price)
    models = build_models(grouped)

    if args.summary or not (args.emit_sql or args.apply):
        print(summary(models, skipped, total))
        problems = self_check(models)
        print(f"自检违规项: {len(problems)}")
        agg = collections.Counter(re.sub(r"\[.*?\]|'[^']*'|[0-9.]+", "", p[1]).strip() for p in problems)
        for kind, cnt in agg.most_common(12):
            print(f"   {cnt:4d}  {kind}")
        for name, prob in problems[:8]:
            print(f"   例: {name} -> {prob}")
    if args.emit_sql:
        Path(args.emit_sql).write_text(emit_sql(models), encoding="utf-8")
        print(f"SQL 已写出: {args.emit_sql}（{len(models)} 个模型）")
    if args.emit_json:
        payload = [{
            "company": m["company"], "model_type": m["model_type"], "name": m["name"],
            "official_id": m["official_id"],
            "input_modalities": m["input_modalities"], "output_modalities": m["output_modalities"],
            "capacity": m["capacity"], "abilities": m["abilities"],
            "price_items": m["price_items"], "api_access": m["api_access"],
            "lifecycle": m["lifecycle"], "sources": m["sources"],
            "checked_at": m["checked_at"],
        } for m in models]
        Path(args.emit_json).write_text(json.dumps(payload, ensure_ascii=False, indent=1), encoding="utf-8")
        print(f"JSON 已写出: {args.emit_json}（{len(payload)} 个模型）")

    if args.apply_update:
        import urllib.request

        base = args.base_url.rstrip("/")

        def call(method, url, payload=None, token=None, key=None):
            data = None if payload is None else json.dumps(payload, ensure_ascii=False).encode("utf-8")
            req = urllib.request.Request(url, data=data, method=method)
            req.add_header("Content-Type", "application/json")
            if token:
                req.add_header("Authorization", "Bearer " + token)
            if key:
                req.add_header("Idempotency-Key", key)
            try:
                with urllib.request.urlopen(req, timeout=30) as resp:
                    return resp.status, json.loads(resp.read().decode())
            except urllib.error.HTTPError as e:
                return e.code, json.loads(e.read().decode() or "{}")

        status, body = call("POST", base + "/api/internal/auth/login",
                            {"login_id": args.login_id, "password": args.password})
        token = (body.get("data") or {}).get("token")
        if not token:
            print("登录失败", body)
            return 1

        # 分页拉全量（验证过：size=200 可用，total 决定页数）
        existing = {}
        page = 1
        while True:
            status, body = call("GET", f"{base}/api/internal/standard-models?page={page}&size=100", token=token)
            if page == 1:
                print(f"[诊断] GET status={status} body={str(body)[:200]}")
            data = body.get("data") or {}
            batch = data.get("list") or []
            for row in batch:
                oid = (row.get("official_id") or "").strip()
                name = (row.get("name") or "").strip()
                if oid:
                    existing[oid] = row
                if name:
                    existing.setdefault("name:" + name, row)
            total = int(data.get("total") or 0)
            if not batch or page * 100 >= total:
                break
            page += 1
        print(f"[诊断] 库内可匹配条目 {len(existing)}（total={total}）")

        ok = fail = skipped = 0
        reason = "按《平台标准模型目录》重存，修正历史快照"
        for idx, m in enumerate(models, 1):
            row = existing.get(m["official_id"]) or existing.get("name:" + m["name"])
            if not row:
                skipped += 1
                if skipped <= 3:
                    print(f"  [跳过] {m['official_id']} 库里没有")
                continue
            payload = {k: m[k] for k in ("company", "model_type", "name", "official_id",
                                         "input_modalities", "output_modalities", "capacity",
                                         "abilities", "price_items", "api_access", "lifecycle",
                                         "sources", "checked_at")}
            # 列表对降级行返回 revision=0，真实值在快照里（本批导入都是 1）。
            # 0 会被校验拒绝，所以为 0 时回落到 1。
            revision = str(row.get("revision") or "0")
            payload["expected_revision"] = revision if revision not in ("0", "") else "1"
            payload["reason"] = reason
            status, resp = call("PUT", f"{base}/api/internal/standard-models/{row['id']}/manual-completion",
                                payload, token, str(uuid.uuid4()))
            if status == 200:
                ok += 1
            else:
                fail += 1
                if fail <= 5:
                    print(f"  失败 {m['name']}: HTTP {status} {str(resp)[:200]}")
        print(f"更新完成：成功 {ok} / 失败 {fail} / 跳过 {skipped}")
        return 0

    if args.apply_api:
        # 走产品自己的写接口创建：应用会生成正确的 standard_model 行与
        # standard_model_version 快照（含 maintainer_id/status/时间等字段），
        # 自己拼快照容易漏字段导致读侧判 inconsistent data（详情 500）。
        import urllib.request
        base = args.base_url.rstrip("/")
        login_req = urllib.request.Request(
            base + "/api/internal/auth/login",
            data=json.dumps({"login_id": args.login_id, "password": args.password}).encode(),
            headers={"Content-Type": "application/json"})
        token = json.loads(urllib.request.urlopen(login_req).read())["data"]["token"]
        ok = fail = 0
        for idx, m in enumerate(models, 1):
            payload = {
                "company": m["company"], "model_type": m["model_type"], "name": m["name"],
                "official_id": m["official_id"],
                "input_modalities": m["input_modalities"], "output_modalities": m["output_modalities"],
                "capacity": m["capacity"], "abilities": m["abilities"],
                "price_items": m["price_items"], "api_access": m["api_access"],
                "lifecycle": m["lifecycle"], "sources": m["sources"],
                "checked_at": m["checked_at"],
                "reason": "导入 2026-12-01 平台标准模型目录与各档售价",
            }
            req = urllib.request.Request(
                # 用「手动补全」端点：它接受不完整/未核验的资料，适合批量导入；
                # /standard-models 走 create，对资料完整性要求更高（2026-12-04）。
                base + "/api/internal/standard-models/manual-completion",
                data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
                headers={"Content-Type": "application/json", "Authorization": "Bearer " + token,
                         "Idempotency-Key": str(uuid.uuid4())})
            try:
                urllib.request.urlopen(req)
                ok += 1
            except urllib.error.HTTPError as e:
                fail += 1
                if fail <= 5:
                    print(f"  失败 {m['name']}: HTTP {e.code} {e.read().decode()[:160]}")
        print(f"接口导入完成：成功 {ok} / 失败 {fail}")
        return

    if args.apply:
        import psycopg
        sql = emit_sql(models)
        with psycopg.connect(args.dsn) as conn:
            with conn.cursor() as cur:
                cur.execute(sql)
        print(f"已导入 {len(models)} 个模型")


if __name__ == "__main__":
    main()
