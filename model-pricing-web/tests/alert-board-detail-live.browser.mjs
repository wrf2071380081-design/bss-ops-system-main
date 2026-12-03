import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { mkdir, writeFile } from 'node:fs/promises';
import { resolve, join } from 'node:path';

const output = resolve('../.deploy-tmp/detail-clean-' + Date.now());
await mkdir(output);
const { chromium } = createRequire('D:/CodingSoftware/NodeEnvs/codex-node/package.json')('playwright');
const browser = await chromium.launch({ channel: 'msedge', headless: true });
const page = await browser.newPage({ viewport: { width: 1600, height: 1000 } });
page.setDefaultTimeout(20000);
let token;
try {
  await page.goto('http://localhost:5173/#/internal/alert-board');
  await page.locator('#login-account').fill('smoke_admin');
  await page.locator('#login-password').fill('Test@1234');
  await page.getByRole('button', { name: '登录', exact: true }).click();
  await page.getByRole('button', { name: '看板工具', exact: true }).waitFor();
  token = await page.evaluate(() => document.querySelector('#app').__vue_app__.config.globalProperties.$pinia._s.get('session').token);
  const first = page.locator('.channel-group').first();
  await first.getByRole('button', { name: '查看详情', exact: true }).click();
  const drawer = page.locator('.board-detail-drawer');
  await drawer.getByRole('heading', { name: '告警概览', exact: true }).waitFor();
  assert.equal(await drawer.getByRole('heading', { name: '负责人及客户归属', exact: true }).count(), 0);
  assert.equal(await drawer.getByRole('region', { name: '变更负责人', exact: true }).count(), 0);
  assert.equal(await drawer.getByRole('button', { name: '保存负责人', exact: true }).count(), 0);
  await drawer.getByRole('heading', { name: '归组依据（七字段完全一致）', exact: true }).waitFor();
  await drawer.getByRole('heading', { name: '处置闭环时间线', exact: true }).waitFor();
  await page.screenshot({ path: join(output, 'detail-clean.png'), fullPage: true, animations: 'disabled' });
  await drawer.getByRole('button', { name: '关闭告警详情', exact: true }).click();
  await page.getByRole('button', { name: '看板工具', exact: true }).click();
  await page.getByRole('button', { name: '用户运营归属', exact: true }).click();
  await page.getByRole('region', { name: '用户运营归属', exact: true }).getByRole('button', { name: '新增归属', exact: true }).waitFor();
  await writeFile(join(output, 'result.json'), JSON.stringify({ passed: true, existing_data_read_only: true, owner_sections_hidden: true, top_binding_entry_preserved: true }, null, 2));
  console.log('PASS actual Docker detail: hidden ownership/reassignment sections, overview/timeline preserved, top ownership entry available; no alert data changed');
} catch (error) {
  await page.screenshot({ path: join(output, 'failure.png'), fullPage: true, animations: 'disabled' }).catch(() => {});
  throw error;
} finally {
  if (token) await page.request.post('http://localhost:5173/api/internal/auth/logout', { headers: { Authorization: `Bearer ${token}` } }).catch(() => {});
  await browser.close();
}
