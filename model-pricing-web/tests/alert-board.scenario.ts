import test from 'node:test';
import assert from 'node:assert/strict';
import { alertDuration, isChannelClosed, recoveryName, type BoardAlert } from '../src/domain/alertBoard';
import { createAlertBoardPreview } from '../src/mocks/alertBoardPreview';

test('渠道闭环必须同时满足处理完和系统确认恢复', () => {
  for (const status of ['OPEN','HANDLING','RESOLVED'] as const) {
    for (const recovery_status of [undefined,null,'UNKNOWN','UNRECOVERED','RECOVERED'] as const) {
      const row = {status,recovery_status} as BoardAlert;
      assert.equal(isChannelClosed(row),status === 'RESOLVED' && recovery_status === 'RECOVERED');
      assert.equal(recoveryName(row),recovery_status === 'RECOVERED' ? '已恢复' : recovery_status === 'UNRECOVERED' ? '未恢复' : recovery_status === 'UNKNOWN' ? '待确认' : '待接入');
    }
  }
});

test('V2 示例处理完未恢复保留积压，处理中不满足短信条件，闭环才清零', async () => {
  const preview = createAlertBoardPreview();
  const initial = await preview.detail('AL-2501');
  assert.equal(initial.pending_count,3);
  assert.equal(initial.sms_eligible,true);
  const handling = await preview.action(initial,'ACCEPT','测试员工');
  assert.equal(handling.pending_count,3);
  assert.equal(handling.sms_eligible,false);
  const waiting = await preview.action(handling,'RESOLVE','测试员工');
  assert.equal(waiting.pending_count,3);
  assert.equal(waiting.sms_eligible,false);
  assert.equal(isChannelClosed(waiting),false);
  const closed = await preview.recover(waiting.id);
  assert.equal(closed.pending_count,0);
  assert.equal(isChannelClosed(closed),true);
});

test('分组持续时间按原型实时计算且不产生负数或无效时间', () => {
  const row = {first_triggered_at:'2026-12-01T00:00:00Z'} as BoardAlert;
  assert.equal(alertDuration(row,Date.parse('2026-12-02T01:02:03Z')),'1 天 1 小时 2 分 3 秒');
  assert.equal(alertDuration(row,Date.parse('2026-11-30T23:00:00Z')),'0 分 0 秒');
  assert.equal(alertDuration({...row,first_triggered_at:'invalid'}),'—');
});
