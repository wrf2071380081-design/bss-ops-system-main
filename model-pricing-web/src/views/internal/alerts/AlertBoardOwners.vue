<script setup lang="ts">
import { onBeforeUnmount, onMounted, reactive, ref } from 'vue';
import { ElMessage, ElMessageBox } from 'element-plus';
import { alertBoardApi, type BindingPreview, type OwnerBinding } from '../../../api/alertBoard';
import type { AlertPage, BoardAlert } from '../../../domain/alertBoard';

const props = defineProps<{ row?: BoardAlert }>();
const emit = defineEmits<{ changed: [row: BoardAlert] }>();
const owners = ref<{ staff_id: string; name: string }[]>([]);
const platforms = ref<{ platform_id: string; platform_name: string }[]>([]);
const importPreview = ref<BindingPreview>();
const upload = ref<HTMLInputElement>();
const rows = ref<AlertPage<OwnerBinding>>();
const blankForm = () => ({ customer_name: '', username: '', platform_id: '', ops_staff_id: '', owner_phone: '', wecom_account: '', customer_tag: '', remark: '', reason: '' });
const form = reactive(blankForm());
const filters = reactive({ customer_name: '', username: '', platform_id: '', ops_staff_id: '', customer_tag: '', q: '' });
const usernameOf = (row: { username?: string | null; external_user_id?: string | null }) => row.username || (row.external_user_id?.startsWith('username:') ? row.external_user_id.slice(9) : '');
const identityLabel = (row: { username?: string | null; external_user_id?: string | null }) => usernameOf(row) || row.external_user_id || '';
const editing = ref<OwnerBinding>();
const editorOpen = ref(false);
const formError = ref('');
const filterParams = () => Object.fromEntries(Object.entries(filters).map(([key, value]) => [key, value.trim()]).filter(([, value]) => value !== ''));
const platformLabel = (id?: string) => platforms.value.find(platform => platform.platform_id === id)?.platform_name || id;
const busy = ref(false);
const error = ref('');
const cursors = ref(['']);
let disposed = false;
const message = (cause: unknown) => cause instanceof Error ? cause.message : '操作失败，请重试';
async function load() {
  error.value = '';
  rows.value = undefined;
  try {
    const result = await alertBoardApi.bindings({ ...filterParams(), cursor: cursors.value.at(-1) || '', size: 20 });
    if (!disposed) rows.value = result;
  } catch (cause) { if (!disposed) error.value = message(cause); }
}
function search() { cursors.value = ['']; void load(); }
function page(next: boolean) { if (next && rows.value?.next_cursor) cursors.value.push(rows.value.next_cursor); else if (!next && cursors.value.length > 1) cursors.value.pop(); void load(); }
function edit(row: OwnerBinding) {
  Object.assign(form, blankForm(), { platform_id: row.platform_id || '', username: usernameOf(row), ops_staff_id: row.ops_staff_id || '', owner_phone: row.owner_phone || '', wecom_account: row.wecom_account || '', customer_name: row.customer_name || '', customer_tag: row.customer_tag || '', remark: row.remark || '' });
  editing.value = row;
  formError.value = '';
  editorOpen.value = true;
}
function reset() { editing.value = undefined; formError.value = ''; Object.assign(form, blankForm()); }
function createBinding() { reset(); editorOpen.value = true; }
async function save() {
  if (busy.value) return;
  busy.value = true; formError.value = '';
  try {
    if (props.row) {
      const result = await alertBoardApi.reassign(props.row, form.ops_staff_id, form.reason.trim());
      if (!disposed) emit('changed', result);
    } else {
      const username = form.username.trim();
      const legacyUID = editing.value && !usernameOf(editing.value) ? editing.value.external_user_id : '';
      await alertBoardApi.saveBinding({
        platform_id: form.platform_id.trim(), ...(legacyUID && !username ? { external_user_id: legacyUID } : { username }),
        ops_staff_id: form.ops_staff_id, owner_phone: form.owner_phone.trim(), wecom_account: form.wecom_account.trim(), customer_name: form.customer_name.trim(), customer_tag: form.customer_tag.trim(), remark: form.remark.trim(),
        ...(editing.value ? { id: editing.value.id, expected_revision: editing.value.revision, ownership_customer_id: editing.value.ownership_customer_id } : {}),
      });
      if (!disposed) { editorOpen.value = false; search(); }
    }
    if (!disposed) ElMessage.success('已保存');
  } catch (cause) { if (!disposed) formError.value = message(cause); }
  finally { if (!disposed) busy.value = false; }
}
async function remove(binding: OwnerBinding) {
  if (busy.value) return;
  try { await ElMessageBox.confirm('仅删除此条归属映射，不删除客户、员工或告警。', '删除归属', { confirmButtonText: '确认删除', cancelButtonText: '取消', type: 'warning' }); }
  catch { return; }
  if (disposed || busy.value) return;
  busy.value = true; error.value = '';
  try {
    await alertBoardApi.deleteBinding(binding.id);
    if (!disposed) { if (editing.value?.id === binding.id) reset(); search(); ElMessage.success('已删除归属映射'); }
  } catch (cause) { if (!disposed) error.value = message(cause); }
  finally { if (!disposed) busy.value = false; }
}
async function workbook(exporting: boolean) {
  if (busy.value) return;
  busy.value = true; error.value = '';
  try {
    const data = await alertBoardApi.bindingWorkbook(exporting, filterParams());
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
  try { const result = await alertBoardApi.owners(); if (!disposed) { owners.value = result.list || []; platforms.value = result.platforms || []; } }
  catch (cause) { if (!disposed) error.value = message(cause); }
  if (!props.row && !disposed) void load();
});
onBeforeUnmount(() => { disposed = true; });
</script>

