import { test } from "node:test";
import assert from "node:assert/strict";
import { priceApplicationIssue, priceBatchIssue, stateApplicationIssue } from "../src/domain/supplierAppliedApplication.ts";

/**
 * 改价 / 上下架申请的前端前置校验（§92 / §94）。
 * 后端 buildAppliedRows 是真相；这里保证"别让人点出一个必然 400 的表单"。
 */
const validCoef = (value: string) => /^\d+(?:\.\d+)?$/.test(value) && Number(value) > 0 && Number(value) <= 1;

test("改价：同节点 + 每行系数合法才通过", () => {
  const rows = [
    { resource_id: "1", region: "CN", model_name: "A", new_coefficient: "0.68" },
    { resource_id: "2", region: "CN", model_name: "B", new_coefficient: "0.7" },
  ];
  assert.equal(priceApplicationIssue(rows, validCoef), "");
});

test("改价：跨节点拦住（后端也校验，双保险）", () => {
  const rows = [
    { resource_id: "1", region: "CN", model_name: "A", new_coefficient: "0.68" },
    { resource_id: "2", region: "OVERSEAS", model_name: "B", new_coefficient: "0.7" },
  ];
  assert.match(priceApplicationIssue(rows, validCoef), /同一部署节点/);
});

test("改价：缺系数 / 系数越界都要拦", () => {
  assert.match(priceApplicationIssue([{ resource_id: "1", region: "CN", model_name: "A", new_coefficient: " " }], validCoef), /请填写/);
  assert.match(priceApplicationIssue([{ resource_id: "1", region: "CN", model_name: "A", new_coefficient: "1.5" }], validCoef), /不超过 1/);
  assert.match(priceApplicationIssue([], validCoef), /没有可改价的资源/);
});

test("批量改价：没勾选 / 跨节点", () => {
  assert.match(priceBatchIssue([]), /请先勾选/);
  assert.match(priceBatchIssue([{ region: "CN" }, { region: "OVERSEAS" }]), /同一部署节点/);
  assert.equal(priceBatchIssue([{ region: "CN" }, { region: "CN" }]), "");
});

test("上下架：同状态通过", () => {
  assert.equal(stateApplicationIssue("OFFLINE", [{ state: "ADMITTED" }, { state: "ADMITTED" }]), "");
  assert.equal(stateApplicationIssue("ONLINE", [{ state: "OFFLINE" }]), "");
});

test("上下架：混状态拦住（一个已接入一个已下架）", () => {
  const mixed = [{ state: "ADMITTED" }, { state: "OFFLINE" }];
  assert.match(stateApplicationIssue("OFFLINE", mixed), /只能对「已接入」的资源一起申请下架/);
  assert.match(stateApplicationIssue("ONLINE", mixed), /只能对「已下架」的资源一起申请上架/);
});

test("上下架：空选择与未准入状态", () => {
  assert.match(stateApplicationIssue("OFFLINE", []), /请先勾选/);
  assert.match(stateApplicationIssue("OFFLINE", [{ state: "PENDING_ACCESS" }]), /只能对「已接入」/);
});
