<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import { ElMessage } from 'element-plus';
import { alertBoardApi, type BindingPreview, type OwnerBinding } from '../../../api/alertBoard';
import type { AlertPage, BoardAlert } from '../../../domain/alertBoard';

const props = defineProps<{ row?: BoardAlert }>();
const emit = defineEmits<{ changed: [row: BoardAlert] }>();
const owners = ref<{ staff_id: string; name: string }[]>([]);
const customers = ref<{ customer_profile_id: string; name: string }[]>([]);
const importPreview = ref<BindingPreview>();
const upload = ref<HTMLInputElement>();
const rows = ref<AlertPage<OwnerBinding>>();
const form = reactive({ platform_id: '', external_user_id: '', username: '', ops_staff_id: '', customer_profile_id: '', reason: '' });
const identityType = ref('username');
const usernameOf = (row: { username?: string | null; external_user_id?: string }) => row.username || (row.external_user_id?.startsWith('username:') ? row.external_user_id.slice(9) : '');
const identityLabel = (row: { username?: string | null; external_user_id?: string }) => usernameOf(row) || row.external_user_id || '';
function identityParams() {
  const value = (identityType.value === 'username' ? form.username : form.external_user_id).trim();
  return value ? identityType.value === 'username' ? { username: value } : { external_user_id: value } : {};
}
const revision = ref(0);
const editing = ref(false);
const busy = ref(false);
const error = ref('');
const cursors = ref(['']);
let disposed = false;
const message = (cause: unknown) => cause instanceof Error ? cause.message : '操作失败，请重试';
async function load() {
  error.value = '';
  rows.value = undefined;
  try {
    const result = await alertBoardApi.bindings({ platform_id: form.platform_id.trim(), ...identityParams(), cursor: cursors.value.at(-1) || '', size: 20 });
    if (!disposed) rows.value = result;
  } catch (cause) { if (!disposed) error.value = message(cause); }
}
function search() { cursors.value = ['']; void load(); }
function page(next: boolean) { if (next && rows.value?.next_cursor) cursors.value.push(rows.value.next_cursor); else if (!next && cursors.value.length > 1) cursors.value.pop(); void load(); }
function edit(row: OwnerBinding) {
  Object.assign(form, row, { customer_profile_id: row.customer_profile_id || '' });
  form.username = usernameOf(row);
  identityType.value = form.username ? 'username' : 'uid';
  if (form.username) form.external_user_id = '';
  revision.value = row.revision;
  editing.value = true;
}
function reset() { editing.value = false; revision.value = 0; identityType.value = 'username'; Object.assign(form, { platform_id: '', external_user_id: '', username: '', ops_staff_id: '', customer_profile_id: '', reason: '' }); }
async function save() {
  if (busy.value) return;
  busy.value = true; error.value = '';
  try {
    if (props.row) {
      const result = await alertBoardApi.reassign(props.row, form.ops_staff_id, form.reason.trim());
      if (!disposed) emit('changed', result);
    } else {
      if (!Object.keys(identityParams()).length) throw new Error('请填写平台用户名或旧平台 UID');
      await alertBoardApi.saveBinding({ platform_id: form.platform_id.trim(), ...identityParams(), ops_staff_id: form.ops_staff_id, customer_profile_id: form.customer_profile_id.trim() || null, expected_revision: revision.value });
      if (!disposed) { reset(); search(); }
    }
    if (!disposed) ElMessage.success('已保存');
  } catch (cause) { if (!disposed) error.value = message(cause); }
  finally { if (!disposed) busy.value = false; }
}
async function workbook(exporting: boolean) {
  if (busy.value) return;
  busy.value = true; error.value = '';
  try {
    const data = await alertBoardApi.bindingWorkbook(exporting, { platform_id: form.platform_id.trim(), ...identityParams() });
    if (disposed) return;
    const url = URL.createObjectURL(data);
    const link = document.createElement('a');
    link.href = url; link.download = exporting ? '用户运营归属.xlsx' : '用户运营归属模板.xlsx';
    link.click();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  } catch (cause) { if (!disposed) error.value = message(cause); }
  finally { if (!disposed) busy.value = false; }
}
async function previewFile(event: Event) {
  const input = event.target as HTMLInputElement;
  const file = input.files?.[0];
  input.value = '';
  if (!file || busy.value) return;
  importPreview.value = undefined; error.value = '';
  if (!file.name.toLowerCase().endsWith('.xlsx') || file.size > 5 * 1024 * 1024) { error.value = '请选择不超过5MB的.xlsx文件'; return; }
  busy.value = true;
  try { const result = await alertBoardApi.previewBindings(file); if (!disposed) importPreview.value = result; }
  catch (cause) { if (!disposed) error.value = message(cause); }
  finally { if (!disposed) busy.value = false; }
}
async function confirmImport() {
  if (busy.value || !importPreview.value || importPreview.value.error_count) return;
  busy.value = true; error.value = '';
  try {
    const result = await alertBoardApi.confirmBindings(importPreview.value.rows);
    if (disposed) return;
    importPreview.value = result;
    if (result.applied) { ElMessage.success(`已保存：新增 ${result.create_count} 条，更新 ${result.update_count} 条`); reset(); search(); }
  } catch (cause) { if (!disposed) error.value = message(cause); }
  finally { if (!disposed) busy.value = false; }
}
onMounted(async () => {
  try { const result = await alertBoardApi.owners(); if (!disposed) { owners.value = result.list; customers.value = result.customers || []; } }
  catch (cause) { if (!disposed) error.value = message(cause); return; }
  if (!props.row && !disposed) void load();
});
onBeforeUnmount(() => { disposed = true; });
</script>

