import assert from "node:assert/strict";
import test from "node:test";
import { normalizeF12Contract, normalizeF12Credits } from "../src/api/f12SupplierRecords.contract.ts";

// v2 任务 02 / 02b：授信的身份是「方向 + 币种 + 平台」。
// 同主体国内 + 海外两份授信是合法并存；只按 direction:currency 分组的旧实现
// 会把它判成「当前授信维度重复」并让整个授信面板直接报错。

function creditRecord(platform: string) {
  return {
    id: "901", subject_type: "SUPPLIER", subject_id: "10", direction: "SUPPLIER_TO_US",
    amount: "100.00", currency: "CNY", version: 1, effective_at: null, created_at: "2026-11-30T00:00:00Z",
    ...(platform ? { platform } : {}),
    document_name: "授信协议", document_no: "S-10", file_id: "f12:v1:abc",
  };
}

function creditPage(current: unknown[], list: unknown[] = current.map(item => (item as { record?: unknown }).record ?? item)) {
  return { list, total: list.length, page: 1, size: 10, current_credit: current };
}

test("同主体国内 + 海外两份授信不会被判成维度重复", () => {
  const cn = creditRecord("CN"), overseas = creditRecord("OVERSEAS");
  const result = normalizeF12Credits(creditPage([
    { direction: "SUPPLIER_TO_US", currency: "CNY", platform: "CN", status: "AVAILABLE", latest_version: 1, record: cn },
    { direction: "SUPPLIER_TO_US", currency: "CNY", platform: "OVERSEAS", status: "AVAILABLE", latest_version: 1, record: overseas },
  ]), 1, 10, "SUPPLIER", "10");
  assert.equal(result.current.length, 2);
  assert.deepEqual(result.current.map(row => row.platform).sort(), ["CN", "OVERSEAS"]);
  // 上报的是「大多数」，不是「同一个维度两份」
  assert.equal(result.current[0]!.record!.platform, result.current[0]!.platform);
});

test("同一平台重复出现仍然要报错", () => {
  const cn = creditRecord("CN");
  assert.throws(() => normalizeF12Credits(creditPage([
    { direction: "SUPPLIER_TO_US", currency: "CNY", platform: "CN", status: "AVAILABLE", latest_version: 1, record: cn },
    { direction: "SUPPLIER_TO_US", currency: "CNY", platform: "CN", status: "AVAILABLE", latest_version: 1, record: cn },
  ]), 1, 10, "SUPPLIER", "10"), /维度重复/);
});

test("历史授信没有 platform 时按「未登记」处理，不报错", () => {
  const legacy = creditRecord("");
  const result = normalizeF12Credits(creditPage([
    { direction: "SUPPLIER_TO_US", currency: "CNY", status: "AVAILABLE", latest_version: 1, record: legacy },
  ]), 1, 10, "SUPPLIER", "10");
  assert.equal(result.current.length, 1);
  assert.equal(result.current[0]!.platform, undefined);
});

test("合同适用平台可读可缺省，缺省时不生成该键", () => {
  const base = {
    id: "801", contract_key: "800", subject_type: "SUPPLIER", subject_id: "10", status: "PROCESSING",
    version: 1, has_attachment: true, document_name: "合同", document_no: "S-10", file_id: "f12:v1:abc",
    reason: "登记", created_by: "7", signed_at: null, created_at: "2026-11-30T00:00:00Z", updated_at: "2026-11-30T00:00:00Z",
  };
  assert.deepEqual(normalizeF12Contract({ ...base, applies_to_platforms: ["OVERSEAS", "CN"] }, "SUPPLIER", "10").applies_to_platforms, ["OVERSEAS", "CN"]);
  assert.equal("applies_to_platforms" in normalizeF12Contract(base, "SUPPLIER", "10"), false);
  assert.throws(() => normalizeF12Contract({ ...base, applies_to_platforms: ["MARS"] }, "SUPPLIER", "10"), /适用平台/);
});