<template>
  <section class="owner-panel" :aria-label="row ? '变更负责人' : '用户运营归属'">
    <div class="owner-heading">
      <div><h3>{{ row ? '变更负责人' : '用户运营归属' }}</h3><p v-if="!row">按归属平台和用户名称匹配客户，再继承该客户的全部责任人；客户级归属和联系方式在同一客户的所有账号间共享。</p></div>
      <button v-if="!row" class="primary-button" :disabled="busy" @click="createBinding">新增归属</button>
    </div>
    <div v-if="!row" class="filter-heading"><h4>筛选条件</h4><span>仅查询下方记录，不会新增或修改归属</span></div>
    <form v-if="!row" class="owner-filters" aria-label="归属筛选" @submit.prevent="search">
      <label>用户名称<input v-model="filters.username" :disabled="busy" /></label>
      <label>客户名称<input v-model="filters.customer_name" :disabled="busy" /></label>
      <label>归属平台<el-select v-model="filters.platform_id" aria-label="归属平台" filterable allow-create default-first-option clearable :disabled="busy" style="width:100%"><el-option v-for="platform in platforms" :key="platform.platform_id" :value="platform.platform_id" :label="platform.platform_name || platform.platform_id" /></el-select></label>
      <label>责任人<select v-model="filters.ops_staff_id" aria-label="责任人" :disabled="busy"><option value="">全部员工</option><option v-for="owner in owners" :key="owner.staff_id" :value="owner.staff_id">{{ owner.name }}</option></select></label>
      <label>客户标签<input v-model="filters.customer_tag" :disabled="busy" /></label>
      <label>关键词<input v-model="filters.q" :disabled="busy" /></label>
      <div class="filter-actions"><button type="button" :disabled="busy" @click="Object.assign(filters, { customer_name: '', username: '', platform_id: '', ops_staff_id: '', customer_tag: '', q: '' }); search()">重置筛选</button><button type="submit" class="query-button" :disabled="busy">查询归属</button></div>
    </form>
    <form v-if="row" class="owner-inline-editor" aria-label="归属编辑" @submit.prevent="save">
      <label>责任人<select v-model="form.ops_staff_id" aria-label="责任人" required :disabled="busy"><option value="">请选择员工</option><option v-for="owner in owners" :key="owner.staff_id" :value="owner.staff_id">{{ owner.name }}</option></select></label>
      <label>变更原因<input v-model="form.reason" required :disabled="busy" /></label>
      <button type="submit" :disabled="busy">{{ busy ? '保存中…' : '保存负责人' }}</button>
      <p v-if="formError" role="alert">{{ formError }}</p>
    </form>
    <p v-if="error" role="alert">{{ error }}</p>
    <template v-if="!row">
      <div class="records-toolbar"><h4>归属记录 <span v-if="rows">{{ rows.total }} 条</span></h4><div class="excel-tools"><button :disabled="busy" @click="workbook(false)">下载 Excel 模板</button><button :disabled="busy" @click="workbook(true)">导出现有归属</button><button :disabled="busy" @click="upload?.click()">导入 Excel</button><input ref="upload" type="file" accept=".xlsx" aria-label="选择归属 Excel" hidden @change="previewFile" /></div></div>
      <p class="import-hint">批量维护可使用 Excel。导入需先预览确认，不会删除文件外的已有归属。</p>
      <section v-if="importPreview" class="import-preview" aria-label="Excel 导入预览">
        <h4>{{ importPreview.applied ? '导入完成' : '导入预览（尚未保存）' }}</h4>
        <p>共 {{ importPreview.total }} 条：新增 {{ importPreview.create_count }} 条，更新 {{ importPreview.update_count }} 条，无变化 {{ importPreview.unchanged_count }} 条，错误 {{ importPreview.error_count }} 条。</p>
        <p v-if="importPreview.error_count" role="alert">存在错误，未保存任何记录。请修正 Excel 后重新导入。</p>
        <div class="owner-table preview-table"><table><thead><tr><th>用户名称</th><th>客户名称</th><th>归属平台</th><th>责任人</th><th>责任人电话</th><th>企业微信账号</th><th>客户标签</th><th>备注</th><th>Excel 行</th><th>校验结果</th></tr></thead><tbody><tr v-for="item in importPreview.rows" :key="item.row_no"><td>{{ identityLabel(item) }}<small v-if="!usernameOf(item) && item.external_user_id">（旧 UID）</small></td><td>{{ item.customer_name }}</td><td>{{ platformLabel(item.platform_id) }}</td><td>{{ item.owner_name }}</td><td>{{ item.owner_phone }}</td><td>{{ item.wecom_account }}</td><td>{{ item.customer_tag }}</td><td>{{ item.remark }}</td><td>{{ item.row_no }}</td><td :class="{invalid:item.errors.length}">{{ item.errors.length ? item.errors.join('；') : item.action === 'CREATE' ? '新增' : item.action === 'UPDATE' ? '更新' : '无变化' }}</td></tr></tbody></table></div>
        <div class="excel-tools"><button v-if="!importPreview.applied" :disabled="busy || importPreview.error_count > 0 || !importPreview.total" @click="confirmImport">确认导入</button><button :disabled="busy" @click="importPreview = undefined">关闭预览</button></div>
      </section>
    </template>
    <template v-if="!row && rows">
      <div class="owner-table"><table><thead><tr><th>用户名称</th><th>客户名称</th><th>归属平台</th><th>责任人</th><th>责任人电话</th><th>企业微信账号</th><th>客户标签</th><th>备注</th><th>操作</th></tr></thead><tbody><tr v-for="binding in rows.items" :key="binding.id"><td>{{ identityLabel(binding) }}<small v-if="!usernameOf(binding) && binding.external_user_id">（旧 UID）</small></td><td>{{ binding.customer_name }}</td><td>{{ platformLabel(binding.platform_id) }}</td><td>{{ binding.owner_name }}<small v-if="binding.customer_responsibles?.length" class="shared-contact">客户全部责任人：{{ binding.customer_responsibles.map(person => person.name).join('、') }}</small></td><td>{{ binding.owner_phone }}<small v-if="binding.customer_responsibles?.length" class="shared-contact">客户共享：{{ binding.customer_responsibles.map(person => `${person.name}：${person.phone || '未填写'}`).join('、') }}</small></td><td>{{ binding.wecom_account }}<small v-if="binding.customer_responsibles?.length" class="shared-contact">客户共享：{{ binding.customer_responsibles.map(person => `${person.name}：${person.wecom_account || '未填写'}`).join('、') }}</small></td><td>{{ binding.customer_tag }}</td><td>{{ binding.remark }}</td><td><button :disabled="busy" @click="edit(binding)">编辑</button><button :disabled="busy" @click="remove(binding)">删除</button></td></tr></tbody></table></div>
      <p v-if="!rows.items.length">暂无归属记录</p>
      <div class="owner-pages">共 {{ rows.total }} 条 <button :disabled="busy || cursors.length === 1" @click="page(false)">上一页</button><button :disabled="busy || !rows.next_cursor" @click="page(true)">下一页</button></div>
    </template>
    <el-dialog v-if="!row" v-model="editorOpen" :title="editing ? '编辑归属' : '新增归属'" width="min(640px, calc(100vw - 32px))" append-to-body destroy-on-close :close-on-click-modal="false" :close-on-press-escape="!busy" :show-close="!busy" @closed="!editorOpen && reset()">
      <form class="owner-editor" aria-label="归属编辑" @submit.prevent="save">
        <p class="editor-hint">可先保存已有信息，补齐用户、平台、客户及客户责任人后参与匹配。客户责任人和联系方式共享，账号行无需重复选择责任人。</p>
        <p v-if="editing && !usernameOf(editing) && editing.external_user_id" class="editor-legacy-note">旧 UID：{{ editing.external_user_id }}。留空用户名保留旧匹配，填写后改用用户名匹配。</p>
        <div class="owner-edit-grid">
          <label>用户名称<input v-model="form.username" :disabled="busy" placeholder="与告警中的用户名一致，区分大小写（选填）" /></label>
          <label>客户名称<input v-model="form.customer_name" :disabled="busy" placeholder="选填" /></label>
          <label>归属平台<el-select v-model="form.platform_id" aria-label="归属平台" filterable allow-create default-first-option clearable :disabled="busy" style="width:100%"><el-option v-for="platform in platforms" :key="platform.platform_id" :value="platform.platform_id" :label="platform.platform_name || platform.platform_id" /></el-select></label>
          <label>责任人<select v-model="form.ops_staff_id" aria-label="责任人" :disabled="busy"><option value="">请选择员工</option><option v-for="owner in owners" :key="owner.staff_id" :value="owner.staff_id">{{ owner.name }}</option></select></label>
          <label>责任人电话<input v-model="form.owner_phone" :disabled="busy" placeholder="选填" /></label>
          <label>企业微信账号<input v-model="form.wecom_account" :disabled="busy" placeholder="选填，客户共享的联系账号" /></label>
          <label>客户标签<input v-model="form.customer_tag" :disabled="busy" placeholder="例如：正式用户、测试阶段" /></label>
          <label>备注<textarea v-model="form.remark" :disabled="busy" rows="2" placeholder="选填" /></label>
        </div>
        <p v-if="formError" role="alert">{{ formError }}</p>
        <div class="editor-actions"><button type="button" :disabled="busy" @click="editorOpen = false">取消</button><button type="submit" class="primary-button" :disabled="busy">{{ busy ? '保存中…' : editing ? '保存修改' : '新增归属' }}</button></div>
      </form>
    </el-dialog>
  </section>
