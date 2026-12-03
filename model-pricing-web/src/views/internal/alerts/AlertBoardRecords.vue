<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref } from 'vue';
import { workbenchApi } from '../../../modules/workbench/api/workbench';
import { customersApi } from '../../../api/customers';
import { customerDetailApi, type CustomerProfileDTO } from '../../../api/customerDetail';
import { standardModelsApi } from '../../../api/standardModels';
import { usePermissionStore } from '../../../stores/permission';

type RecordKind = 'staff' | 'customers' | 'models';
interface RecordRow { id: string; name: string; reference: string; status: string }
const permission = usePermissionStore();
const kind = ref<RecordKind>('staff');
const keyword = ref('');
const page = ref(1);
const total = ref(0);
const rows = ref<RecordRow[]>([]);
const loading = ref(false);
const error = ref('');
const profile = ref<CustomerProfileDTO>();
const detailLoading = ref(false);
const detailError = ref('');
const tabs = [{ key: 'staff', name: '员工' }, { key: 'customers', name: '客户档案' }, { key: 'models', name: '标准模型' }] as const;
let request = 0;
let detailRequest = 0;
const message = (cause: unknown) => cause instanceof Error ? cause.message : '查询失败，请重试';
async function load() {
  const token = ++request;
  detailRequest++;
  profile.value = undefined;
  detailError.value = '';
  detailLoading.value = false;
  rows.value = [];
  total.value = 0;
  error.value = '';
  if (kind.value === 'customers' && !permission.canAction('M8:V')) {
    loading.value = false;
    error.value = '当前账号没有客户查看权限';
    return;
  }
  loading.value = true;
  try {
    const search = keyword.value.trim();
    let result: { list: RecordRow[]; total: number };
    if (kind.value === 'staff') {
      const people = (await workbenchApi.people()).filter(person => !search || `${person.id} ${person.name}`.toLowerCase().includes(search.toLowerCase()));
      result = { list: people.slice((page.value - 1) * 20, page.value * 20).map(person => ({ id: String(person.id), name: person.name, reference: '在用员工', status: '不代表已分派负责人' })), total: people.length };
    } else if (kind.value === 'customers') {
      const data = await customersApi.list({ page: page.value, size: 20, keyword: search });
      result = { list: data.list.map(row => ({ id: row.id, name: row.legalName, reference: row.ownerSalesName || '—', status: row.status })), total: data.total };
    } else {
      const data = await standardModelsApi.list({ page: page.value, size: 20, keyword: search });
      result = { list: data.list.map(row => ({ id: row.id, name: row.name, reference: `${row.company} / ${row.official_id}`, status: row.load_error || row.verify_status })), total: data.total };
    }
    if (token !== request) return;
    rows.value = result.list;
    total.value = result.total;
  } catch (cause) {
    if (token === request) error.value = message(cause);
  } finally {
    if (token === request) loading.value = false;
  }
}
function selectTab(value: RecordKind) {
  kind.value = value;
  keyword.value = '';
  search();
}
function search() { page.value = 1; void load(); }
function changePage(delta: number) { page.value += delta; void load(); }
async function showProfile(id: string) {
  const token = ++detailRequest;
  profile.value = undefined;
  detailError.value = '';
  detailLoading.value = true;
  try {
    const result = await customerDetailApi.profile(id);
    if (token === detailRequest) profile.value = result;
  } catch (cause) {
    if (token === detailRequest) detailError.value = message(cause);
  } finally {
    if (token === detailRequest) detailLoading.value = false;
  }
}
onMounted(() => { void load(); });
onBeforeUnmount(() => { request++; detailRequest++; });
</script>