<template>
  <section class="owner-panel" :aria-label="row ? '变更负责人' : '用户运营归属'">
    <h3>{{ row ? '变更负责人' : '用户运营归属' }}</h3>
    <p v-if="!row">推荐按平台用户名维护（区分大小写），兼容旧平台 UID，两种标识分别匹配，不会自动互认。平台、用户标识、运营必填，BSS 客户可后补。全部受影响用户对应同一在用运营时自动分派，否则待分派。不会覆盖已有负责人；未分派告警在后续有效窗口到达时可重新匹配。</p>
    <form @submit.prevent="save">
      <template v-if="!row">
        <label>平台标识<input v-model="form.platform_id" required :disabled="editing || busy" /></label>
        <label>标识类型<select v-model="identityType" aria-label="标识类型" :disabled="editing || busy"><option value="username">平台用户名</option><option value="uid">旧平台 UID</option></select></label>
        <label v-if="identityType === 'username'">平台用户名<input v-model="form.username" required :disabled="editing || busy" /></label>
        <label v-else>平台 UID<input v-model="form.external_user_id" required :disabled="editing || busy" /></label>
        <label>BSS 客户（可选）<el-select v-model="form.customer_profile_id" aria-label="BSS 客户（可选）" filterable clearable :disabled="busy" style="width:240px"><el-option v-for="customer in customers" :key="customer.customer_profile_id" :value="customer.customer_profile_id" :label="`${customer.name}（${customer.customer_profile_id}）`" /></el-select></label>
      </template>
      <label>运营负责人<select v-model="form.ops_staff_id" aria-label="运营负责人" required :disabled="busy"><option value="">请选择在用员工</option><option v-for="owner in owners" :key="owner.staff_id" :value="owner.staff_id">{{ owner.name }}（{{ owner.staff_id }}）</option></select></label>
      <label v-if="row">变更原因<input v-model="form.reason" required :disabled="busy" /></label>
      <button type="submit" :disabled="busy || !owners.length">{{ busy ? '保存中…' : row ? '保存负责人' : editing ? '保存修改' : '新增归属' }}</button>
      <button v-if="!row" type="button" :disabled="busy" @click="search">查询归属</button>
      <button v-if="!row" type="button" :disabled="busy" @click="reset(); search()">重置</button>
    </form>
    <p v-if="error" role="alert">{{ error }}</p>
    <template v-if="!row">
      <div class="excel-tools"><button :disabled="busy" @click="workbook(false)">下载 Excel 模板</button><button :disabled="busy" @click="workbook(true)">导出现有归属</button><button :disabled="busy" @click="upload?.click()">导入 Excel</button><input ref="upload" type="file" accept=".xlsx" aria-label="选择归属 Excel" hidden @change="previewFile" /><span>先预览校验，再确认保存。修改请先导出，保留版本号。</span></div>
      <section v-if="importPreview" class="import-preview" aria-label="Excel 导入预览">
        <h4>{{ importPreview.applied ? '导入完成' : '导入预览（尚未保存）' }}</h4>
        <p>共 {{ importPreview.total }} 条：新增 {{ importPreview.create_count }} 条，更新 {{ importPreview.update_count }} 条，无变化 {{ importPreview.unchanged_count }} 条，错误 {{ importPreview.error_count }} 条。</p>
        <p v-if="importPreview.error_count" role="alert">存在错误，未保存任何记录。请修正 Excel 后重新导入。</p>
        <div class="owner-table preview-table"><table><thead><tr><th>Excel 行</th><th>平台 / 用户名或旧 UID</th><th>运营</th><th>BSS 客户</th><th>校验结果</th></tr></thead><tbody><tr v-for="item in importPreview.rows" :key="item.row_no"><td>{{ item.row_no }}</td><td>{{ item.platform_id }} / {{ identityLabel(item) }}（{{ usernameOf(item) ? '用户名' : '旧 UID' }}）</td><td>{{ item.owner_name }}（{{ item.ops_staff_id }}）</td><td>{{ item.customer_name || '未关联' }}</td><td :class="{invalid:item.errors.length}">{{ item.errors.length ? item.errors.join('；') : item.action === 'CREATE' ? '新增' : item.action === 'UPDATE' ? '更新' : '无变化' }}</td></tr></tbody></table></div>
        <div class="excel-tools"><button v-if="!importPreview.applied" :disabled="busy || importPreview.error_count > 0 || !importPreview.total" @click="confirmImport">确认导入</button><button :disabled="busy" @click="importPreview = undefined">关闭预览</button></div>
      </section>
    </template>
    <template v-if="!row && rows">
      <div class="owner-table"><table><thead><tr><th>平台</th><th>用户名或旧 UID</th><th>运营</th><th>BSS 客户</th><th>操作</th></tr></thead><tbody><tr v-for="binding in rows.items" :key="binding.id"><td>{{ binding.platform_id }}</td><td>{{ identityLabel(binding) }}（{{ usernameOf(binding) ? '用户名' : '旧 UID' }}）</td><td>{{ binding.owner_name }}</td><td>{{ binding.customer_name ? `${binding.customer_name}（${binding.customer_profile_id}）` : binding.customer_profile_id || '未关联' }}</td><td><button :disabled="busy" @click="edit(binding)">编辑</button></td></tr></tbody></table></div>
      <p v-if="!rows.items.length">暂无归属记录</p>
      <div class="owner-pages">共 {{ rows.total }} 条 <button :disabled="busy || cursors.length === 1" @click="page(false)">上一页</button><button :disabled="busy || !rows.next_cursor" @click="page(true)">下一页</button></div>
    </template>
  </section>
