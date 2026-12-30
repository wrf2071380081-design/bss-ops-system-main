import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseResourceWorkflow, buildApprovedPrice } from '../src/api/resourceWorkflow.contract.ts';

test("prepared access lines accept protocols using the default path", () => {
  const line = {
    id: "46", name: "接入信息 1", supplier_model_id: "vendor-model",
    base_url: "https://vendor.example", internal_connectivity_passed: true, has_stress_report: false,
  };
  const workflow = { can_bind: true, can_admit: true, approved_prices: [] };
  const protocols = [{ id: "openai-chat" }, { id: "anthropic-messages", path: "/v1/messages" }];
  assert.deepEqual(parseResourceWorkflow({
    ...workflow, prepared_access_line: { ...line, protocols },
  }).prepared_access_line?.protocols, [
    { id: "openai-chat", path: "" }, { id: "anthropic-messages", path: "/v1/messages" },
  ]);
  assert.throws(() => parseResourceWorkflow({
    ...workflow, prepared_access_line: { ...line, protocols: [{ id: "openai-chat", path: 123 }] },
  }), /线路信息格式不正确/);
});
test('workflow actions use real provider capabilities; price is selected from approved sources',()=>{
 assert.equal(parseResourceWorkflow({can_bind:true,can_admit:false,can_refresh_tests:true,approved_prices:[]}).can_refresh_tests,true);
 const actions=parseResourceWorkflow({can_bind:false,can_admit:true,approved_prices:[{source_row_id:'71',source_revision:'3',coefficient:'0.5000'}]});
 assert.equal(actions.can_bind,false);
 const body=buildApprovedPrice('2',actions.approved_prices[0]!,true,' external receipt ',' assigned application ');
 assert.equal(body.source_revision,'3');assert.equal(body.coefficient,'0.5000');assert.equal(body.completion_note,'external receipt');
 assert.throws(()=>buildApprovedPrice('2',actions.approved_prices[0]!,false,'receipt','reason'));
 assert.throws(()=>parseResourceWorkflow({can_bind:'true',can_admit:true,approved_prices:[]}));
 assert.throws(()=>parseResourceWorkflow({can_bind:true,can_admit:true,approved_prices:[{source_row_id:'71',source_revision:3,coefficient:'0.5'}]}));
});