<template>
  <section class="board-records" role="region" aria-label="BSS 档案查询">
    <h2>BSS 档案查询 <small>现有业务接口 · 只读</small></h2>
    <p>以下档案来自 BSS，与上方告警的示例/真实模式独立；查询不会修改告警或自动绑定负责人。</p>
    <div class="record-tabs" role="tablist" aria-label="档案类型">
      <button v-for="tab in tabs" :key="tab.key" role="tab" :aria-selected="kind === tab.key" @click="selectTab(tab.key)">{{ tab.name }}</button>
    </div>
    <form class="record-search" @submit.prevent="search">
      <input v-model="keyword" aria-label="档案关键词" :placeholder="kind === 'customers' ? '按客户名称查询（不支持平台 UID 搜索）' : kind === 'models' ? '按模型关键词查询' : '按员工姓名或 ID 查询'" />
      <button :disabled="loading" type="submit">查询</button>
    </form>
    <p v-if="kind === 'customers'">销售归属不等于告警运营负责人，网关用户名不等于平台 UID。</p>
    <p v-if="kind === 'models'">标准模型资料不是实时监控指标，模型同名不代表已建立关联。</p>
    <p v-if="error" role="alert">{{ error }}</p>
    <p v-else-if="loading" role="status">正在查询 BSS 档案…</p>
    <template v-else>
      <div class="record-table"><table>
        <thead><tr><th>ID</th><th>名称</th><th>{{ kind === 'customers' ? '销售归属' : kind === 'models' ? '厂商 / 官方模型 ID' : '人员状态' }}</th><th>说明 / 状态</th><th v-if="kind === 'customers'">档案</th></tr></thead>
        <tbody><tr v-for="row in rows" :key="row.id"><td>{{ row.id }}</td><td>{{ row.name }}</td><td>{{ row.reference }}</td><td>{{ row.status }}</td><td v-if="kind === 'customers'"><button @click="showProfile(row.id)">查看档案</button></td></tr></tbody>
      </table></div>
      <p v-if="!rows.length">没有匹配的 BSS 档案</p>
      <div class="record-pagination"><span>共 {{ total }} 条 · 第 {{ page }} 页</span><button :disabled="page === 1" @click="changePage(-1)">上一页</button><button :disabled="page * 20 >= total" @click="changePage(1)">下一页</button></div>
    </template>
    <p v-if="detailLoading" role="status">正在读取客户档案…</p>
    <p v-if="detailError" role="alert">{{ detailError }}</p>
    <dl v-if="profile" class="record-profile"><dt>客户名称</dt><dd>{{ profile.legal_name }}</dd><dt>BSS 客户 ID</dt><dd>{{ profile.id }}</dd><dt>网关用户名</dt><dd>{{ profile.gateway_username || '未填写' }}</dd><dt>销售归属</dt><dd>{{ profile.owner_sales_name || '未填写' }}</dd></dl>
  </section>
</template>

<style scoped>
.board-records{margin:16px 0;padding:18px;border:1px solid var(--app-border,#e7ecf2);border-radius:10px;background:var(--app-surface,#fff);color:var(--app-text-primary,#1e293b)}h2{font-size:14px;margin:0}small,p{font-size:12px;color:var(--app-text-muted,#64748b)}small{font-weight:400;margin-left:8px}.record-tabs,.record-search,.record-pagination{display:flex;gap:8px;flex-wrap:wrap;margin:12px 0}button,input{font:inherit;color:inherit;border:1px solid var(--app-border,#e7ecf2);border-radius:6px;background:var(--app-surface,#fff);padding:7px 10px}button{cursor:pointer}button:disabled{opacity:.5;cursor:default}button[aria-selected=true]{color:#1e40af;background:#eff6ff}input{flex:1;min-width:180px}.record-table{overflow:auto}table{width:100%;border-collapse:collapse;text-align:left;font-size:12px}th,td{padding:10px;border-bottom:1px solid var(--app-border,#e7ecf2);overflow-wrap:anywhere}th{white-space:nowrap}.record-pagination{align-items:center;justify-content:flex-end;font-size:12px}[role=alert]{color:#b42318}.record-profile{display:grid;grid-template-columns:auto 1fr;gap:8px;font-size:12px}.record-profile dd{margin:0;overflow-wrap:anywhere}
</style>