</template>

<style scoped>
.excel-tools{display:flex;align-items:center;flex-wrap:wrap;gap:8px;margin-top:14px}.excel-tools span{color:#667085}.import-preview{background:#f8fafc;border:1px solid #e7ecf2;border-radius:8px;padding:12px;margin-top:12px}.preview-table{max-height:300px}.invalid{color:#b42318}h4{margin:0 0 8px}
.owner-panel{padding:16px;border:1px solid var(--app-border,#e7ecf2);border-radius:8px;margin:12px 0;background:var(--app-surface,#fff);font-size:12px}h3{font-size:14px;margin:0 0 8px}p{color:var(--app-text-muted,#64748b)}form{display:flex;flex-wrap:wrap;gap:10px;align-items:end}label{display:flex;flex-direction:column;gap:4px}input,select,button{font:inherit;padding:7px;border:1px solid var(--app-border,#e7ecf2);border-radius:5px;background:var(--app-surface,#fff);color:inherit}button{cursor:pointer}button:disabled{opacity:.5;cursor:default}.owner-table{overflow:auto}table{width:100%;text-align:left;border-collapse:collapse;margin-top:12px}td,th{padding:8px;border-bottom:1px solid var(--app-border,#e7ecf2)}.owner-pages{display:flex;gap:8px;align-items:center;justify-content:end;margin-top:10px}[role=alert]{color:#b42318}
</style>
