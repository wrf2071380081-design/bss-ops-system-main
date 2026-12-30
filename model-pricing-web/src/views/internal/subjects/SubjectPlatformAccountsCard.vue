<script setup lang="ts">
import { computed, onMounted, ref, watch } from "vue";
import { ElMessage } from "element-plus";
import {
  PRODUCTION_PLATFORMS,
  platformFieldLabelOf,
  platformLabelOf,
  platformPlaceholderOf,
  subjectPlatformAccountsApi,
  type PlatformAccountSubjectType,
  type ProductionPlatform,
  type SubjectPlatformAccountDTO,
} from "../../../api/subjectPlatformAccounts";
import { ApiError } from "../../../domain/common";

/**
 * 企业「生产平台关联」通用卡片（0.4.5 需求 3.2，供应商 & 客户共用）。
 *
 * 交互设计参考 PRD 3.2 / 3.3：
 *  - 支持 TokenHub 国内 / TokenHub 国外 / TokenMall / SuperToken 四个实际生产平台；
 *  - 同一平台可不登记，也可登记多个不同账号；保留原大小写；
 *  - 点击「新增关联」或「编辑关联」进入行内编辑态，可单行修改、单行移除、单行复制；
 *  - 点「保存关联」时做批内 + 服务端全局查重；点「取消修改」放弃本次未保存变更；
 *  - 手工录入不代表已核验（默认未核验），移除关联不会删除生产平台真实账号。
 */
const props = defineProps<{
  subjectType: PlatformAccountSubjectType;
  subjectId: string;
  canManage: boolean;
  compact?: boolean;
  expanded?: boolean;
}>();

interface DraftRow {
  localKey: string;
  id?: string;
  platform: ProductionPlatform | "";
  identifier: string;
  verification_status: "UNVERIFIED" | "VERIFIED";
}

const rows = ref<SubjectPlatformAccountDTO[]>([]);
const emit = defineEmits<{ (event: "platforms", platforms: ProductionPlatform[]): void }>();
watch(rows, accounts => {
  if (props.compact) emit("platforms", Array.from(new Set(accounts.map(row => row.platform))));
});
const platformSummary = computed(() => PRODUCTION_PLATFORMS.map(({code, label}) => ({
  code, label: code === "TOKENHUB_CN" ? "国内平台" : code === "TOKENHUB_OVERSEAS" ? "海外平台" : label,
  accounts: rows.value.filter(row => row.platform === code),
})).filter(row => row.code.startsWith("TOKENHUB_") || row.accounts.length));
const draftRows = ref<DraftRow[]>([]);
const editing = ref(false);
const loading = ref(false);
const saving = ref(false);
const error = ref("");
const saveError = ref("");
let localSeq = 0;

const subjectLabel = computed(() => (props.subjectType === "CUSTOMER" ? "客户" : "供应商"));
const usageHint = computed(() =>
  props.subjectType === "CUSTOMER"
    ? "TokenHub 国内/国外填写「账户名称」，TokenMall / SuperToken 填写「用户 ID」。"
    : "TokenHub 国内/国外填写「服务商标识」，TokenMall / SuperToken 填写「渠道 ID」。",
);

const errorMessage = (value: unknown) =>
  value instanceof ApiError ? value.message : value instanceof Error ? value.message : "操作失败，请稍后重试。";

function toDraftRows(list: SubjectPlatformAccountDTO[]): DraftRow[] {
  return list.map(item => ({
    localKey: `existing-${item.id}`,
    id: item.id,
    platform: item.platform,
    identifier: item.identifier,
    verification_status: item.verification_status,
  }));
}

async function load() {
  if (!props.subjectId) return;
  loading.value = true;
  error.value = "";
  saveError.value = "";
  try {
    rows.value = await subjectPlatformAccountsApi.list(props.subjectType, props.subjectId);
    if (!editing.value) {
      draftRows.value = toDraftRows(rows.value);
    }
  } catch (value) {
    rows.value = [];
    error.value = errorMessage(value);
  } finally {
    loading.value = false;
  }
}

function startEdit() {
  if (!props.canManage) {
    ElMessage.warning(`当前账号暂无该${subjectLabel.value}的生产平台关联维护权限。`);
    return;
  }
  draftRows.value = toDraftRows(rows.value);
  saveError.value = "";
  editing.value = true;
}

function addRow() {
  if (!props.canManage) {
    ElMessage.warning(`当前账号暂无该${subjectLabel.value}的生产平台关联维护权限。`);
    return;
  }
  if (!editing.value) {
    draftRows.value = toDraftRows(rows.value);
    editing.value = true;
  }
  saveError.value = "";
  localSeq += 1;
  draftRows.value.push({
    localKey: `new-${localSeq}`,
    platform: "TOKENHUB_CN",
    identifier: "",
    verification_status: "UNVERIFIED",
  });
}