</template>

<style scoped>
.owner-panel{padding:20px;border:1px solid var(--app-border,#e7ecf2);border-radius:10px;margin:12px 0;background:var(--app-surface,#fff);font-size:12px;color:var(--app-text-primary,#344054)}
.owner-heading{display:flex;align-items:center;justify-content:space-between;gap:20px;margin-bottom:18px}.owner-heading h3{font-size:15px;margin:0 0 5px;color:var(--app-text-primary,#101828)}.owner-heading p{margin:0;font-size:12px;color:var(--app-text-muted,#667085)}
h4{font-size:12px;margin:0;color:var(--app-text-primary,#344054)}p{color:var(--app-text-muted,#64748b);line-height:1.7}
.filter-heading{display:flex;align-items:center;flex-wrap:wrap;gap:10px;background:var(--app-surface-muted,#f8fafc);padding:12px 14px 0;border:1px solid var(--app-border,#e7ecf2);border-bottom:0;border-radius:8px 8px 0 0}.filter-heading span{font-size:11px;color:var(--app-text-muted,#667085)}
.owner-filters{display:grid;grid-template-columns:repeat(6,minmax(0,1fr));gap:12px;background:var(--app-surface-muted,#f8fafc);padding:14px;border:1px solid var(--app-border,#e7ecf2);border-top:0;border-radius:0 0 8px 8px}.filter-actions{grid-column:1/-1;display:flex;justify-content:flex-end;gap:8px}
label{display:flex;flex-direction:column;gap:6px;min-width:0;color:var(--app-text-primary,#344054);font-size:12px}input,select,textarea,button{box-sizing:border-box;font:inherit;padding:8px 10px;border:1px solid var(--app-border,#d0d5dd);border-radius:6px;background:var(--app-surface,#fff);color:inherit}input,select,textarea{width:100%;min-width:0;min-height:32px}textarea{resize:vertical}button{cursor:pointer;white-space:nowrap}button:disabled{opacity:.5;cursor:default}button:focus-visible,input:focus-visible,select:focus-visible,textarea:focus-visible{outline:2px solid #3344aa;outline-offset:2px}
.primary-button{background:#3344aa;border-color:#3344aa;color:#fff;font-weight:600;padding:9px 16px}.query-button{border-color:#3344aa;color:#3344aa;background:#fff}.primary-button:hover:not(:disabled){background:#293b96}
.records-toolbar{display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:12px;margin-top:20px}.records-toolbar h4 span{font-size:11px;color:var(--app-text-muted,#667085);font-weight:400;margin-left:8px}.excel-tools{display:flex;align-items:center;flex-wrap:wrap;gap:8px}.import-hint{font-size:11px;margin:7px 0 0}
.import-preview{background:#f8fafc;border:1px solid #e7ecf2;border-radius:8px;padding:12px;margin-top:12px}.preview-table{max-height:300px}.invalid{color:#b42318}.owner-table{overflow:auto}table{width:100%;text-align:left;border-collapse:collapse;margin-top:12px}td,th{padding:11px 10px;border-bottom:1px solid var(--app-border,#e7ecf2)}th{background:var(--app-surface-muted,#f8fafc);font-weight:600}td:last-child{white-space:nowrap}td:last-child button+button{margin-left:6px}.owner-pages{display:flex;gap:8px;align-items:center;justify-content:flex-end;margin-top:14px}[role=alert]{color:#b42318}
.shared-contact{display:block;margin-top:4px;color:var(--app-text-muted,#667085);line-height:1.6}
.owner-editor{font-size:13px;color:var(--app-text-primary,#344054)}.editor-hint{font-size:12px;margin:0 0 18px}.editor-legacy-note{font-size:12px;background:#fffaeb;padding:10px;border-radius:6px}.owner-edit-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:18px 16px;align-items:start}.owner-edit-grid label{font-size:13px}.editor-actions{display:flex;justify-content:flex-end;gap:10px;border-top:1px solid var(--app-border,#e7ecf2);padding-top:16px;margin-top:22px}.editor-actions button{min-width:80px}.owner-inline-editor{display:flex;flex-wrap:wrap;gap:12px;align-items:end}
@media(max-width:1100px){.owner-filters{grid-template-columns:repeat(3,minmax(0,1fr))}}@media(max-width:640px){.owner-panel{padding:14px}.owner-filters{grid-template-columns:repeat(2,minmax(0,1fr))}.owner-heading{gap:12px;align-items:flex-start}.owner-heading p{max-width:260px}.records-toolbar{align-items:flex-start}}@media(max-width:420px){.owner-filters,.owner-edit-grid{grid-template-columns:minmax(0,1fr)}.owner-heading{flex-wrap:wrap}}
</style>