function removeDraftRow(localKey: string) {
  draftRows.value = draftRows.value.filter(row => row.localKey !== localKey);
  saveError.value = "";
}

function cancelEdit() {
  editing.value = false;
  saveError.value = "";
  draftRows.value = toDraftRows(rows.value);
}

async function copyIdentifier(platform: string, identifier: string) {
  const value = identifier.trim();
  if (!value) {
    ElMessage.warning("当前行尚未填写账号标识。");
    return;
  }
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(value);
    } else {
      const textarea = document.createElement("textarea");
      textarea.value = value;
      textarea.style.position = "fixed";
      textarea.style.opacity = "0";
      document.body.appendChild(textarea);
      textarea.select();
      document.execCommand("copy");
      document.body.removeChild(textarea);
    }
    ElMessage.success(`已复制「${platformLabelOf(platform)} · ${value}」`);
  } catch {
    ElMessage.error("复制失败，请手动选中标识复制。");
  }
}

async function saveAll() {
  if (saving.value) return;
  saveError.value = "";

  // 前端先行校验：平台必选、标识非空与长度、保留原大小写的批内查重。
  const seen = new Set<string>();
  const payload = [];
  for (let i = 0; i < draftRows.value.length; i += 1) {
    const row = draftRows.value[i];
    if (!row.platform) {
      saveError.value = `第 ${i + 1} 行尚未选择实际生产平台。`;
      return;
    }
    const identifier = row.identifier.trim();
    if (!identifier) {
      saveError.value = `第 ${i + 1} 行请填写${platformFieldLabelOf(row.platform, props.subjectType)}。`;
      return;
    }
    if ([...identifier].length > 128) {
      saveError.value = `第 ${i + 1} 行标识长度不能超过 128 个字符。`;
      return;
    }
    const key = `${row.platform}\u0000${identifier}`;
    if (seen.has(key)) {
      saveError.value = `同一平台存在重复标识：${identifier}（${platformLabelOf(row.platform)}），请核对后再保存。`;
      return;
    }
    seen.add(key);
    payload.push({
      ...(row.id ? { id: row.id } : {}),
      platform: row.platform,
      identifier,
    });
  }

  saving.value = true;
  try {
    const saved = await subjectPlatformAccountsApi.save(
      props.subjectType,
      props.subjectId,
      payload,
      crypto.randomUUID(),
    );
    rows.value = saved;
    draftRows.value = toDraftRows(saved);
    editing.value = false;
    ElMessage.success("生产平台关联已保存");
  } catch (value) {
    saveError.value = errorMessage(value);
  } finally {
    saving.value = false;
  }
}

onMounted(load);
watch(
  () => [props.subjectType, props.subjectId],
  () => {
    editing.value = false;
    void load();
  },
);
</script>

<template>
  <div class="platform-account-card" :class="{ compact }">
    <template v-if="compact">
      <header class="platform-heading">
        <h3>生产平台关联</h3>
      </header>
      <div v-if="!error" v-loading="loading" class="platform-summary">
        <section v-for="item in platformSummary" :key="item.code">
          <div class="platform-state">
            <strong>{{ item.label }}</strong>
            <el-tag size="small" :type="item.accounts.length ? 'success' : 'info'">{{ item.accounts.length ? '已关联' : '未关联' }}</el-tag>
          </div>
          <details v-if="item.accounts.length && !expanded">
            <summary>关联标识与核验依据</summary>
            <div v-for="account in item.accounts" :key="account.id" class="platform-account">
              <span>{{ platformLabelOf(account.platform) }} · {{ platformFieldLabelOf(account.platform, subjectType) }} · {{ account.identifier }}</span>
              <span>{{ account.verification_status === "VERIFIED" ? "已核验" : "未核验（手工录入）" }}</span>
              <el-button link type="primary" size="small" @click="copyIdentifier(account.platform, account.identifier)">复制</el-button>
            </div>
          </details>
        </section>
      </div>
    </template>
    <div v-if="!compact || expanded || error" :class="{ 'platform-details': compact }">
    <div class="card-heading">
      <div class="heading-main">
        <h3 v-if="!compact">生产平台关联</h3>
        <p class="sub">
          同一平台可登记多个不同账号；{{ usageHint }}
          手工录入不代表已核验；移除关联不会删除生产平台真实账号。
        </p>
      </div>
      <div class="heading-actions">
        <template v-if="!editing">
          <el-button v-if="rows.length" size="small" :disabled="!canManage" @click="startEdit">编辑关联</el-button>
          <el-button size="small" type="primary" plain :disabled="!canManage" @click="addRow">新增关联</el-button>
        </template>
        <template v-else>
          <el-button size="small" :disabled="saving" @click="addRow">新增关联</el-button>
          <el-button size="small" :disabled="saving" @click="cancelEdit">取消修改</el-button>
          <el-button size="small" type="primary" :loading="saving" @click="saveAll">保存关联</el-button>
        </template>
      </div>
    </div>

    <el-alert v-if="error" :title="error" type="error" :closable="false" class="block-alert">
      <el-button text @click="load">重试</el-button>
    </el-alert>
    <el-alert v-if="saveError" :title="saveError" type="error" show-icon :closable="false" class="block-alert" />

    <!-- 查看态 -->
    <el-table v-if="!editing" v-loading="loading" :data="rows" size="small" empty-text="暂未登记生产平台账号">
      <el-table-column label="实际生产平台" width="160">
        <template #default="{ row }">
          <strong>{{ platformLabelOf(row.platform) }}</strong>
        </template>
      </el-table-column>
      <el-table-column label="标识类型" width="110">
        <template #default="{ row }">
          <span class="muted">{{ platformFieldLabelOf(row.platform, subjectType) }}</span>
        </template>
      </el-table-column>
      <el-table-column label="平台账号标识" min-width="220">
        <template #default="{ row }">
          <code class="id-code">{{ row.identifier }}</code>
        </template>
      </el-table-column>
      <el-table-column label="核验状态" width="170">
        <template #default="{ row }">
          <el-tag size="small" :type="row.verification_status === 'VERIFIED' ? 'success' : 'info'" effect="plain">
            {{ row.verification_status === "VERIFIED" ? "已核验" : "未核验（手工录入）" }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column label="操作" width="90" align="right">
        <template #default="{ row }">
          <el-button link type="primary" size="small" @click="copyIdentifier(row.platform, row.identifier)">复制</el-button>
        </template>
      </el-table-column>
    </el-table>

    <!-- 编辑态 -->
    <el-table v-else :data="draftRows" row-key="localKey" size="small" empty-text="点击「新增关联」添加平台账号，或点击「保存关联」清空全部关联">
      <el-table-column label="实际生产平台" width="190">
        <template #default="{ row }">
          <el-select v-model="row.platform" size="small" placeholder="选择平台" style="width: 100%" :disabled="saving">
            <el-option v-for="item in PRODUCTION_PLATFORMS" :key="item.code" :label="item.label" :value="item.code" />
          </el-select>
        </template>
      </el-table-column>
      <el-table-column label="标识类型" width="110">
        <template #default="{ row }">
          <span class="muted">{{ platformFieldLabelOf(row.platform, subjectType) }}</span>
        </template>
      </el-table-column>
      <el-table-column label="平台账号标识（保留原大小写）" min-width="240">
        <template #default="{ row }">
          <el-input
            v-model="row.identifier"
            size="small"
            maxlength="128"
            clearable
            :disabled="saving"
            :placeholder="platformPlaceholderOf(row.platform, subjectType)"
          />
        </template>
      </el-table-column>
      <el-table-column label="操作" width="130" align="right">
        <template #default="{ row }">
          <el-button link type="primary" size="small" :disabled="!row.identifier.trim()" @click="copyIdentifier(row.platform, row.identifier)">复制</el-button>
          <el-button link type="danger" size="small" :disabled="saving" @click="removeDraftRow(row.localKey)">移除</el-button>
        </template>
      </el-table-column>
    </el-table>
    </div>
  </div>
</template>

<style scoped>
.platform-heading { display: flex; align-items: center; justify-content: space-between; height: 78px; padding: 0 16px; border-bottom: 1px solid var(--app-border); }
.platform-heading h3 { margin: 0; font-size: 15px; }
.platform-summary { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); padding: 16px; gap: 16px; }
.platform-state { display: flex; gap: 8px; align-items: center; font-size: 14px; min-height: 22.5px; }
.platform-state :deep(.el-tag) { font-size: 11px; height: 22px; border-radius: 5px; }
.platform-summary summary { cursor: pointer; margin-top: 10px; }
.platform-account { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; overflow-wrap: anywhere; margin-top: 8px; }
.platform-details { padding: 16px; }
@media(max-width: 480px) { .platform-summary { grid-template-columns: 1fr; } }
.platform-account-card { margin-top: 0; }
.card-heading { display: flex; align-items: flex-start; justify-content: space-between; gap: 16px; margin-bottom: 12px; }
.heading-main { flex: 1; min-width: 0; }
.card-heading h3 { margin: 0 0 4px; font-size: 15px; }
.heading-actions { display: flex; align-items: center; gap: 8px; flex-shrink: 0; white-space: nowrap; }
.sub { margin: 0; color: var(--app-text-muted); font-size: 12px; line-height: 1.6; }
.block-alert { margin-bottom: 10px; }
.muted { color: var(--app-text-muted); font-size: 12px; }
.id-code { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 12px; }
</style>
